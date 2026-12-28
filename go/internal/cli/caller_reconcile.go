package cli

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// reconcileCallerPane is native binding::pane_presence's second binding
// transaction (tmt-core binding/observation.rs:217-257): the binding on the
// caller's observed pane and server is reconciled against that observation
// (touched when active, detached on a lost endpoint, a temporary identity
// retired; a marker mismatch keeps it, #8844) and committed before the command uses or
// refuses the caller. Every implicit pane caller that native resolves
// through identity_context or pane_presence passes here first; explicit
// selectors never do.
func reconcileCallerPane(ctx context.Context, store ports.Store, claim callerClaim, probe core.EndpointProbe) error {
	if store == nil || claim.pane.PaneID == "" || probe.Server.ID == "" {
		return nil
	}
	key := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	now := uint64(time.Now().UnixMilli())
	return store.Write(ctx, func(tx ports.StoreTx) error {
		binding, err := tx.Bindings().FindByEndpoint(key)
		if err != nil || binding == nil || binding.EndpointKey() != key {
			return err
		}
		identity, err := tx.Identities().FindByID(binding.IdentityID)
		if err != nil || identity == nil {
			return err
		}
		state, _ := core.EvaluateBinding(*identity, binding, probe)
		_, err = reconcileBindingEntry(tx, bindingEntry{identity: identity, binding: binding}, state, now)
		return err
	})
}

// reconciledFirst runs reconcileCallerPane in its own committed transaction
// before the command's transaction, so the command's existing error path
// answers a reconcile failure too.
type reconciledFirst struct {
	store ports.Store
	claim callerClaim
	probe core.EndpointProbe
	skip  bool
}

// reconciled wraps store for one implicit selection (see reconcileCallerPane).
func reconciled(store ports.Store, selected identitySelection) reconciledFirst {
	return reconciledFirst{store: store, claim: selected.claim, probe: selected.probe, skip: selected.explicit != nil}
}

// readReconcileWait is how long a read waits to record what it saw of its caller.
const readReconcileWait = 500 * time.Millisecond

// Read answers also while another process writes: it judges the caller by the
// same observation itself, and the next command records it.
func (r reconciledFirst) Read(ctx context.Context, fn func(ports.StoreTx) error) error {
	if !r.skip {
		brief, cancel := context.WithTimeout(ctx, readReconcileWait)
		err := reconcileCallerPane(brief, r.store, r.claim, r.probe)
		late := brief.Err() != nil && ctx.Err() == nil
		cancel()
		if err != nil && !late && !storage.IsBusy(err) {
			return err
		}
	}
	return r.store.Read(ctx, fn)
}

func (r reconciledFirst) Write(ctx context.Context, fn func(ports.StoreTx) error) error {
	if !r.skip {
		if err := reconcileCallerPane(ctx, r.store, r.claim, r.probe); err != nil {
			return err
		}
	}
	return r.store.Write(ctx, fn)
}
