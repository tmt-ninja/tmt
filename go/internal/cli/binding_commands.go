//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type bindingHost interface {
	ProbeBinding(context.Context, ports.PaneRef) (core.EndpointProbe, error)
	// SnapshotPane is native current_snapshot of the caller's own pane.
	SnapshotPane(context.Context, ports.PaneRef) (core.EndpointProbe, error)
	PaneListed(context.Context, ports.PaneRef) (bool, error)
	ProbeBindings(context.Context, core.ServerEvidence, []string) (core.EndpointProbe, error)
	// ProbeBindingsWithPanes is native list_presence's one scoped probe per
	// server, which also carries each pane's display details.
	ProbeBindingsWithPanes(context.Context, core.ServerEvidence, []string) (core.EndpointProbe, map[string]ports.PaneEvidence, error)
	EnsureServerID(context.Context, string) (string, error)
	PublishBinding(context.Context, core.Binding, core.Identity) (bool, error)
	LegacyBindingMarker(context.Context, ports.PaneRef) (string, error)
	PublishBindingReplacingLegacy(context.Context, core.Binding, core.Identity, string) (bool, error)
	PublishBindingReplacingOrphan(context.Context, core.Binding, core.Identity, core.BindingMarker) (bool, error)
	Panes(context.Context, string) ([]ports.PaneEvidence, error)
	ClearBinding(context.Context, core.Binding, core.Identity) (bool, error)
	ResolvePane(context.Context, string, string) (ports.PaneRef, error)
}

type bindingCLI struct {
	store    ports.Store
	root     home.Root
	targets  core.HostTargets
	host     bindingHost
	lookup   func(string) (string, bool)
	discover callerDiscovery
	// discoverRequired and requiredCaller are native caller_pane_required:
	// name, whoami, unbind and ls --here cannot do without the caller's
	// pane, so the check of a supplied TMUX and TMUX_PANE gets
	// tmux.RequiredCallerTimeout and reports running out of it.
	discoverRequired callerDiscovery
	requiredCaller   bool
	// slow names the tmux command of a start that did not answer in time.
	slow     *string
	process  func(context.Context, int) (runtime.Observation, error)
	ancestry func(context.Context, int, int, int) (bool, error)
	here     *tmux.PaneSnapshot
	// hereExternal is ls --here's caller session on an approved external
	// host: its pane target before ':', empty when the target has none.
	hereExternal *string
	// caller is the caller pane a command resolved before opening storage.
	caller *callerClaim
	// externalCaller is instead the caller's verified pane on an approved
	// external host, resolved at the same point.
	externalCaller *host.ExternalFocusCaller
	// ptyCaller is instead the caller's built-in member pane, authenticated
	// by its supervisor (selectPTYCaller).
	ptyCaller *pty.MemberCallerEvidence
	// callerKind is whoami --json's caller verdict, empty otherwise.
	callerKind string
	// ask is rm's question to a person at the terminal; nil asks nobody.
	ask func(string) personAnswer
	// isPerson reports whether the user calls from their own terminal.
	isPerson func(context.Context) bool
	now      func() uint64
}

