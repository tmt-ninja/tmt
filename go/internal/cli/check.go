package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type checkReport struct {
	Target   string                 `json:"target"`
	Pane     string                 `json:"pane"`
	Lines    uint64                 `json:"lines"`
	Output   string                 `json:"output"`
	Identity *output.TargetIdentity `json:"identity,omitempty"`
}

func (r checkReport) JSON() any                  { return r }
func (r checkReport) HumanStream() output.Stream { return output.Stdout }
func (r checkReport) ExitStatus() int            { return 0 }

func (r checkReport) Human(w io.Writer) error {
	title := fmt.Sprintf("OUTPUT %s %s", clistyle.Escape(r.Target), r.Pane)
	_, err := fmt.Fprintf(w, "%s\n%s\n", outputTerminal(w).Paint(clistyle.TokenTitle, title), r.Output)
	return err
}

func checkLines(inv invocation) (*uint64, string) {
	flagged, failure := optionalDecimal(inv, "lines", 0, core.MaxCaptureLines)
	if failure != "" {
		return nil, failure
	}
	if len(inv.operands) > 1 {
		lines, failure := parseDecimal(inv.operands[1], "--lines", 0, core.MaxCaptureLines)
		return &lines, failure
	}
	if inv.has("lines") {
		return &flagged, ""
	}
	return nil, ""
}

func (app application) check(ctx context.Context, root home.Root, inv invocation) (report output.Report) {
	settings, err := loadSettings(root)
	if err != nil {
		return &output.Failure{Code: "CONFIG_ERROR", Message: "Could not read capture settings.", Status: 1}
	}
	lines := settings["captureLines"].value.(uint64)
	if explicit, _ := checkLines(inv); explicit != nil {
		lines = *explicit
	}
	if app.store == nil {
		store, err := storage.Open(ctx, root)
		if err != nil {
			return &output.Failure{Code: "IDENTITY_ERROR", Message: "Could not open identity storage.", Status: 1}
		}
		app.store = store
		defer func() {
			if err := store.Close(); err != nil {
				if _, failed := report.(*output.Failure); !failed {
					report = &output.Failure{Code: "CLEANUP_ERROR", Message: "Could not clean up command resources. Effects may already have occurred.", Status: 1}
				}
			}
		}()
	}
	target := inv.operands[0]
	var identity *core.Identity
	var binding *core.Binding
	var direct bool
	expected, pinned := inv.options["expect-name"]
	// Native names::is_pane_target reads every approved host's target syntax.
	approvals := host.ReadExternalApprovals(root)
	err = app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		records := tx.Identities()
		switch {
		case pinned:
			identity, err = readPinnedIdentity(records, core.IdentityID(target), expected)
		case inv.has("capture-only") && core.IsCanonicalIdentityID(target):
			identity, err = records.FindByID(core.IdentityID(target))
		default:
			direct, err = approvals.Targets().AddressesPane(records, target)
			if direct || err != nil {
				return err
			}
			identity, err = records.FindByCanonicalName(core.NormalizeName(target))
		}
		if err != nil || identity == nil {
			return err
		}
		binding, err = tx.Bindings().FindByIdentity(identity.ID)
		return err
	})
	if err != nil {
		return checkIdentityFailure(err)
	}
	if name := approvals.TargetHost(core.TargetText(target)); direct && name != "" {
		return app.checkExternalTarget(ctx, root, approvals, name, target, lines)
	}
	if direct && strings.HasPrefix(core.TargetText(target), "pty_") {
		return app.checkPTYTarget(ctx, root, target, lines)
	}
	// Native check_command.rs flushes the selected identity's idle Digest
	// before capture, except for a capture-only read.
	var flush *time.Duration
	if !inv.has("capture-only") {
		delay := timerSeconds(settings["pasteEnterDelayMs"].value.(float64) / 1000)
		flush = &delay
	}
	if direct {
		return app.checkDirect(ctx, root, target, lines, flush)
	}
	if identity == nil {
		return identityMissing(target)
	}
	if binding == nil {
		return inactiveCheckTarget(target)
	}

	var pin *string
	if pinned {
		pin = &expected
	}
	if hostName := binding.Server.Host; hostName != "tmux" && hostName != "pty" {
		return app.checkExternalMember(ctx, root, target, *identity, *binding, lines, flush, pin)
	}
	if binding.Server.Host == "pty" {
		return app.checkPTYMember(ctx, root, target, *identity, *binding, lines, flush, pin)
	}
	return app.checkTmuxMember(ctx, root, target, *identity, *binding, lines, flush, pin)
}

