package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func validateGuardedAdd(inv invocation) string {
	expect := inv.options["expect"]
	if len(expect) != 64 {
		return "--expect requires a lowercase SHA-256 digest."
	}
	for _, char := range expect {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f') {
			return "--expect requires a lowercase SHA-256 digest."
		}
	}
	pane := inv.operands[0]
	if name, _ := (core.HostTargets{}).PaneIDHost(pane); name != "tmux" && !hostgrammar.HasPaneIDShape(pane) {
		return "Guarded add requires an exact pane ID."
	}
	if inv.has("identity") && !core.ValidUUID(inv.options["identity"]) {
		return "--identity requires a canonical UUID."
	}
	if len(inv.operands) == 2 {
		if _, err := core.ValidateName(inv.operands[1]); err != nil {
			return err.Error()
		}
	}
	return ""
}

type guardedAddRefusal struct {
	styledFailure
	pane    string
	partial bool
}

func (r guardedAddRefusal) JSON() any {
	errorFields := map[string]string{"code": r.Code, "message": r.Message}
	if r.Suggestion != "" {
		errorFields["suggestion"] = r.Suggestion
	}
	status := "refused"
	if r.partial {
		status = "partial"
	}
	// Native binding_command.rs GuardedFailure json (:1168-1172): the error
	// envelope, then status, then pane.
	return (&orderedDocument{}).put("error", errorFields).put("status", status).put("pane", r.pane).value()
}

func (app application) runGuardedAdd(ctx context.Context, root home.Root, inv invocation) (report output.Report) {
	pane := inv.operands[0]
	b := newBindingCLI(app.store, app.caller.lookup)
	b.root = root
	expect := inv.options["expect"]
	socket := inv.options["socket"]
	refuse := func(failure *output.Failure, partial bool) output.Report {
		return guardedAddRefusal{styledFailure{failure}, pane, partial}
	}
	// Native prepare_guarded validates the name with its admitted grammar
	// before observing the candidate, and uses those approvals for adoption.
	approvals := host.ReadExternalApprovals(root)
	targets := approvals.Targets()
	selected := bindingSelection{id: core.IdentityID(inv.options["identity"]), save: inv.has("save")}
	if selected.id == "" {
		name, err := targets.ValidateName(inv.operands[1])
		if err != nil {
			return refuse(bindingFailure("USAGE_ERROR", err.Error(), 1), false)
		}
		selected.name, selected.guardedName = name, true
	}
	var frozen *tmux.PaneSnapshot
	var external *guardedExternalTarget
	var failure *output.Failure
	if name, _ := targets.PaneIDHost(pane); name == "tmux" {
		frozen, failure = b.guardedTmuxCandidate(ctx, root, pane, socket, expect)
	} else {
		external, failure = b.guardedExternalCandidate(ctx, root, approvals, pane, socket, expect)
	}
	if failure != nil {
		return refuse(failure, false)
	}
	if b.store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return refuse(storeOpenFailure(err, bindingFailure("IDENTITY_ERROR", "Could not open identity storage.", 1)), false)
		}
		b.store = opened
		defer func() {
			if err := opened.Close(); err != nil && report.ExitStatus() == 0 {
				report = refuse(bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1), true)
			}
		}()
	}
	var bound bindingEntry
	var already, partial bool
	if external != nil {
		bound, already, partial, failure = b.bindGuardedExternal(ctx, *external, selected, expect)
	} else {
		bound, already, partial, failure = b.bindGuardedTmux(ctx, *frozen, selected, expect)
	}
	if failure != nil {
		return refuse(failure, partial)
	}
	status := "bound"
	if already {
		status = "already_bound"
	}
	names := guardedAgentNaming{}
	if external != nil {
		var failure *output.Failure
		names, failure = guardedNameExternalAgent(ctx, external.endpoint, *bound.binding, *bound.identity)
		if failure != nil {
			return refuse(failure, true)
		}
	}
	return guardedAddSuccess{bindingReport{document: struct {
		Version int    `json:"version"`
		Status  string `json:"status"`
		boundIdentityDocument
		AgentName *agentNameDocument  `json:"agentName,omitempty"`
		Warnings  []map[string]string `json:"warnings,omitempty"`
	}{1, status, boundIdentityJSON(bound.identity, pane), names.agentName, names.warnings}, render: func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "Bound %q on %s\n", bound.identity.Name, pane)
		return err
	}}, names.diagnostic, names.hint}
}