// runBinding is the invocation boundary for delegated binding commands.
// Host effects are composed outside Store.Read and Store.Write.
func (app application) runBinding(ctx context.Context, root home.Root, inv invocation) (report output.Report) {
	// whoami --json reports the caller kind on every result, so an extension
	// never reads a missing pane as the user (#7421). It is read once, within
	// its own 1 s budget, before the pane checks.
	var callerKind string
	if inv.path[0] == "whoami" && inv.json {
		callerKind = app.caller.callerKind(ctx, os.Getpid(), time.Second)
		defer func() {
			if failure, ok := report.(*output.Failure); ok && failure != nil {
				copied := *failure
				copied.CallerKind = callerKind
				report = &copied
			}
		}()
	}
	if inv.path[0] == "add" && inv.has("expect") {
		return app.runGuardedAdd(ctx, root, inv)
	}
	if inv.path[0] == "name" {
		defer func() { report = app.nameOutsideMembers(report, inv) }()
	}
	if inv.path[0] == "ls" && inv.has("detected") {
		// The listing's owned connection closes before the read-only scan.
		defer func() {
			if listed, ok := report.(bindingListReport); ok {
				report = listed.withDetected(app.scanDiscovery(ctx, root, inv), inv)
			}
		}()
	}
	cli := newBindingCLI(app.store, app.caller.lookup)
	cli.ask = app.askPerson(ctx, inv.json, app.cutoverNotice)
	cli.root = root
	cli.callerKind = callerKind
	cli.isPerson = app.caller.isPerson
	switch inv.path[0] {
	case "add", "mv", "rm":
		cli.targets = host.ReadExternalApprovals(root).Targets()
	}
	// Native binding_command.rs:206, :221: caller-scoped binding commands
	// refuse a shared runtime host before reading the inherited pane.
	if inv.path[0] == "ls" && inv.has("here") || inv.path[0] == "whoami" {
		if failure := requireIndependentHost(ctx, ""); failure != nil {
			return failure
		}
	}
	if inv.path[0] == "name" && len(inv.operands) > 0 {
		if failure := requireIndependentHost(ctx, inv.operands[0]); failure != nil {
			return failure
		}
	}
	if inv.path[0] == "ls" && inv.has("here") {
		cli.requiredCaller = true
		var failure *output.Failure
		// Native labeled_caller_pane on the caller's host: an approved
		// external host's verified pane before tmux.
		if approvals := host.ReadExternalApprovals(root); approvals.NamesExternalCaller(cli.lookup) {
			selected, failure := app.selectExternalFocus(ctx, approvals)
			if failure != nil {
				return failure
			}
			if selected.Caller != nil {
				session, failure := listHereExternal(ctx, root, selected.Caller)
				if failure != nil {
					return failure
				}
				cli.hereExternal = &session
			}
		}
		if cli.hereExternal == nil {
			cli.here, failure = cli.listHere(ctx)
			if failure != nil {
				return failure
			}
		}
	}
	if inv.path[0] == "name" || inv.path[0] == "whoami" {
		cli.requiredCaller = true
		// Native binding preflight resolves the caller pane before storage,
		// so an outside or stale caller leaves no database behind. Its host
		// is the caller's (binding_command.rs run_with, caller_host with
		// CallerNeed::Pane): a verified pane of an approved external host the
		// caller's locators name, after tmux precedence, else tmux.
		member, failure := selectPTYCaller(ctx, root, cli.lookup)
		if failure != nil {
			return failure
		}
		cli.ptyCaller = member
		approvals := host.ReadExternalApprovals(root)
		if member == nil && approvals.NamesExternalCaller(cli.lookup) {
			selected, failure := app.selectExternalFocus(ctx, approvals)
			if failure != nil {
				return failure
			}
			cli.externalCaller = selected.Caller
		}
		if cli.externalCaller == nil && cli.ptyCaller == nil {
			claim, failure := cli.callerClaim(ctx)
			if failure != nil {
				// Native binding_command.rs:216–230 adds this hint only to
				// whoami's missing-pane refusal.
				if inv.path[0] == "whoami" && failure.Code == "PANE_NOT_FOUND" && app.requestDiagnostics != nil {
					if hint, ok := claude.MissingCallerPaneHint(cli.lookup); ok {
						_ = clistyle.WriteHint(app.requestDiagnostics, outputTerminal(app.requestDiagnostics), hint)
					}
				}
				return failure
			}
			cli.caller = &claim
		}
	}
	if inv.path[0] == "name" {
		if nativeWorkerCutover {
			var failure *output.Failure
			cli.root, failure = app.activatedWorkerRoot(true, "INTERNAL_ERROR")
			if failure != nil {
				return failure
			}
		}
		cli.targets = host.ReadExternalApprovals(cli.root).Targets()
	}
	// Bind and rename own the storage open so configuration can fail after
	// host preflight and before migration or any binding mutation.
	switch inv.path[0] {
	case "add", "name", "mv":
		return cli.run(ctx, inv)
	}
	if cli.store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return storageAccessFailure(root, err, "No identity was changed.",
				bindingFailure("IDENTITY_ERROR", "Could not open identity storage.", 1))
		}
		cli.store = opened
		defer func() {
			if err := opened.Close(); err != nil {
				if _, failed := report.(*output.Failure); !failed {
					report = bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
				}
			}
		}()
	}
	return cli.run(ctx, inv)
}