// checkTmuxMember is native check_command.rs for a name bound on a tmux
// server: target.rs resolve_identity takes one scoped snapshot of the
// binding's pane and reconciles the binding against it in one write
// (binding/observation.rs current_identity_presence, reconcile_observed).
// A pane, server process or marker that no longer matches detaches the
// binding or retires a temporary identity, and the name is then not found.
//
// The write has native's guard and no other: the scoped list answered on
// the recorded socket (the listing is Live) and the row is unchanged when
// reconcileTargetEntry reads it again. A failed or inconclusive listing
// writes nothing and stays the endpoint failure; so does a dead server,
// which native reaches as a failed command on this path, not as a loss.
//
// tmux commands, which native's counts bind: one scoped list-panes, and
// for a pane that is not listed one display-message for the server, the
// two reads of native's snapshot (tmux/mod.rs observe_snapshot :550-571).
// Nothing is listed twice.
func (app application) checkTmuxMember(ctx context.Context, root home.Root, target string, identity core.Identity,
	binding core.Binding, lines uint64, flush *time.Duration, pin *string,
) output.Report {
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	probe, err := app.checkListing(ctx, binding, pane)
	if err != nil {
		// Native target.rs resolve_identity :147-153 sends an endpoint error
		// to recipient_failure (:167-196): the command's own text, the
		// socket denial, and the suggestion that names the server.
		return recipientEndpointFailure(ctx, binding.Server, err)
	}
	if probe.State != core.EndpointProbeLive {
		return checkEndpointFailure()
	}
	reconciled, err := reconcileTargetEntry(ctx, app.store, bindingEntry{identity: &identity, binding: &binding}, probe)
	if err != nil {
		// Not the read of the name: native sends a failed reconciliation to
		// binding_failure (target.rs :150-155, binding_error.rs :42-68),
		// "Could not update identity state."
		return bindingRejected(err)
	}
	pinnedIdentity, failure := app.pinnedReconciled(ctx, identity.ID, reconciled, pin)
	if failure != nil {
		return failure
	}
	if reconciled.entry.identity == nil {
		return identityMissing(target)
	}
	current := reconciled.entry.binding
	if reconciled.state != core.BindingActive || current == nil {
		return inactiveCheckTarget(target)
	}
	if _, observed := core.EvaluateBinding(*pinnedIdentity, current, probe); observed == nil ||
		current.PaneIncarnation != nil && observed.Incarnation == nil {
		return inactiveCheckTarget(target)
	}
	if failure := app.flushBeforeCheck(ctx, root, *pinnedIdentity, *current, pane, flush); failure != nil {
		return failure
	}
	return app.captureCheck(ctx, target, pane, lines, pinnedIdentity)
}

// checkListing is the one observation check makes of a named member's
// recorded tmux server, as native's current_snapshot: the scoped listing
// that tells a pane that is not listed (Live without it) from a command
// that failed (the error, whatever became of the socket or the server
// process) and from rows it could not read (Unknown or Dead, an open
// PORTING line). Without a tmux client, a selector's own pane probe stands
// in.
func (app application) checkListing(ctx context.Context, binding core.Binding, pane ports.PaneRef) (core.EndpointProbe, error) {
	if app.tmux == nil {
		if app.caller.probe == nil {
			return core.EndpointProbe{}, nil
		}
		return app.caller.probe(ctx, pane)
	}
	client, err := app.tmux()
	if err != nil {
		return core.EndpointProbe{}, err
	}
	return client.ObserveBindings(ctx, binding.Server, []string{binding.PaneID})
}

