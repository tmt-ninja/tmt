package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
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
	return map[string]any{"pane": r.pane, "status": status, "error": errorFields}
}

func (app application) runGuardedAdd(ctx context.Context, root home.Root, inv invocation) (report output.Report) {
	pane := inv.operands[0]
	b := newBindingCLI(app.store, app.caller.lookup)
	expect := inv.options["expect"]
	frozen, failure := b.guardedTmuxCandidate(ctx, root, pane, inv.options["socket"], expect)
	refuse := func(failure *output.Failure, partial bool) output.Report {
		return guardedAddRefusal{styledFailure{failure}, pane, partial}
	}
	if failure != nil {
		return refuse(failure, false)
	}
	selected := bindingSelection{id: core.IdentityID(inv.options["identity"]), save: inv.has("save")}
	if selected.id == "" {
		name, err := core.ValidateName(inv.operands[1])
		if err != nil {
			return refuse(bindingRejected(err), false)
		}
		selected.name, selected.guardedName = name, true
	}
	if b.store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return refuse(bindingFailure("IDENTITY_ERROR", "Could not open identity storage.", 1), false)
		}
		b.store = opened
		defer func() {
			if err := opened.Close(); err != nil && report.ExitStatus() == 0 {
				report = refuse(bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1), true)
			}
		}()
	}
	bound, already, partial, failure := b.bindGuardedTmux(ctx, *frozen, selected, expect)
	if failure != nil {
		return refuse(failure, partial)
	}
	status := "bound"
	if already {
		status = "already_bound"
	}
	return bindingReport{document: struct {
		Version int    `json:"version"`
		Status  string `json:"status"`
		boundIdentityDocument
	}{1, status, boundIdentityJSON(bound.identity, pane)}, render: func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "Bound %q on %s\n", bound.identity.Name, pane)
		return err
	}}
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
	existing, occupied, failure := b.guardedTmuxOwner(ctx, frozen, selected)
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
	identity, reservation, failure := b.reserveBinding(ctx, selected, existing, target)
	if failure != nil {
		return bindingEntry{}, false, true, failure
	}
	if _, failure := b.recheckGuardedTmux(ctx, frozen, expect); failure != nil {
		b.compensateBinding(ctx, reservation, *identity, false)
		return bindingEntry{}, false, true, failure
	}
	now := b.now()
	if now > reservation.ExpiresAtMs || reservation.ExpiresAtMs-now < 4_000 || ctx.Err() != nil {
		b.compensateBinding(ctx, reservation, *identity, false)
		return bindingEntry{}, false, true, bindingUnverified()
	}
	result, failure := b.publishBinding(ctx, *identity, reservation, existing.binding, selected)
	return result, false, true, failure
}

// guardedTmuxOwner takes the same short read snapshot for the selection and
// endpoint. Canonical name reuse refuses before the first tmux write.
func (b bindingCLI) guardedTmuxOwner(ctx context.Context, pane tmux.PaneSnapshot, selected bindingSelection) (bindingEntry, bool, *output.Failure) {
	var existing bindingEntry
	var occupied *core.Binding
	key := core.EndpointKey{Host: "tmux", ServerID: pane.Server.ID, PaneID: pane.Pane.PaneID}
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
		probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: pane.Server, Panes: []core.PaneObservation{{
			ID: pane.Pane.PaneID, PID: pane.Process.PID, Incarnation: &pane.Process.StartIdentity, Marker: pane.Marker,
		}}}
		if state, _ := core.EvaluateBinding(*existing.identity, occupied, probe); state != core.BindingActive {
			return bindingEntry{}, false, bindingUnverified()
		}
		return existing, true, nil
	}
	if pane.Marker != nil {
		return bindingEntry{}, false, bindingUnverified()
	}
	if existing.binding != nil {
		state, _ := core.EvaluateBinding(*existing.identity, existing.binding, b.recordedProbe(ctx, *existing.binding))
		switch state {
		case core.BindingActive:
			return bindingEntry{}, false, bindingFailure("NAME_ALREADY_ACTIVE", "Name is already active on another pane.", 5)
		case core.BindingEndpointLost:
			if existing.identity.Lifetime == core.LifetimeTemporary {
				return bindingEntry{}, false, bindingUnverified()
			}
		default:
			return bindingEntry{}, false, bindingUnverified()
		}
		if existing.binding.Server.Socket == pane.Pane.Server && existing.binding.PaneID == pane.Pane.PaneID {
			return bindingEntry{}, false, guardedPaneChanged()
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
	if name, _ := (core.HostTargets{}).PaneIDHost(pane); name != "tmux" {
		// NOT PORTED (CLI-05): exact external pane selection and server registration.
		return nil, bindingUnavailable("--expect/--identity for this host")
	}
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
	var owners []storage.DiscoveryEntry
	for _, owner := range page.Entries {
		if owner.Binding.PaneID == pane {
			owners = append(owners, owner)
		}
	}
	row := classifyDiscovery(tmuxDiscoveryCandidate(*frozen), owners)
	if page.Truncated || !row.Adoptable || row.Expect == nil || *row.Expect != expect {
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
			return nil, bindingFailure("TMUX_PERMISSION_DENIED", "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation, or allow the socket. No pane input occurred.", 1)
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

func guardedPaneChanged() *output.Failure {
	return bindingFailure("PANE_CHANGED", "Host driver tmux: discovery target changed or cannot be verified.", 3)
}