func newBindingCLI(store ports.Store, lookup func(string) (string, bool)) bindingCLI {
	b := bindingCLI{store: store, lookup: lookup, now: func() uint64 { return uint64(wallClock{}.NowMs()) }}
	if b.lookup == nil {
		b.lookup = invoke.LookupEnv
	}
	if client, err := newTmuxClient(); err == nil {
		b.host = client
		b.discover = client.DiscoverCaller
		b.discoverRequired = client.DiscoverRequiredCaller
	}
	observer := runtime.Observer{Process: process.Runner{}}
	b.process, b.ancestry = observer.Observe, observer.InProcessTree
	return b
}

// forStart gives every tmux command of a member's start the budget of a caller
// check that a command cannot do without. A busy machine takes longer than the
// ordinary second, and a refused start leaves the member behind (#8844).
func (b bindingCLI) forStart() bindingCLI {
	if client, ok := b.host.(tmux.Client); ok {
		client = startClient(client)
		client.Slow = new(string)
		b.slow = client.Slow
		b.host, b.discover, b.discoverRequired = client, client.DiscoverCaller, client.DiscoverRequiredCaller
	}
	b.requiredCaller = true
	return b
}

func startClient(client tmux.Client) tmux.Client {
	client.Budget = tmux.RequiredCallerTimeout
	return client
}

func (b bindingCLI) run(ctx context.Context, inv invocation) output.Report {
	switch inv.path[0] {
	case "add", "name":
		return b.bindCommand(ctx, inv)
	case "mv":
		enabled, failure := bindingBadgeSetting(b.root)
		if failure != nil {
			return failure
		}
		return withIdentityStoreError(ctx, b.root, b.store, b.openIdentityFailure, func(store ports.Store) output.Report {
			b.store = store
			return b.rename(ctx, inv.operands[0], inv.operands[1], enabled)
		})
	case "rm":
		return b.remove(ctx, inv.operands[0], inv.has("force"))
	case "whoami":
		return b.whoami(ctx)
	case "ls":
		return b.list(ctx, inv)
	default:
		return bindingFailure("INTERNAL_ERROR", "Unexpected binding command.", 1)
	}
}

func bindingFailure(code, message string, status int) *output.Failure {
	return &output.Failure{Code: code, Message: message, Status: status}
}

func tmuxSocketPermissionFailure() *output.Failure {
	return bindingFailure("TMUX_PERMISSION_DENIED", "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation. No pane input occurred.", 1)
}

func bindingRejected(err error) *output.Failure {
	if err == nil {
		return nil
	}
	var failure *output.Failure
	if errors.As(err, &failure) {
		return failure
	}
	for _, nameError := range []error{core.ErrNameEmptyOrControl, core.ErrNamePaneTarget, core.ErrNameTooLong} {
		if errors.Is(err, nameError) {
			return bindingFailure("INVALID_NAME", nameError.Error(), 1)
		}
	}
	return bindingFailure("RECONCILIATION_FAILED", "Could not update identity state.", 1)
}

func bindingUnverified() *output.Failure {
	return bindingFailure("RECONCILIATION_FAILED", "Could not verify the identity binding. No successful binding change is claimed.", 1)
}

// callerBudgetFailure is native TmuxError::caller_budget as the binding
// commands report it (tmux/io_tests.rs:247): the pane was neither found nor
// ruled out, so this is never PANE_NOT_FOUND.
func callerBudgetFailure() *output.Failure {
	return bindingFailure("RECONCILIATION_FAILED", tmux.ErrCallerBudget.Error()+" (ETIMEDOUT).", 1)
}

func bindingPaneMissing(target string) *output.Failure {
	return bindingFailure("PANE_NOT_FOUND", fmt.Sprintf("Pane target '%s' was not found.", target), 3)
}

func bindingUnavailable(option string) *output.Failure {
	return bindingFailure("NOT_PORTED", fmt.Sprintf("Binding option %s is not yet ported.", option), 2)
}