// pinnedRecheck is native target.rs resolve_capture's pin after presence:
// pinned_identity again, then the selected identity unchanged (here its
// binding row as observed). A nil binding skips the binding comparison, for
// native's recheck after a NAME_NOT_FOUND presence.
func (app application) pinnedRecheck(ctx context.Context, id core.IdentityID, expected string, binding *core.Binding,
) (*core.Identity, *output.Failure) {
	var fresh *core.Identity
	var freshBinding *core.Binding
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		fresh, err = readPinnedIdentity(tx.Identities(), id, expected)
		if err != nil {
			return err
		}
		freshBinding, err = tx.Bindings().FindByIdentity(id)
		return err
	})
	if err != nil {
		return nil, checkIdentityFailure(err)
	}
	if binding != nil && !reflect.DeepEqual(freshBinding, binding) {
		return nil, bindingFailure("IDENTITY_CHANGED", "The selected identity changed before capture.", 5)
	}
	return fresh, nil
}

// pinnedReconciled applies native's pin order to a reconciled non-tmux
// member: a pin failure wins over an inactive name, and an active member is
// captured with the freshly pinned identity.
func (app application) pinnedReconciled(ctx context.Context, id core.IdentityID, reconciled reconciledBinding, expected *string,
) (*core.Identity, *output.Failure) {
	if expected == nil {
		return reconciled.entry.identity, nil
	}
	if reconciled.state != core.BindingActive || reconciled.entry.binding == nil {
		_, failure := app.pinnedRecheck(ctx, id, *expected, nil)
		return nil, failure
	}
	return app.pinnedRecheck(ctx, id, *expected, reconciled.entry.binding)
}

// flushBeforeCheck is native check_command.rs digest::flush_idle for the
// selected identity, on every host; a nil delay is a capture-only read.
func (app application) flushBeforeCheck(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding,
	pane ports.PaneRef, delay *time.Duration,
) *output.Failure {
	if delay == nil {
		return nil
	}
	if err := app.flushIdleDigest(ctx, root, identity, &binding, pane, *delay); err != nil {
		return bindingFailure("DIGEST_DELIVERY_ERROR", "Could not confirm Digest checklist delivery; inspect the retained checklist before retrying.", 1)
	}
	return nil
}

