package cli

import (
	"context"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runSharedCodexLifecycle(ctx context.Context, root home.Root, scope channel.CodexHookScope,
	event codex.LifecycleHook,
) output.Report {
	lease, err := channel.FindCodexHookLease(ctx, root, scope, event.Session, event.Transition != codex.HookEnded)
	if err != nil {
		return codexHookReport{}
	}
	if lease == nil || app.caller.probe == nil {
		return hookReport{}
	}
	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil {
			return codexHookReport{}
		}
		if current == nil {
			return hookReport{}
		}
		defer current.Close()
		store = current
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
		return codexHookReport{}
	}
	if binding == nil || !lease.MatchesBinding(*identity, *binding) {
		return hookReport{}
	}
	probe, err := app.caller.probe(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
	if err != nil {
		return codexHookReport{}
	}
	observer := runtime.Observer{Process: process.Runner{}}
	proved, err := lease.Prove(ctx, *identity, *binding, probe, observer, os.Getpid())
	if err != nil {
		return codexHookReport{}
	}
	if !proved {
		return hookReport{}
	}
	if event.Transition == codex.HookForked ||
		binding.Session.RuntimeState != "running" && event.Transition != codex.HookEnded {
		return codexHookReport{}
	}
	evidence := codexHookEvidence{expected: *binding, owner: *binding.Session.LaunchOwner,
		main: *binding.Session.Runtime, observedAt: hookNowMs(), mode: core.ResumeRuntimeShared}
	if err := commitCodexHook(ctx, store, event, evidence); err != nil {
		return codexHookReport{}
	}
	return hookReport{}
}