type guardedTmuxHost interface {
	EnsureServerIDForPane(context.Context, tmux.PaneSnapshot) (string, error)
}

func (b bindingCLI) bindGuardedTmux(ctx context.Context, frozen tmux.PaneSnapshot, selected bindingSelection, expect string) (entry bindingEntry, alreadyBound, partial bool, failure *output.Failure) {
	host, ok := b.host.(guardedTmuxHost)
	if !ok {
		return bindingEntry{}, false, false, bindingUnverified()
	}
	if _, failure := b.recheckGuardedTmux(ctx, frozen, expect); failure != nil {
		return bindingEntry{}, false, false, failure
	}
	// guardedOwner refuses a fenced marker without a matching orphan claim.
	selected.markerRead = true
	existing, occupied, failure := b.guardedOwner(ctx, tmuxDiscoveryCandidate(frozen), selected)
	if failure != nil {
		return bindingEntry{}, false, false, failure
	}
	if _, failure := b.recheckGuardedTmux(ctx, frozen, expect); failure != nil {
		return bindingEntry{}, false, false, failure
	}
	serverID, err := host.EnsureServerIDForPane(ctx, frozen)
	if err != nil {
		return bindingEntry{}, false, true, bindingUnverified()
	}
	frozen.Server.ID = serverID
	pane, failure := b.recheckGuardedTmux(ctx, frozen, expect)
	if failure != nil {
		return bindingEntry{}, false, true, failure
	}
	target := core.Binding{ID: core.BindingID(talkUUID()), Server: pane.Server, PaneID: pane.Pane.PaneID,
		PanePID: pane.Process.PID, PaneIncarnation: &pane.Process.StartIdentity}
	if occupied {
		result, failure := b.reuseBinding(ctx, existing, selected, target.EndpointKey(), false)
		return result, true, true, failure
	}
	identity, reservation, created, failure := b.reserveBinding(ctx, selected, existing, target)
	if failure != nil {
		return bindingEntry{}, false, true, failure
	}
	result, failure := b.publishGuardedReservation(ctx, *identity, reservation, existing.binding, selected, b.tmuxPublication(), func() *output.Failure {
		_, failure := b.recheckGuardedTmux(ctx, frozen, expect)
		return failure
	})
	result.identityCreated = created && failure == nil
	return result, false, true, failure
}

func (b bindingCLI) publishGuardedReservation(ctx context.Context, identity core.Identity, reservation core.BindingReservation,
	old *core.Binding, selected bindingSelection, endpoint bindingPublication, recheck func() *output.Failure,
) (bindingEntry, *output.Failure) {
	if failure := recheck(); failure != nil {
		b.compensatePublication(ctx, reservation, identity, false, endpoint)
		return bindingEntry{}, failure
	}
	now := b.now()
	if now > reservation.ExpiresAtMs || reservation.ExpiresAtMs-now < 4_000 || ctx.Err() != nil {
		b.compensatePublication(ctx, reservation, identity, false, endpoint)
		return bindingEntry{}, bindingUnverified()
	}
	return b.publishReservedBinding(ctx, identity, reservation, old, selected, endpoint)
}