// flushIdleDigest is native tmt_adapters::digest::flush_idle, the one owner of
// the idle flush that check and talk give an identity's backlog. Native
// flushes by identity: the held count and wake eligibility are read first
// (digest.rs:965-971), so their errors surface whether or not the identity
// has a live binding, and only then is a delivery target needed.
func (app application) flushIdleDigest(ctx context.Context, root home.Root, identity core.Identity,
	current *core.Binding, pane ports.PaneRef, delay time.Duration) error {
	store, ok := app.store.(interface {
		ports.DigestStore
		ports.DigestWakeStore
	})
	if !ok {
		return nil
	}
	now := uint64(wallClock{}.NowMs())
	id := identity.ID
	views, err := store.ReadPolicies(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{id}, NowMs: now})
	if err != nil || len(views) == 0 || views[0].HeldCount == 0 {
		return err
	}
	wakes, err := store.DigestHeldWakes(ctx, core.DigestDueQuery{IdentityID: id, NowMs: now})
	if err != nil || !wakes {
		return err
	}
	if current == nil {
		return nil
	}
	binding := *current
	input := digest.ClaimInput{IdentityID: id, Opportunity: core.DigestOpportunityIdle, NowMs: now}
	ordinary, err := app.checkOrdinaryDigestTarget(ctx, identity, binding)
	if err != nil {
		return err
	}
	if ordinary {
		if binding.Server.Host == "tmux" && app.live.deliver == nil {
			return nil
		}
		// Native delivery::send_digest goes through the binding's host, with
		// the sender each host's talk uses.
		deliver := func(ctx context.Context, text string) (ports.DeliveryOutcome, error) {
			switch binding.Server.Host {
			case "tmux":
				return app.live.deliverOutcome(ctx, root, delivery.PasteTarget{Identity: identity, Binding: &binding, Pane: pane},
					ports.DeliveryInput{Text: text, BeforeSubmit: delay})
			case "pty":
				return pty.DeliverMember(ctx, root, identity, binding, text, delay)
			default:
				return host.SendExternal(ctx, root, process.Runner{}, identity, binding, text, delay, nil)
			}
		}
		send := func(ctx context.Context, text string) (ports.DeliveryOutcome, bool, error) {
			fresh, err := app.checkOrdinaryDigestTarget(ctx, identity, binding)
			if err != nil || !fresh {
				return ports.DeliveryNotStarted, false, err
			}
			outcome, err := deliver(ctx, text)
			return outcome, false, err
		}
		_, err = digest.DeliverChecklist(ctx, store, input, send)
		return err
	}
	readTarget := func(ctx context.Context) (*core.ResumeSnapshot, error) {
		var current *core.ResumeSnapshot
		err := app.store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			current, err = tx.Bindings().ReadResume(id)
			return err
		})
		return current, err
	}
	var guard digest.LaunchGuard
	if binding.Server.Host == "tmux" {
		if app.tmux == nil {
			return nil
		}
		client, err := app.tmux()
		if err != nil {
			return err
		}
		guard = digest.TmuxCheckLaunchGuard(root, client, identity, store.DigestIdleBinding, readTarget, Version, delay)
	} else {
		guard = digest.NonTmuxLaunchGuard(root, identity, func(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
			launch, err := store.DigestIdleBinding(ctx, id)
			if err != nil || launch == nil || !reflect.DeepEqual(launch.Expected, binding) {
				return nil, err
			}
			return launch, nil
		}, readTarget, Version, delay)
	}
	target, err := guard.Prepare(ctx, id)
	if err != nil || target == nil || !reflect.DeepEqual(target.Launch.Expected, binding) {
		return err
	}
	input.Launch, input.AllowSummary = &target.Launch, true
	input.PromptWake = digest.PromptWakeDriver(root, target.Launch)
	_, err = digest.DeliverIdleChecklist(ctx, store, input, target)
	return err
}

// Native permits an ordinary full checklist for an unmanaged binding. Keep
// managed or ambiguous evidence on the idle proof path.
func (app application) checkOrdinaryDigestTarget(ctx context.Context, identity core.Identity, binding core.Binding) (bool, error) {
	if !digest.CanSendKeylessChecklist(&binding, nil) {
		return false, nil
	}
	var current *core.ResumeSnapshot
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		current, err = tx.Bindings().ReadResume(identity.ID)
		return err
	})
	if err != nil || current == nil || current.Identity != identity || !reflect.DeepEqual(current.PriorBinding, &binding) ||
		current.Selected != nil {
		return false, err
	}
	return digest.CanSendKeylessChecklist(current.PriorBinding, current.PreferredDriver), nil
}

func checkIdentityFailure(err error) *output.Failure {
	var failure *output.Failure
	if errors.As(err, &failure) {
		return failure
	}
	return bindingFailure("IDENTITY_ERROR", "Could not read identity storage.", 1)
}

func inactiveCheckTarget(target string) *output.Failure {
	return &output.Failure{Code: "NAME_NOT_FOUND", Message: fmt.Sprintf("Identity '%s' is not active.", target), Status: 3}
}

func checkEndpointFailure() *output.Failure {
	return &output.Failure{Code: "RECONCILIATION_FAILED", Message: "Could not verify the recipient's tmux endpoint.", Status: 1}
}