type bindingReport struct {
	server   *core.ServerEvidence
	badge    *paneBadgeUpdate
	document any
	render   func(io.Writer) error
	// bound, completion and complete carry native Report::Bound's session
	// completion (binding_command.rs:871-873), filled before output.
	bound      *core.Binding
	completion *bindCompletion
	complete   func(bindCompletion) any
	// created names the identity this bind created, for native's outcome
	// hint (binding_command.rs reminder).
	created *core.Identity
}

func (r bindingReport) JSON() any {
	if r.completion != nil && r.complete != nil {
		return r.complete(*r.completion)
	}
	return r.document
}

func (r bindingReport) completionTarget() (*core.Binding, *bindCompletion) {
	return r.bound, r.completion
}
func (r bindingReport) HumanStream() output.Stream { return output.Stdout }
func (r bindingReport) ExitStatus() int            { return 0 }
func (r bindingReport) Human(w io.Writer) error {
	return r.render(w)
}

func (r bindingReport) workspaceServer() *core.ServerEvidence { return r.server }

func (r bindingReport) paneBadge() *paneBadgeUpdate { return r.badge }

type paneBadgeUpdate struct {
	binding  *core.Binding
	identity core.Identity
	ended    bool
	hint     bool
	enabled  *bool // nil lets a runtime refresh load the current setting
	// explicit allows post-bind, rename and foreground-start cosmetics
	// to refresh an external host's marker name.
	explicit bool
}

func (app application) updatePaneBadge(ctx context.Context, root home.Root, update *paneBadgeUpdate) (bool, error) {
	if update != nil && update.explicit && !update.ended && update.binding != nil &&
		update.binding.Server.Host != "tmux" && update.binding.Server.Host != "pty" {
		// Native host.rs update_binding_cosmetics on an external host.
		_, err := host.RefreshExternalMarkerName(ctx, root, process.Runner{}, *update.binding, update.identity)
		return false, err
	}
	if app.tmux == nil || update == nil || update.binding == nil || update.binding.Server.Host != "tmux" {
		return false, nil
	}
	client, err := app.tmux()
	if err != nil {
		return false, nil
	}
	if update.ended {
		return false, client.ClearBindingBadge(ctx, *update.binding, update.identity)
	}
	if update.enabled != nil {
		return client.RefreshBindingBadge(ctx, *update.binding, update.identity, *update.enabled, update.hint)
	}
	enabled, failure := bindingBadgeSetting(root)
	if failure != nil {
		return false, nil
	}
	return client.RefreshBindingBadge(ctx, *update.binding, update.identity, enabled, update.hint)
}

func bindingBadgeSetting(root home.Root) (bool, *output.Failure) {
	settings, err := loadSettings(root)
	if err != nil {
		return false, bindingFailure("CONFIG_ERROR", err.Error(), 1)
	}
	return settings["ui.paneBadge"].value == "on", nil
}

func writePaneBorderHint(stderr io.Writer, binding *core.Binding) {
	socket := strings.ReplaceAll(binding.Server.Socket, "'", "'\\''")
	_, _ = fmt.Fprintf(stderr, "hint: pane borders are off; enable them with tmux -S '%s' set-option -w -t %s pane-border-status top\n",
		socket, binding.PaneID)
}

func workspaceBindingServer(binding *core.Binding) *core.ServerEvidence {
	if binding == nil {
		return nil
	}
	return &binding.Server
}

// Native binding_command.rs::Presentation::refresh runs only after output.
// An unavailable or changed workspace never replaces the binding result.
func (app application) presentBinding(ctx context.Context, root home.Root, stdout, stderr io.Writer, report output.Report, asJSON bool) int {
	if result, ok := report.(interface{ paneBadge() *paneBadgeUpdate }); ok {
		update := result.paneBadge()
		if hint, err := app.updatePaneBadge(ctx, root, update); err != nil {
			report = bindingFailure("CLEANUP_ERROR", "Could not clean up cosmetic operation resources. Effects may already have occurred.", 1)
		} else if hint {
			writePaneBorderHint(stderr, update.binding)
		}
	}
	var completion *bindCompletion
	if target, ok := report.(interface {
		completionTarget() (*core.Binding, *bindCompletion)
	}); ok {
		if bound, slot := target.completionTarget(); bound != nil && slot != nil {
			*slot = app.completeBinding(ctx, root, *bound)
			completion = slot
		}
	}
	if unbound, ok := report.(unbindReport); ok {
		unbound.StillListed = takeOut(ctx, root, unbound.ID, unbound.Name)
		report = unbound
	}
	status := publish(stdout, stderr, report, asJSON)
	if status == 0 && completion != nil && !asJSON {
		completion.writeWarning(stderr)
	}
	if bound, ok := report.(bindingReport); ok && status == 0 && !asJSON {
		writeCreatedIdentityHint(stderr, bound.created)
	}
	if status != 0 {
		if listed, ok := report.(bindingListReport); ok && listed.failure != nil && !asJSON {
			_ = (styledFailure{listed.failure}).Human(stderr)
		}
		return status
	}
	if observed, ok := report.(interface{ workspaceServer() *core.ServerEvidence }); ok {
		if server := observed.workspaceServer(); server != nil {
			app.refreshBoundWorkspace(ctx, root, *server)
		}
	}
	return status
}