// guardedOwner checks the selection and endpoint in the same read snapshot.
func (b bindingCLI) guardedOwner(ctx context.Context, target discoveryCandidate, selected bindingSelection) (bindingEntry, bool, *output.Failure) {
	pane, fence := target.row.Pane, target.fence
	var existing bindingEntry
	var occupied *core.Binding
	key := core.EndpointKey{Host: fence.server.Host, ServerID: fence.server.ID, PaneID: pane}
	err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		existing, err = readBindingSelection(tx, selected)
		if err != nil {
			return err
		}
		if selected.guardedName && existing.identity != nil {
			return bindingNameTaken(selected.name.DisplayName())
		}
		if selected.id != "" && existing.identity == nil {
			return identityMissing(string(selected.id))
		}
		if key.ServerID != "" {
			occupied, err = tx.Bindings().FindByEndpoint(key)
		}
		return err
	})
	if err != nil {
		return bindingEntry{}, false, bindingRejected(err)
	}
	if occupied != nil {
		if existing.identity == nil || occupied.IdentityID != existing.identity.ID {
			return bindingEntry{}, false, bindingFailure("PANE_ALREADY_BOUND", "Pane is already bound to another name.", 5)
		}
		probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: fence.server, Panes: []core.PaneObservation{{
			ID: pane, PID: fence.process.PID, Incarnation: &fence.process.StartIdentity, Marker: fence.marker,
		}}}
		if state, _ := core.EvaluateBinding(*existing.identity, occupied, probe); state != core.BindingActive {
			return bindingEntry{}, false, bindingUnverified()
		}
		return existing, true, nil
	}
	// Only a plain add's verified orphan claim (orphanRecovery) may replace
	// a marker; guarded add never sets one.
	if fence.marker != nil && (selected.orphan == nil || selected.orphan.marker != *fence.marker) {
		return bindingEntry{}, false, bindingUnverified()
	}
	// The binding a move stopped is not a competitor: native move_binding
	// binds the destination over it, as the tmux bind skips it.
	if existing.binding != nil && !movedBinding(existing.binding, selected.moving) {
		state, _ := core.EvaluateBinding(*existing.identity, existing.binding, b.guardedRecordedProbe(ctx, *existing.binding))
		switch state {
		case core.BindingActive:
			return bindingEntry{}, false, b.nameActive(ctx, *existing.identity, *existing.binding, false)
		case core.BindingEndpointLost:
			if existing.identity.Lifetime == core.LifetimeTemporary {
				return bindingEntry{}, false, bindingUnverified()
			}
		default:
			return bindingEntry{}, false, bindingUnverified()
		}
		if existing.binding.Server.Host == fence.server.Host && existing.binding.Server.Socket == fence.server.Socket && existing.binding.PaneID == pane {
			if sameServerRun(existing.binding.Server, fence.server) {
				return bindingEntry{}, false, guardedHostPaneChanged(fence.server.Host)
			}
			// The panes of some hosts outlive a restart of the server.
			if alive := recordedAlive(ctx, *existing.binding); alive != 0 {
				return bindingEntry{}, false, bindingFailure("NAME_ALREADY_ACTIVE", fmt.Sprintf(
					"%s may still run from before %s started again (process %d), so nothing was started. End that process, then run this command again.",
					existing.identity.Name, fence.server.Host, alive), 5)
			}
		}
	}
	return existing, false, nil
}

func (b bindingCLI) recheckGuardedTmux(ctx context.Context, frozen tmux.PaneSnapshot, expect string) (*tmux.PaneSnapshot, *output.Failure) {
	host, ok := b.host.(markedHost)
	if !ok {
		return nil, bindingUnverified()
	}
	fresh, failure := observeGuardedTmux(ctx, host, frozen.Pane.Server, frozen.Pane.PaneID, frozen.Server.PID)
	if failure != nil {
		return nil, failure
	}
	fence := tmuxDiscoveryCandidate(*fresh).fence
	if fresh.Reason != "" || frozen.Server.ID != "" && fresh.Server.ID != frozen.Server.ID ||
		discoveryDigest(fence, fresh.Pane.PaneID, discoveryDriver(fresh.Command)) != expect {
		return nil, guardedPaneChanged()
	}
	return fresh, nil
}