func (app application) checkDirect(ctx context.Context, root home.Root, target string, lines uint64, flush *time.Duration) output.Report {
	if app.tmux == nil || app.caller.lookup == nil {
		return callerPaneMissing()
	}
	raw, _ := app.caller.lookup("TMUX")
	socket, _, _, ok := parseTmuxClaim(raw)
	exactPane := validCallerPane(core.TargetText(target))
	// With no caller socket, an explicit %id may use the read-only default
	// lookup. ResolvePane pins all later operations to the observed socket.
	if !ok && (raw != "" || !exactPane) {
		return callerPaneMissing()
	}
	if !exactPane {
		paneID, _ := app.caller.lookup("TMUX_PANE")
		if !validCallerPane(paneID) {
			return callerPaneMissing()
		}
	}
	client, err := app.tmux()
	if err != nil {
		if errno := directCheckTmuxLookupErrno(os.Getenv("PATH"), err); errno != "" {
			return directCheckTmuxExecFailure(errno)
		}
		return checkEndpointFailure()
	}
	pane, err := client.ResolvePane(ctx, socket, target)
	if failure := paneLookupFailure(ctx, socket, target, err); failure != nil {
		return failure
	}
	observed, failure := app.readDirectCheckBinding(ctx, client, pane)
	if failure != nil {
		return failure
	}
	if observed.identity != nil {
		if failure := app.flushBeforeCheck(ctx, root, *observed.identity, *observed.binding, pane, flush); failure != nil {
			return failure
		}
	}
	return app.captureCheck(ctx, target, pane, lines, observed.identity)
}

// paneLookupFailure is native target.rs resolve's pane branch (:95-113) for a
// failed lookup of a tmux pane target, for every command that resolves one
// (check, channel): a denied socket, the command's own Display for a spent
// deadline, output past its bound or a tmux that could not be started
// (endpoint_failure, no suggestion), and otherwise no such pane. It answers
// nil for a lookup that found the pane.
func paneLookupFailure(ctx context.Context, socket, target string, err error) *output.Failure {
	if err == nil {
		return nil
	}
	if tmux.PaneLookupSocketPermissionDenied(ctx, socket, err) {
		return tmuxSocketPermissionFailure()
	}
	if failure := directCheckTmuxBudgetFailure(err); failure != nil {
		return failure
	}
	if errors.Is(err, process.ErrChildNotStarted) && !errors.Is(err, process.ErrChildCleanupUnconfirmed) &&
		(process.ExecPermissionErrno(err) != "" || errors.Is(err, os.ErrNotExist)) {
		return bindingFailure("RECONCILIATION_FAILED", tmux.OperationDiagnostic(err), 1)
	}
	return &output.Failure{Code: "PANE_NOT_FOUND", Message: fmt.Sprintf("Pane target '%s' was not found.", target), Status: 3}
}

// paneSnapshotFailure is native binding_failure for the snapshot of a pane
// target (target.rs :112 pane_presence, binding_error.rs :42-68,
// BindingError::Endpoint): the TmuxError's own Display, with no suggestion.
// A failed tmux command prints the operation sentence with its cause and a
// failed cleanup; rows that cannot be read print native's evidence
// sentence.
//
// Go only: the snapshot also proves the pane's process, which native's does
// not for a pane target (no discovery fence, tmux/binding.rs :279-299). A
// failure of that read has no native sentence and keeps Go's.
func paneSnapshotFailure(err error) *output.Failure {
	if text, ok := tmux.EvidenceDiagnostic(err); ok {
		return bindingFailure("RECONCILIATION_FAILED", text, 1)
	}
	if text, ok := tmux.CommandDiagnostic(err); ok {
		return bindingFailure("RECONCILIATION_FAILED", text, 1)
	}
	return checkEndpointFailure()
}

