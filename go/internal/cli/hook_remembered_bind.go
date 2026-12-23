package cli

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// rememberedHookCaller is the verified caller of a starting provider hook:
// its pane claim and, when it is not tmux, the built-in member or the
// approved external host's caller.
type rememberedHookCaller struct {
	callerClaim
	member   *pty.MemberCallerEvidence
	external *host.ExternalHookCaller
}

// bindRememberedStart is native provider_hook_command.rs bind_remembered: a
// starting provider in a verified, unmarked pane with no binding binds the
// sole saved identity that remembers exactly this session for harness
// (#5401). It supplies only the exact identity choice and frozen pane to
// the existing reservation/publish/activate binder; it cannot provision a
// root or replace a marker found after the initial proof. Any refusal is
// nil, and the caller keeps the unbound hint.
func (app application) bindRememberedStart(ctx context.Context, root home.Root, store ports.Store, caller rememberedHookCaller,
	probe core.EndpointProbe, pane core.PaneObservation, harness core.DriverName, session string,
) *core.EndpointProbe {
	var candidate *core.ResumeSnapshot
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		candidate, err = tx.Bindings().ReadRememberedStart(harness, session)
		return err
	})
	if err != nil || candidate == nil || candidate.Selected == nil ||
		// The Agy port keeps its default-mode selection (CLI-29b2).
		harness == core.DriverAgy && candidate.Selected.Mode != "default" ||
		pane.Incarnation == nil || !commitWindowOpen(ctx, time.Now()) {
		return nil
	}
	// Freeze the verified server and pane incarnation for every binder probe.
	claim := caller.callerClaim
	claim.server = probe.Server
	claim.process = core.ProcessIncarnation{PID: pane.PID, StartIdentity: *pane.Incarnation}
	binder := newBindingCLI(store, app.caller.lookup)
	binder.root = root
	if caller.external != nil {
		adoption, err := caller.external.OpenAdoption()
		if err != nil {
			return nil
		}
		return binder.bindRememberedPane(ctx, root, claim, candidate,
			bindingPublication{adoption.PublishBinding, adoption.ProbeBinding, adoption.ClearBinding})
	}
	if member := caller.member; member != nil {
		return binder.bindRememberedPane(ctx, root, claim, candidate, bindingPublication{
			publish: func(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
				return member.PublishBinding(ctx, root, binding, identity, nil)
			},
			probe: func(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
				return observePTYBinding(ctx, root, binding)
			},
			clear: func(ctx context.Context, binding core.Binding, _ core.Identity) (bool, error) {
				return member.ClearBinding(ctx, root, binding)
			},
		})
	}
	entry, failure := binder.bind(ctx, claim.pane, claim, bindingSelection{id: candidate.Identity.ID, rememberedStart: candidate})
	if failure != nil || entry.identity == nil || entry.binding == nil || entry.identity.ID != candidate.Identity.ID {
		return nil
	}
	fresh, err := binder.host.ProbeBinding(ctx, claim.pane)
	state, _ := core.EvaluateBinding(*entry.identity, entry.binding, fresh)
	if err != nil || !claim.matchesProbe(fresh) || state != core.BindingActive {
		return nil
	}
	return &fresh
}

