//go:build darwin || linux

package cli

import (
	"context"
	json "encoding/json/v2"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runAgyStartupHook(ctx context.Context, root home.Root, body []byte, scoped bool) hookReport {
	event, ok := agy.DecodeStartup(body)
	if !ok || event.Transition != agy.StartupStarted || scoped {
		return hookReport{}
	}
	claim, probe, failure := app.caller.observeHook(ctx)
	if failure != nil || probe.Server.Host != "tmux" {
		return hookReport{}
	}
	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil || current == nil {
			return hookReport{}
		}
		defer current.Close()
		store = current
	}
	app.drainProviderSnapshot(ctx, root, store)

	endpoint := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	var target *ports.AgyHookTarget
	var identity *core.Identity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		target, err = tx.Bindings().ReadAgyHookTarget(endpoint)
		if err == nil && target != nil {
			identity, err = tx.Identities().FindByID(target.Binding.IdentityID)
		}
		return err
	})
	if err != nil || target == nil || identity == nil {
		return hookReport{}
	}
	binding := target.Binding
	if binding.Session != (core.BindingSessionState{RuntimeState: "unknown"}) {
		return hookReport{}
	}
	proved := proveAgyStartup(ctx, runtime.Observer{Process: process.Runner{}}, os.Getpid(), *identity, binding, probe)
	if !proved.Valid() {
		return hookReport{}
	}
	var admitted bool
	err = hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
			Target: *target, Runtime: core.ProcessIncarnation{PID: uint64(proved.PID), StartIdentity: proved.Start},
			Session: event.Session, Model: event.Model, ObservedAtMs: hookNowMs(),
		})
		return err
	})
	if err != nil || !admitted {
		return hookReport{}
	}
	text, ok := hookStartContextText(ctx, root, binding, event.Session, probe, false)
	if !ok {
		return hookReport{}
	}
	return hookReport{context: encodeAgyStartContext(text)}
}

func proveAgyStartup(ctx context.Context, observer runtime.Observer, caller int,
	identity core.Identity, binding core.Binding, probe core.EndpointProbe,
) runtime.Incarnation {
	state, pane := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingActive || pane == nil || pane.Incarnation == nil || binding.PaneIncarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		return runtime.Incarnation{}
	}
	main, err := observer.MainInPane(ctx, caller, int(binding.PanePID), "agy")
	if err != nil || !main.Valid() || uint64(main.PID) == binding.PanePID {
		return runtime.Incarnation{}
	}
	// Native Agy movable_process rechecks the already-selected process as
	// the pane's main provider and re-observes its exact start incarnation.
	current, err := observer.MainInPane(ctx, main.PID, int(binding.PanePID), "agy")
	if err != nil || current != main {
		return runtime.Incarnation{}
	}
	return main
}

func encodeAgyStartContext(text string) string {
	if text == "" || len(text) > hookContextLimit {
		return ""
	}
	payload, err := json.Marshal(map[string]any{"injectSteps": []any{
		map[string]any{"systemMessage": map[string]string{"systemMessage": text}},
	}})
	if err != nil {
		return ""
	}
	return string(payload)
}