// readDirectCheckBinding freezes the pane's candidates before host observation.
// The selected server ID from the scoped probe, never the pane ID alone,
// chooses which record reconciliation may touch.
func (app application) readDirectCheckBinding(ctx context.Context, client tmux.Client, pane ports.PaneRef) (bindingEntry, *output.Failure) {
	var candidates []bindingEntry
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		bindings, err := tx.Bindings().ListByPane("tmux", pane.PaneID)
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			identity, err := tx.Identities().FindByID(binding.IdentityID)
			if err != nil {
				return err
			}
			if identity != nil {
				candidates = append(candidates, bindingEntry{identity: identity, binding: &binding})
			}
		}
		return nil
	})
	if err != nil {
		return bindingEntry{}, checkIdentityFailure(err)
	}
	// Native check of a direct pane reads its presence through the
	// endpoint snapshot (pane_presence -> current_snapshot) whether or not a
	// record names the pane.
	probe, err := client.SnapshotPane(ctx, pane)
	if err != nil {
		return bindingEntry{}, paneSnapshotFailure(err)
	}
	if len(candidates) == 0 || probe.State != core.EndpointProbeLive {
		return bindingEntry{}, nil
	}
	for _, candidate := range candidates {
		if candidate.binding.Server.ID != probe.Server.ID {
			continue
		}
		current, err := reconcileTargetEntry(ctx, app.store, candidate, probe)
		if err != nil {
			return bindingEntry{}, checkIdentityFailure(err)
		}
		if current.state == core.BindingActive && current.entry.binding != nil {
			return current.entry, nil
		}
		break
	}
	return bindingEntry{}, nil
}

// Only a tmux command failure carries native's command diagnostic. A
// process observation can spend the same deadline while proving the pane.
func directCheckTmuxBudgetFailure(err error) *output.Failure {
	if !tmux.IsCommandFailure(err) || errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return nil
	}
	// The gate is check's; the sentence is the one owner's
	// (tmux.OperationDiagnostic, native TmuxError's Display).
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, process.ErrOutputLimit) {
		return bindingFailure("RECONCILIATION_FAILED", tmux.OperationDiagnostic(err), 1)
	}
	return nil
}

func directCheckTmuxExecFailure(errno string) *output.Failure {
	return bindingFailure("RECONCILIATION_FAILED", fmt.Sprintf("Could not execute tmux operation (%s).", errno), 1)
}

// LookPath collapses absent and unusable candidates into ErrNotFound. Inspect
// only absolute PATH entries on that failure, and leave uncertain results and
// ErrDot on the existing refusal path.
func directCheckTmuxLookupErrno(path string, err error) string {
	if !errors.Is(err, exec.ErrNotFound) || path == "" {
		return ""
	}
	permission := ""
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			return ""
		}
		info, err := os.Stat(filepath.Join(dir, "tmux"))
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			if errno := process.ExecPermissionErrno(err); errno != "" {
				permission = errno
				continue
			}
			return ""
		case info.IsDir() || info.Mode().Perm()&0111 == 0:
			permission = "EACCES"
		default:
			// It could have appeared since LookPath failed, or access
			// could depend on its owner, ACL or the filesystem.
			return ""
		}
	}
	if permission != "" {
		return permission
	}
	return "ENOENT"
}

func (app application) captureCheck(ctx context.Context, target string, pane ports.PaneRef, lines uint64, identity *core.Identity) output.Report {
	if app.live.capture == nil {
		return checkEndpointFailure()
	}
	screen, err := app.live.capture(ctx, pane, ports.CaptureOpts{Lines: int(lines)})
	if err != nil || screen.Pane != pane {
		return &output.Failure{Code: "ERROR", Message: fmt.Sprintf("Failed to capture pane %s. Is tmux running?", pane.PaneID), Status: 1}
	}
	result := checkReport{Target: target, Pane: pane.PaneID, Lines: lines, Output: screen.Text}
	if identity != nil {
		result.Identity = &output.TargetIdentity{Name: string(identity.Name), CanonicalName: identity.CanonicalName}
	}
	return result
}

