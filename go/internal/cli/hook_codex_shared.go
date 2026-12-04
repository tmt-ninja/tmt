package cli

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) withSharedCodexHook(ctx context.Context, root home.Root, scope channel.CodexHookScope,
	session string, wait, drainBeforeSnapshot bool, runner ports.Process, apply func(ports.Store, codexHookEvidence) error,
) error {
	return app.withSharedCodexHookProof(ctx, root, scope, session, wait, drainBeforeSnapshot, runner, 0, apply)
}

func (app application) withSharedCodexHookProof(ctx context.Context, root home.Root, scope channel.CodexHookScope,
	session string, wait, drainBeforeSnapshot bool, runner ports.Process,
	digestHostPID int, apply func(ports.Store, codexHookEvidence) error,
) error {
	lease, err := channel.FindCodexHookLease(ctx, root, scope, session, wait)
	if err != nil || lease == nil || app.caller.probe == nil {
		return err
	}
	fullDigest := digestHostPID != 0
	if fullDigest && !lease.MatchesReadyServerPID(digestHostPID) {
		return nil
	}
	store, closeStore, err := app.openCodexHookStore(ctx, root)
	if err != nil || store == nil {
		return err
	}
	defer closeStore()
	if drainBeforeSnapshot {
		app.drainProviderSnapshot(ctx, root, store)
	}
	var identity *core.Identity
	var binding *core.Binding
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = tx.Identities().FindByID(lease.IdentityID())
		if err != nil || identity == nil {
			return err
		}
		binding, err = tx.Bindings().FindByIdentity(identity.ID)
		return err
	})
	if err != nil {
		if fullDigest {
			return digestCallerStorageRefusal(ctx, err)
		}
		return err
	}
	if binding == nil || !lease.MatchesBinding(*identity, *binding) {
		return nil
	}
	probe, err := app.caller.probe(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
	if fullDigest && (err != nil || probe.State != core.EndpointProbeLive) {
		if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
			return hookDigestRefusal("launch:deadline")
		}
		return hookDigestRefusal("launch:caller:pane")
	}
	if err != nil {
		return err
	}
	observer := runtime.Observer{Process: runner}
	prove := lease.Prove
	if fullDigest {
		prove = lease.ProveDigest
	}
	proved, err := prove(ctx, *identity, *binding, probe, observer, os.Getpid())
	if fullDigest {
		switch {
		case errors.Is(err, runtime.ErrSharedCodexDigestCallerUnobserved):
			return digestCallerProcessRefusal(ctx)
		case errors.Is(err, channel.ErrCodexDigestForegroundUnproved):
			return hookDigestRefusal("launch:process")
		}
	}
	if err != nil || !proved {
		return err
	}
	return apply(store, codexHookEvidence{expected: *binding, owner: *binding.Session.LaunchOwner,
		main: *binding.Session.Runtime, observedAt: hookNowMs(), mode: core.ResumeRuntimeShared, probe: probe})
}
