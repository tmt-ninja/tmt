package cli

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// recoverTalkClaude mirrors the replacement branch of native delivery::status
// for named tmux talk. It leaves other hosts and ended-without-replacement
// handling on their existing paths.
func (app application) recoverTalkClaude(ctx context.Context, root home.Root, identity core.Identity, binding *core.Binding) (*core.Binding, error) {
	if binding.Server.Host != "tmux" || binding.PaneIncarnation == nil ||
		binding.Session.Runtime == nil || binding.Session.PlainProgram != nil ||
		app.caller.probe == nil || app.live.claudeReplacement == nil {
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
	if preferred == nil || *preferred != core.DriverClaude {
		return binding, nil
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
		return binding, nil
	}
	replacement, err := app.live.claudeReplacement(observation, binding.PanePID, *binding.Session.Runtime)
	if err != nil || replacement.PID == 0 || !samePane() || observation.Err() != nil {
		return binding, nil
	}

	var committed *core.Binding
	if err := app.store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().RecoverClaudeRuntime(identity, *binding, replacement, uint64(wallClock{}.NowMs()))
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