// bindRememberedPane reuses reserve/publish/activate with frozen PTY or
// external pane coordinates. Compensation uses the same exact pane.
func (b bindingCLI) bindRememberedPane(ctx context.Context, root home.Root, claim callerClaim,
	candidate *core.ResumeSnapshot, endpoint bindingPublication,
) *core.EndpointProbe {
	if old := candidate.PriorBinding; old != nil {
		var err error
		selection := bindingSelection{id: candidate.Identity.ID, rememberedStart: candidate,
			destination: core.EndpointKey{Host: claim.server.Host, ServerID: claim.server.ID, PaneID: claim.pane.PaneID}}
		candidate, err = b.reconcilePriorBinding(ctx, selection, candidate, b.probePriorBinding(ctx, root, *old))
		if err != nil || candidate.PriorBinding != nil {
			return nil
		}
	}

	selected := bindingSelection{id: candidate.Identity.ID, rememberedStart: candidate}
	existing := bindingEntry{identity: &candidate.Identity}
	target := core.Binding{ID: core.BindingID(talkUUID()), Server: claim.server, PaneID: claim.pane.PaneID,
		PanePID: claim.process.PID, PaneIncarnation: &claim.process.StartIdentity}
	identity, reservation, _, failure := b.reserveBinding(ctx, selected, existing, target)
	if failure != nil {
		return nil
	}
	probe := endpoint.probe
	endpoint.probe = func(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
		current, err := probe(ctx, binding)
		if err != nil {
			return core.EndpointProbe{}, err
		}
		if current.State != core.EndpointProbeLive || len(current.Panes) != 1 ||
			current.Panes[0].ID != claim.pane.PaneID || !claim.matchesEndpoint(current.Server, &current.Panes[0]) {
			return core.EndpointProbe{}, pty.ErrTerminalUnverified
		}
		return current, nil
	}
	entry, failure := b.publishReservedBinding(ctx, *identity, reservation, nil, selected, endpoint)
	if failure != nil || entry.identity == nil || entry.binding == nil || entry.identity.ID != candidate.Identity.ID {
		return nil
	}
	fresh, err := endpoint.probe(ctx, *entry.binding)
	if state, _ := core.EvaluateBinding(*entry.identity, entry.binding, fresh); err != nil || state != core.BindingActive {
		return nil
	}
	return &fresh
}

// hookOffTmux reports a callback, of a start or a later turn, whose caller
// names a built-in member (TMT_PTY_*) or an approved external host's pane.
func (app application) hookOffTmux(ctx context.Context, root home.Root) bool {
	if app.caller.lookup == nil {
		return false
	}
	_, pane := app.caller.lookup("TMT_PTY_PANE")
	_, socket := app.caller.lookup("TMT_PTY_SOCKET")
	name, unambiguous := app.hookHostName(ctx, host.ReadExternalApprovals(root), app.caller.ancestry)
	return pane || socket || !unambiguous || name != ""
}

// observeStartingHookCaller is the built-in or external caller of a
// starting provider hook, with the member or host evidence the remembered
// binder publishes through (the Agy caller owner, unmarked allowed).
func (app application) observeStartingHookCaller(ctx context.Context, root home.Root) (hookCallerObservation, *output.Failure) {
	// Native host/pty.rs resolve names the built-in server by its recorded
	// supervisor UUID; an unmarked pane advertises none, and without it the
	// remembered bind has no server to bind (run 47674664428).
	caller, probe, failure := app.observeAgyCaller(ctx, root, true, false, true)
	if failure != nil {
		return hookCallerObservation{}, failure
	}
	return hookCallerObservation{claim: caller.callerClaim, probe: probe, member: caller.member, external: caller.external}, nil
}

// rebindRememberedHookCaller is the unbound branch of native
// verified_caller for a start event: an unmarked tmux pane with no binding
// tries bind_remembered for the starting session, and a fresh probe
// continues the callback as Bound. A built-in or external caller publishes
// through its member or host evidence like the Agy start.
func (app application) rebindRememberedHookCaller(ctx context.Context, root home.Root, current hookCallerObservation,
	harness core.DriverName, session string,
) *core.EndpointProbe {
	if session == "" || len(current.probe.Panes) != 1 {
		return nil
	}
	if current.probe.Server.Host != "tmux" && current.member == nil && current.external == nil {
		// An earlier observation without evidence (Pi's verified caller).
		evidence, failure := app.observeStartingHookCaller(ctx, root)
		if failure != nil || evidence.claim.pane.PaneID != current.claim.pane.PaneID || evidence.probe.Server != current.probe.Server {
			return nil
		}
		current.member, current.external = evidence.member, evidence.external
	}
	store := app.store
	if store == nil {
		opened, err := openExistingHookStore(ctx, root)
		if err != nil || opened == nil {
			return nil
		}
		defer opened.Close()
		store = opened
	}
	return app.bindRememberedStart(ctx, root, store, rememberedHookCaller{current.claim, current.member, current.external},
		current.probe, current.probe.Panes[0], harness, session)
}