// Native pane_badge::refresh rereads the same binding after its runtime
// transition commits. A lost or replaced binding cannot repaint the pane.
// external also refreshes an approved external host's marker name (host.rs
// update_binding_cosmetics); a hook passes false, since native
// provider_hook_command.rs refresh_pane_badge starts no driver for it.
func (app application) refreshRuntimePaneBadge(ctx context.Context, root home.Root, expected core.Binding, external bool) {
	tmux := expected.Server.Host == "tmux" && app.tmux != nil
	approved := external && expected.Server.Host != "tmux" && expected.Server.Host != "pty"
	if !tmux && !approved {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	snapshot, err := storage.ReadCallerContext(ctx, root, expected.EndpointKey(), uint64(wallClock{}.NowMs()))
	if err != nil || snapshot == nil || snapshot.Binding.ID != expected.ID ||
		snapshot.Binding.Server != expected.Server || snapshot.Identity.ID != expected.IdentityID {
		return
	}
	_, _ = app.updatePaneBadge(ctx, root, &paneBadgeUpdate{binding: &snapshot.Binding, identity: snapshot.Identity, explicit: approved})
}

func (app application) refreshBoundWorkspace(ctx context.Context, root home.Root, server core.ServerEvidence) {
	switch server.Host {
	case "pty":
		_, _ = workspace.CaptureBuiltinEvent(ctx, root)
	case "tmux":
		if app.tmux == nil {
			return
		}
		if client, err := app.tmux(); err == nil {
			_, _ = workspace.CaptureTmuxEvent(ctx, root, server, client)
		}
	}
}

// nameOutsideMembers words a refusal in a terminal that no host lends to a
// member, such as an extra terminal on the board: a run starts one there.
func (app application) nameOutsideMembers(report output.Report, inv invocation) output.Report {
	failure, ok := report.(*output.Failure)
	if !ok || failure == nil || failure.Code != "PANE_NOT_FOUND" || app.caller.lookup == nil {
		return report
	}
	for _, name := range []string{"TMUX", "TMUX_PANE", "TMT_PTY_PANE", "CLAUDE_JOB_DIR"} {
		if _, set := app.caller.lookup(name); set {
			return report
		}
	}
	name := "<name>"
	if len(inv.operands) > 0 {
		name = core.CommandWord(inv.operands[0])
	}
	worded := *failure
	worded.Message = "This terminal belongs to no member, so there is nothing to name here."
	worded.Suggestion = "Start an agent in a terminal of its own with: " + flavor.Binary + " run -- " + name + " claude"
	return &worded
}

type boundIdentityDocument struct {
	Bound    bool            `json:"bound"`
	ID       core.IdentityID `json:"id,omitempty"`
	Name     core.Name       `json:"name,omitempty"`
	Pane     string          `json:"pane"`
	Lifetime core.Lifetime   `json:"lifetime,omitempty"`
}

func boundIdentityJSON(identity *core.Identity, pane string) boundIdentityDocument {
	if identity == nil {
		return boundIdentityDocument{Pane: pane}
	}
	return boundIdentityDocument{Bound: true, ID: identity.ID, Name: identity.Name, Pane: pane, Lifetime: identity.Lifetime}
}

func (b bindingCLI) callerClaim(ctx context.Context) (callerClaim, *output.Failure) {
	if b.caller != nil {
		return *b.caller, nil
	}
	claim, failure := resolveCallerClaim(ctx, b.lookup, b.discover)
	if failure == nil && claim.process.PID == 0 && b.discover != nil {
		// Native caller.rs resolve checks supplied TMUX and TMUX_PANE with
		// one display-message on the claimed pane: its ID, socket and server
		// PID must be the claimed ones (claims_pane).
		discover := b.discover
		if b.requiredCaller && b.discoverRequired != nil {
			discover = b.discoverRequired
		}
		seen, err := discover(ctx, claim.pane.Server, claim.serverPID, claim.pane.PaneID, os.Getpid())
		if errors.Is(err, tmux.ErrCallerBudget) {
			return callerClaim{}, callerBudgetFailure()
		}
		if tmux.PaneLookupSocketPermissionDenied(ctx, claim.pane.Server, err) {
			return callerClaim{}, tmuxSocketPermissionFailure()
		}
		if err != nil || seen.Pane != claim.pane || seen.Server.PID != claim.serverPID {
			failure = callerPaneMissing()
		}
	}
	if failure != nil {
		return callerClaim{}, bindingFailure("PANE_NOT_FOUND", "Not running inside a resolvable tmux pane.", 3)
	}
	return claim, nil
}

func (b bindingCLI) socket(explicit string) string {
	if explicit != "" {
		return explicit
	}
	tmux, _ := b.lookup("TMUX")
	if claim, ok := parseCallerClaim(tmux, "%0"); ok {
		return claim.pane.Server
	}
	root, _ := b.lookup("TMUX_TMPDIR")
	if root == "" {
		root = "/tmp"
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return filepath.Join(root, "tmux-"+strconv.Itoa(os.Getuid()), "default")
}

func (b bindingCLI) resolve(ctx context.Context, socket, target string) (ports.PaneRef, *output.Failure) {
	if socket == "" {
		if raw, _ := b.lookup("TMUX"); raw != "" {
			var valid bool
			socket, _, _, valid = parseTmuxClaim(raw)
			if !valid {
				return ports.PaneRef{}, bindingPaneMissing(target)
			}
		}
	}
	if b.host == nil || (socket != "" && !filepath.IsAbs(socket)) || !core.IsPaneTarget(target) {
		return ports.PaneRef{}, bindingPaneMissing(target)
	}
	target = core.TargetText(target)
	pane, err := b.host.ResolvePane(ctx, socket, target)
	switch {
	case errors.Is(err, tmux.ErrPaneNotFound):
		return ports.PaneRef{}, bindingPaneMissing(target)
	case err != nil && tmux.PaneLookupExited(err) && !tmux.PaneLookupSocketPermissionDenied(ctx, socket, err):
		// Native resolve_target: a completed lookup that exited is no pane.
		return ports.PaneRef{}, bindingPaneMissing(target)
	case err != nil:
		return ports.PaneRef{}, bindingUnverified()
	case !filepath.IsAbs(pane.Server) || (socket != "" && pane.Server != socket) || pane.PaneID == "":
		return ports.PaneRef{}, bindingPaneMissing(target)
	default:
		return pane, nil
	}
}

func bindingPane(probe core.EndpointProbe, ref ports.PaneRef) *core.PaneObservation {
	if probe.State != core.EndpointProbeLive || probe.Server.Socket != ref.Server || probe.Server.Host != "tmux" {
		return nil
	}
	for _, pane := range probe.Panes {
		if pane.ID == ref.PaneID && pane.PID > 0 && pane.Incarnation != nil {
			return &pane
		}
	}
	return nil
}

func (b bindingCLI) paneDetails(ctx context.Context, ref ports.PaneRef) *ports.PaneEvidence {
	if b.host == nil {
		return nil
	}
	panes, err := b.host.Panes(ctx, ref.Server)
	if err != nil {
		return nil
	}
	for _, pane := range panes {
		if pane.Pane == ref {
			return &pane
		}
	}
	return nil
}

// recordedProbe reads the recorded pane against its recorded server. Another
// server on the same socket, a complete list without the pane, or a gone
// server process proves the endpoint lost, whatever runs in a pane that has
// the same ID now. An unreachable socket alone proves nothing.
func (b bindingCLI) recordedProbe(ctx context.Context, recorded core.Binding) core.EndpointProbe {
	if b.host == nil || recorded.Server.Host != "tmux" {
		return core.EndpointProbe{}
	}
	probe, err := b.host.ProbeBindings(ctx, recorded.Server, []string{recorded.PaneID})
	if err != nil {
		return core.EndpointProbe{}
	}
	return probe
}

type bindingEntry struct {
	identity *core.Identity
	binding  *core.Binding
	// ownsCreation: this bind passed the preflight, so a failure after it
	// must settle what native's creation left (settleCreation). It is true
	// for a repeated bind too, so it is NOT native BindResult.created; that
	// is identityCreated.
	ownsCreation bool
	// identityCreated is native BindResult.created: this bind inserted the
	// identity row (reserveBinding). The outcome hint and a failed automatic
	// launch's retirement (run.rs:832) read it.
	identityCreated bool
}

func readBindingEntry(tx ports.StoreTx, selector string, targets core.HostTargets) (bindingEntry, error) {
	identity, err := targets.ResolveIdentity(tx.Identities(), selector)
	if err != nil || identity == nil {
		return bindingEntry{identity: identity}, err
	}
	binding, err := tx.Bindings().FindByIdentity(identity.ID)
	return bindingEntry{identity: identity, binding: binding}, err
}

func readPTYBindingEntry(tx ports.StoreTx, paneID string) (bindingEntry, error) {
	bindings, err := tx.Bindings().List()
	if err != nil {
		return bindingEntry{}, err
	}
	var entry bindingEntry
	for _, binding := range bindings {
		if binding.Server.Host != "pty" || binding.PaneID != paneID {
			continue
		}
		if entry.binding != nil {
			return bindingEntry{}, checkEndpointFailure()
		}
		entry.binding = &binding
	}
	if entry.binding != nil {
		entry.identity, err = tx.Identities().FindByID(entry.binding.IdentityID)
	}
	return entry, err
}

func (b bindingCLI) findEntry(ctx context.Context, selector string) (bindingEntry, error) {
	var entry bindingEntry
	err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		entry, err = readBindingEntry(tx, selector, b.targets)
		return err
	})
	return entry, err
}

