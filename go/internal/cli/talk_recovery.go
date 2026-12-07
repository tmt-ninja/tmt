package cli

import (
	"context"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// recoverTalkRuntime mirrors native delivery.rs recover for named tmux talk.
// A proved replacement takes precedence. Otherwise, an exact gone runtime is
// recorded as ended and this request is queued without trying live input.
func (app application) recoverTalkRuntime(ctx context.Context, root home.Root, identity core.Identity, binding *core.Binding) (*core.Binding, bool, error) {
	if !app.canObserveTalkRuntime(binding) || app.live.replacement == nil {
		return binding, false, nil
	}

	observation, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if !app.observeTalkPane(observation, identity, binding) {
		return binding, false, nil
	}

	recorded := binding.Session.Runtime
	if recorded != nil {
		state, err := app.live.runtimeLiveness(observation, *recorded)
		if err != nil || observation.Err() != nil || state != runtime.Gone {
			return binding, false, nil
		}
	}

	var preferred *core.DriverName
	if err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		preferred, err = tx.Bindings().ReadPreferredDriver(identity.ID)
		return err
	}); err != nil {
		return nil, false, err
	}
	var replacement core.ProcessIncarnation
	if preferred != nil && preferred.HasNativeResumeRuntime() {
		var err error
		replacement, err = app.live.replacement(observation, binding.PanePID, *preferred)
		if err != nil || observation.Err() != nil || recorded != nil && replacement == *recorded {
			replacement = core.ProcessIncarnation{}
		}
	}
	if recorded == nil && replacement.PID == 0 {
		return binding, false, nil
	}
	offline := replacement.PID == 0
	if !offline && (!app.observeTalkPane(observation, identity, binding) || observation.Err() != nil) {
		return binding, false, nil
	}
	var committed *core.Binding
	if err := app.store.Write(ctx, func(tx ports.StoreTx) error {
		now := uint64(wallClock{}.NowMs())
		var err error
		if offline {
			committed, err = tx.Bindings().RecordRuntimeLost(identity, *binding, now)
		} else {
			committed, err = tx.Bindings().RecoverRuntime(identity, *binding, *preferred, replacement, now)
		}
		return err
	}); err != nil {
		return nil, false, err
	}
	if committed == nil {
		return binding, false, nil
	}
	if !offline || binding.Session.RuntimeState != "ended" {
		app.refreshRuntimePaneBadge(ctx, root, *committed, false)
	}
	return committed, offline, nil
}

// observeTalkRuntimeOffline is native delivery::status's fresh sample after
// recovery. An inconclusive sample or a changed entry establishes nothing;
// normal delivery still has to prove its own live target before typing.
func (app application) observeTalkRuntimeOffline(ctx context.Context, identity core.Identity, binding *core.Binding) (bool, error) {
	if !app.canObserveTalkRuntime(binding) || binding.Session.Runtime == nil {
		return false, nil
	}
	observation, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if !app.observeTalkPane(observation, identity, binding) {
		return false, nil
	}
	state, err := app.live.runtimeLiveness(observation, *binding.Session.Runtime)
	if err != nil || observation.Err() != nil || state != runtime.Gone {
		return false, nil
	}
	current, currentBinding, err := app.sendNowRecipient(ctx, identity.ID)
	return current != nil && *current == identity && reflect.DeepEqual(currentBinding, binding), err
}

func (app application) canObserveTalkRuntime(binding *core.Binding) bool {
	return binding.Server.Host == "tmux" && binding.PaneIncarnation != nil &&
		app.caller.probe != nil && app.live.runtimeLiveness != nil
}

func (app application) observeTalkPane(ctx context.Context, identity core.Identity, binding *core.Binding) bool {
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	probe, err := app.caller.probe(ctx, pane)
	if err != nil {
		return false
	}
	state, observed := core.EvaluateBinding(identity, binding, probe)
	return state == core.BindingActive && observed.Incarnation != nil
}