// guardedTmuxCandidate mirrors native discovery::guarded_candidate: it reads
// one exact pane and a bounded ownership snapshot, before opening any writer
// or initializing a server or pane marker.
func (b bindingCLI) guardedTmuxCandidate(ctx context.Context, root home.Root, pane, explicit, expect string) (*tmux.PaneSnapshot, *output.Failure) {
	host, ok := b.host.(markedHost)
	if !ok {
		return nil, bindingUnverified()
	}
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	socket := b.socket(explicit)
	var expectedPID uint64
	if explicit == "" {
		claim, _ := b.lookup("TMUX")
		_, pid, _, valid := parseTmuxClaim(claim)
		if claim != "" && !valid {
			return nil, bindingUnverified()
		}
		expectedPID = pid
	}
	if !filepath.IsAbs(socket) {
		return nil, bindingUnverified()
	}
	frozen, failure := observeGuardedTmux(ctx, host, socket, pane, expectedPID)
	if failure != nil {
		return nil, failure
	}
	page, err := storage.ReadDiscovery(ctx, root, "tmux", socket)
	if ctx.Err() != nil {
		return nil, guardedPaneChanged()
	}
	if err != nil {
		return nil, bindingFailure("RECONCILIATION_FAILED", err.Error(), 1)
	}
	if !guardedDiscoveryMatches(page, tmuxDiscoveryCandidate(*frozen), expect) {
		return nil, guardedPaneChanged()
	}
	return frozen, nil
}

func observeGuardedTmux(ctx context.Context, host markedHost, socket, pane string, expectedPID uint64) (*tmux.PaneSnapshot, *output.Failure) {
	observed, err := host.Discover(ctx, socket, pane)
	if err != nil {
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return nil, bindingFailure("CLEANUP_ERROR", err.Error(), 1)
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, bindingFailure("TMUX_PERMISSION_DENIED", "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation. No pane input occurred.", 1)
		}
		return nil, bindingFailure("RECONCILIATION_FAILED", err.Error(), 1)
	}
	if observed.Truncated || len(observed.Candidates) != 1 {
		return nil, guardedPaneChanged()
	}
	frozen := observed.Candidates[0]
	if frozen.Pane.PaneID != pane || frozen.Pane.Server != socket ||
		expectedPID != 0 && frozen.Server.PID != expectedPID {
		return nil, guardedPaneChanged()
	}
	return &frozen, nil
}

func guardedPaneChanged() *output.Failure { return guardedHostPaneChanged("tmux") }

func guardedHostPaneChanged(name string) *output.Failure {
	return bindingFailure("PANE_CHANGED", fmt.Sprintf("Host driver %s: discovery target changed or cannot be verified.", name), 3)
}

func guardedDiscoveryMatches(page storage.DiscoveryPage, candidate discoveryCandidate, expect string) bool {
	var owners []storage.DiscoveryEntry
	for _, owner := range page.Entries {
		if owner.Binding.PaneID == candidate.row.Pane {
			owners = append(owners, owner)
		}
	}
	row := classifyDiscovery(candidate, owners)
	return !page.Truncated && row.Adoptable && row.Expect != nil && *row.Expect == expect
}

func sameServerRun(a, b core.ServerEvidence) bool {
	return a.Host == b.Host && a.Socket == b.Socket && a.PID == b.PID && a.StartTime == b.StartTime
}

// recordedAlive is a process that a binding records and that has not provably
// ended, or 0. One that cannot be read counts as alive.
func recordedAlive(ctx context.Context, binding core.Binding) uint64 {
	recorded := []core.ProcessIncarnation{{PID: binding.Server.PID, StartIdentity: binding.Server.StartTime}}
	pane := core.ProcessIncarnation{PID: binding.PanePID}
	if binding.PaneIncarnation != nil {
		pane.StartIdentity = *binding.PaneIncarnation
	}
	recorded = append(recorded, pane)
	for _, process := range []*core.ProcessIncarnation{binding.Session.Runtime, binding.Session.LaunchOwner} {
		if process != nil {
			recorded = append(recorded, *process)
		}
	}
	for _, one := range recorded {
		if one.PID == 0 || one.PID > math.MaxInt32 {
			return max(one.PID, 1)
		}
		seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, int(one.PID))
		if err != nil || seen.State != runtime.Gone &&
			seen.Match(runtime.Incarnation{PID: int(one.PID), Start: one.StartIdentity}) != runtime.Gone {
			return one.PID
		}
	}
	return 0
}