// checkExternalMember is native check_command.rs for a name bound on an
// external host: target.rs resolve_identity observes and reconciles the
// binding through its approved driver, then Host::capture reads the pane.
func (app application) checkExternalMember(ctx context.Context, root home.Root, target string, identity core.Identity,
	binding core.Binding, lines uint64, flush *time.Duration, pin *string,
) output.Report {
	// Native's snapshot keeps a returned pane whose process start could not
	// be sampled; dropped, the reconcile below would detach a binding that
	// is there.
	probe, err := host.SnapshotExternalBinding(ctx, root, process.Runner{}, binding)
	if errors.Is(err, host.ErrDriverUnavailable) {
		return externalRecipientUnavailable(binding.Server.Host)
	}
	if err != nil {
		return externalEndpointFailure(err, &binding.Server)
	}
	if probe.State == core.EndpointProbeUnknown {
		return checkEndpointFailure()
	}
	reconciled, err := reconcileTargetEntry(ctx, app.store, bindingEntry{identity: &identity, binding: &binding}, probe)
	if err != nil {
		return checkIdentityFailure(err)
	}
	pinnedIdentity, failure := app.pinnedReconciled(ctx, identity.ID, reconciled, pin)
	if failure != nil {
		return failure
	}
	if reconciled.state != core.BindingActive || reconciled.entry.binding == nil {
		if reconciled.entry.identity == nil {
			return identityMissing(target)
		}
		return inactiveCheckTarget(target)
	}
	current := reconciled.entry
	current.identity = pinnedIdentity
	if failure := app.flushBeforeCheck(ctx, root, *current.identity, *current.binding,
		ports.PaneRef{Server: current.binding.Server.Socket, PaneID: current.binding.PaneID}, flush); failure != nil {
		return failure
	}
	return captureExternalCheck(ctx, root, target, current.binding.Server, current.binding.PaneID, lines, current.identity)
}

// checkExternalTarget is native check_command.rs for a target in an approved
// external host's syntax: target.rs resolve (shared with channel and talk),
// then Host::capture of the resolved pane.
// NOT PORTED (CLI-14): digest flush_idle for an active member's pane.
func (app application) checkExternalTarget(ctx context.Context, root home.Root, approvals host.ExternalApprovals,
	name, target string, lines uint64,
) output.Report {
	presence, failure := resolveExternalTarget(ctx, root, app.store, approvals, name, target)
	if failure != nil {
		return failure
	}
	return captureExternalCheck(ctx, root, target, presence.server, presence.pane.ID, lines, presence.active.identity)
}

func captureExternalCheck(ctx context.Context, root home.Root, target string, server core.ServerEvidence, paneID string,
	lines uint64, identity *core.Identity,
) output.Report {
	text, err := host.CaptureExternalPane(ctx, root, process.Runner{}, server, paneID, lines)
	if err != nil {
		return externalCaptureFailure(server.Host, paneID, err)
	}
	result := checkReport{Target: target, Pane: paneID, Lines: lines, Output: text}
	if identity != nil {
		result.Identity = &output.TargetIdentity{Name: string(identity.Name), CanonicalName: identity.CanonicalName}
	}
	return result
}

// externalCaptureFailure is native check_command.rs capture_failure for an
// external host: a driver refusal names the driver and its answer; another
// error shows its HostError Display (host.DriverFailure.HostText, which
// covers untrusted drivers and Core's evidence).
// HostError::Process is raised only by native host/nested.rs caller
// ancestry and host/pty.rs, never on an external capture.
func externalCaptureFailure(hostName, paneID string, err error) *output.Failure {
	prefix := fmt.Sprintf("Failed to capture pane %s on host %s: ", paneID, hostName)
	var driver *host.DriverFailure
	switch {
	case errors.As(err, &driver) && driver.Kind == host.DriverRefused:
		return &output.Failure{Code: "ERROR", Status: 1,
			Message: fmt.Sprintf("%sthe %s driver answered %s: %s", prefix, driver.Driver, driver.Code, driver.Message)}
	case errors.As(err, &driver) && driver.HostText() != "":
		return &output.Failure{Code: "ERROR", Status: 1, Message: prefix + driver.HostText()}
	case errors.Is(err, host.ErrDriverUnavailable):
		return &output.Failure{Code: "ERROR", Status: 1, Message: prefix + "Host driver " + hostName + " is not installed."}
	default:
		return &output.Failure{Code: "ERROR", Status: 1, Message: prefix + err.Error()}
	}
}