func (b bindingCLI) clearMarker(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return b.host.ClearBinding(cleanup, binding, identity)
}

// clearHostMarker is native conditional_clear on the binding's own host: tmux,
// a built-in member through its supervisor, any other through its driver.
func (b bindingCLI) clearHostMarker(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
	if binding.Server.Host == "tmux" {
		if b.host == nil {
			return false, nil
		}
		return b.clearMarker(ctx, binding, identity)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if binding.Server.Host == "pty" {
		return pty.ClearMemberBinding(cleanup, b.root, identity, binding)
	}
	return false, host.ClearExternalBinding(cleanup, b.root, process.Runner{}, binding)
}

// writeCreatedIdentityHint is native skill_reminder::present for a bind that
// created its identity (Outcome::TemporaryIdentityCreated and
// SavedIdentityCreated): one optional hint, never in JSON or with
// TMT_HINTS=off, and a failed write is ignored.
func writeCreatedIdentityHint(stderr io.Writer, created *core.Identity) {
	if created == nil || strings.EqualFold(os.Getenv("TMT_HINTS"), "off") {
		return
	}
	name := core.CommandWord(string(created.Name))
	hint := "receive work for this saved identity with " + flavor.Binary + " x listen --identity=" + name
	if created.Lifetime == core.LifetimeTemporary {
		hint = "this temporary identity ends with its pane; keep it with " + flavor.Binary + " identity create -- " + name +
			"; use -s when binding"
	}
	_ = clistyle.WriteHint(stderr, outputTerminal(stderr), hint)
}

// openIdentityFailure is native binding_command.rs open_storage: a storage
// directory that cannot be written is STORAGE_NOT_WRITABLE naming it, any
// other open failure IDENTITY_ERROR.
func (b bindingCLI) openIdentityFailure(err error) *output.Failure {
	return storageAccessFailure(b.root, err, "No identity was changed.",
		bindingFailure("IDENTITY_ERROR", "Could not open identity storage.", 1))
}
