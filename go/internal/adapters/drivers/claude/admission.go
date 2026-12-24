//go:build darwin || linux

package claude

import (
	"context"
	"errors"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// StartupCapture holds the binding and launch captured by the caller. Owner
// comes from the stored launch intent or the admitted binding. StartupInput
// comes from the invocation's captured interactive, empty-prompt selection.
type StartupCapture struct {
	Identity     core.Identity
	Binding      core.Binding
	Probe        core.EndpointProbe
	Owner        core.ProcessIncarnation
	StartupInput bool
	ObservedAtMs uint64
	// AdmittedWriteContext scopes the verified writer's budget and diagnostics.
	// Early startup staging keeps its existing context and failure handling.
	AdmittedWriteContext func(context.Context) context.Context
}

// AdmitStartup verifies a Claude callback and sends one observation to the
// binding CAS. A staged observation does not yet establish deliverability.
// An unproven caller observes nothing (false, nil); a proven start the writer
// does not commit or stage is ErrLifecycleRefused.
func AdmitStartup(ctx context.Context, payload []byte, capture StartupCapture, observer runtime.Observer, store ports.Store) (bool, error) {
	reportedPID, present := os.LookupEnv("CLAUDE_PID")
	return admitStartup(ctx, payload, capture, observer, store, os.Getpid(), reportedPID, present)
}

func admitStartup(ctx context.Context, payload []byte, capture StartupCapture, observer readinessObserver,
	store ports.Store, hookPID int, reportedPID string, hasReportedPID bool,
) (bool, error) {
	event := decodeStartup(payload)
	const maxObservedAt = 9007199254740991
	if event.session == "" || capture.ObservedAtMs == 0 || capture.ObservedAtMs > maxObservedAt {
		return false, nil
	}
	binding := capture.Binding
	main, err := proveManagedHook(ctx, capture.Identity, binding, capture.Probe, recordedIncarnation(&capture.Owner),
		observer, hookPID, reportedPID, hasReportedPID)
	if err != nil || !main.Valid() {
		return false, err
	}
	if store == nil {
		return false, errors.New("Claude startup requires a binding activity writer")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	observation := ports.LaunchActivityObservation{
		Expected: binding, Owner: capture.Owner,
		Runtime:         core.ProcessIncarnation{PID: uint64(main.PID), StartIdentity: main.Start},
		ProviderSession: event.session, Transition: event.transition,
		InitialIdle: capture.StartupInput && event.idle, ObservedAtMs: capture.ObservedAtMs, Model: event.model,
		ContextTokens: event.contextTokens,
	}
	state := binding.Session
	if capture.AdmittedWriteContext != nil && state.RuntimeState == "running" &&
		state.Runtime != nil && *state.Runtime == observation.Runtime &&
		state.LaunchOwner != nil && *state.LaunchOwner == observation.Owner {
		ctx = capture.AdmittedWriteContext(ctx)
	}
	var recordedOK bool
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		recordedOK, err = tx.Bindings().ObserveLaunchActivity(observation)
		if err != nil || !recordedOK {
			return err
		}
		return tx.Bindings().OweStartText(binding.ID, observation.Runtime)
	})
	if err != nil {
		return false, err
	}
	// Native: a start the launch row does not defer, or that propose or the
	// commit refuses, is Err (the writer recorded any admission refusal).
	if !recordedOK {
		return false, ErrLifecycleRefused
	}
	return true, nil
}