// checkPTYMember is native check_command.rs for a name bound on the built-in
// host: the member is observed through its supervisor like talk's built-in
// path, then host/pty.rs capture reads the pane.
func (app application) checkPTYMember(ctx context.Context, root home.Root, target string, identity core.Identity,
	binding core.Binding, lines uint64, flush *time.Duration, pin *string,
) output.Report {
	// Native current_name_presence: the supervisor's snapshot, then
	// reconcile_observed; a snapshot error repairs nothing. A kept terminal
	// stays present after its program ends (its pane has no incarnation).
	probe, err := pty.SnapshotMember(ctx, root, binding)
	if err != nil {
		return builtInEndpointFailure(err, &binding.Server, directPTYEvidenceFailure())
	}
	reconciled, err := reconcileTargetEntry(ctx, app.store, bindingEntry{identity: &identity, binding: &binding}, probe)
	if err != nil {
		return checkIdentityFailure(err)
	}
	pinnedIdentity, failure := app.pinnedReconciled(ctx, identity.ID, reconciled, pin)
	if failure != nil {
		return failure
	}
	if reconciled.state != core.BindingActive || reconciled.entry.binding == nil {
		if reconciled.entry.identity == nil {
			return identityMissing(target)
		}
		return inactiveCheckTarget(target)
	}
	current := reconciled.entry
	current.identity = pinnedIdentity
	if failure := app.flushBeforeCheck(ctx, root, *current.identity, *current.binding,
		ports.PaneRef{Server: current.binding.Server.Socket, PaneID: current.binding.PaneID}, flush); failure != nil {
		return failure
	}
	return capturePTYCheck(ctx, target, current.binding.Server.Socket, current.binding.PaneID, lines, current.identity)
}

// checkPTYTarget is native check_command.rs for a pty_ pane: target.rs
// resolve with Host::for_target on the built-in host (shared with talk),
// then host/pty.rs capture.
func (app application) checkPTYTarget(ctx context.Context, root home.Root, target string, lines uint64) output.Report {
	pane, failure := app.resolveDirectPTYPane(ctx, root, target, false)
	if failure != nil {
		return failure
	}
	return capturePTYCheck(ctx, target, pane.snapshot.Pane.Server, pane.snapshot.Pane.PaneID, lines, pane.recipient)
}

func capturePTYCheck(ctx context.Context, target, socket, paneID string, lines uint64, identity *core.Identity) output.Report {
	text, err := pty.CapturePane(ctx, socket, paneID, lines)
	if err != nil {
		// Native capture_failure for the built-in host, an external host
		// named pty: a refused reply is HostError::Evidence Display.
		message := fmt.Sprintf("Failed to capture pane %s on host pty: ", paneID)
		if errors.Is(err, pty.ErrCaptureRefused) {
			message += "Host driver pty: the supervisor refused capture."
		} else {
			// HostError::Pty Display: "Built-in host: " and Rust's io error.
			message += pty.HostErrorText(err)
		}
		return &output.Failure{Code: "ERROR", Message: message, Status: 1}
	}
	result := checkReport{Target: target, Pane: paneID, Lines: lines, Output: text}
	if identity != nil {
		result.Identity = &output.TargetIdentity{Name: string(identity.Name), CanonicalName: identity.CanonicalName}
	}
	return result
}
