package cli

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var errTalkRuntimeUnverified = errors.New("could not verify the recipient runtime")

// recoverTalkRuntime mirrors native delivery.rs recover for named tmux talk.
// A proved replacement takes precedence. Otherwise, an exact gone runtime is
// recorded as ended and this request is queued without trying live input.
func (app application) recoverTalkRuntime(ctx context.Context, root home.Root, identity core.Identity, binding *core.Binding) (*core.Binding, bool, error) {
	if binding.Server.Host != "tmux" || binding.PaneIncarnation == nil ||
		app.caller.probe == nil || app.live.runtimeLiveness == nil || app.live.replacement == nil {
		return binding, false, nil
	}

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
		return binding, false, nil
	}

	recorded := binding.Session.Runtime
	if recorded != nil {
		state, err := app.live.runtimeLiveness(observation, *recorded)
		if err != nil {
			return nil, false, err
		}
		if observation.Err() != nil {
			return nil, false, observation.Err()
		}
		switch state {
		case runtime.Alive:
			return binding, false, nil
		case runtime.Gone:
			// Only conclusive loss permits replacement or offline settlement.
		default:
			return nil, false, errTalkRuntimeUnverified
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
		if err != nil {
			return nil, false, err
		}
		if recorded != nil && replacement == *recorded {
			replacement = core.ProcessIncarnation{}
		}
	}
	if recorded == nil && replacement.PID == 0 {
		return binding, false, nil
	}
	if !samePane() || observation.Err() != nil {
		return nil, false, errTalkRuntimeUnverified
	}

	offline := replacement.PID == 0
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
		return nil, false, errTalkRuntimeUnverified
	}
	if !offline || binding.Session.RuntimeState != "ended" {
		app.refreshRuntimePaneBadge(ctx, root, *committed, false)
	}
	return committed, offline, nil
}
