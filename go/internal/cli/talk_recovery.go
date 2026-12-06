package cli

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// recoverTalkRuntime mirrors the replacement branch of native delivery.rs
// recover for named tmux talk: once the recorded runtime is conclusively gone,
// the preferred harness's one verified replacement under the same pane is
// admitted as Started. It leaves other hosts and ended-without-replacement
// handling on their existing paths.
func (app application) recoverTalkRuntime(ctx context.Context, root home.Root, identity core.Identity, binding *core.Binding) (*core.Binding, error) {
	if binding.Server.Host != "tmux" || binding.PaneIncarnation == nil ||
		app.caller.probe == nil || app.live.runtimeGone == nil || app.live.replacement == nil {
		return binding, nil
	}

	var preferred *core.DriverName
	if err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		preferred, err = tx.Bindings().ReadPreferredDriver(identity.ID)
		return err
	}); err != nil {
		return nil, err
	}
	if preferred == nil || !preferred.HasNativeResumeRuntime() {
		return binding, nil
	}
	driver := *preferred

	observation, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	samePane := func() bool {
		probe, err := app.caller.probe(observation, pane)
		if err != nil {
			return false
		}
		state, observed := core.EvaluateBinding(identity, binding, probe)
		return state == core.BindingActive && observed.Incarnation != nil
	}
	if !samePane() {
		return binding, nil
	}
	// Native recover: a recorded runtime must be conclusively gone first; a
	// binding with none (a plain program or no admitted session yet) goes
	// straight to the replacement, which session.admit accepts as Started.
	if recorded := binding.Session.Runtime; recorded != nil {
		if gone, err := app.live.runtimeGone(observation, *recorded); err != nil || !gone {
			return binding, nil
		}
	}
	replacement, err := app.live.replacement(observation, binding.PanePID, driver)
	if err != nil || binding.Session.Runtime != nil && replacement == *binding.Session.Runtime || replacement.PID == 0 || !samePane() || observation.Err() != nil {
		return binding, nil
	}

	var committed *core.Binding
	if err := app.store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().RecoverRuntime(identity, *binding, driver, replacement, uint64(wallClock{}.NowMs()))
		return err
	}); err != nil {
		return nil, err
	}
	if committed == nil {
		return binding, nil
	}
	app.refreshRuntimePaneBadge(ctx, root, *committed, false)
	return committed, nil
}
