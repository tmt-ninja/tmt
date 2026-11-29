package cli

import (
	"context"
	"errors"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func hookFollowUpCoordinates(event core.HookCaptureEvent) core.HookCaptureEvent {
	if event.Capture != nil {
		capture := *event.Capture
		capture.Response = nil
		event.Capture = &capture
	}
	event.FollowUp.Transcript = nil
	return event
}

func finishQueuedHookLearning(ctx context.Context, root home.Root, reader ports.HookLearningStore, event core.HookCaptureEvent, outcome core.HookCaptureOutcome) error {
	ctx, cancel := context.WithTimeout(ctx, hookFlusherWait)
	defer cancel()
	event = hookFollowUpCoordinates(event)
	owner, err := reader.ReadHookLearningOwner(ctx, event)
	if err != nil || owner == nil || owner.PID > math.MaxInt32 {
		return err
	}

	// Native session_learning.rs::owner_with uses observe_runtime_process
	// and accepts only a live match for the exact launch incarnation.
	pid := int(owner.PID)
	observer := runtime.Observer{Process: process.Runner{}}
	proof, err := observer.Observe(ctx, pid)
	if err != nil || proof.Match(runtime.Incarnation{PID: pid, Start: owner.StartIdentity}) != runtime.Alive {
		return nil
	}

	var writer *storage.Storage
	if core.ResolveHookLearningUpdate(*event.FollowUp.Learning, outcome).Kind == core.HookLearningFail {
		// Native diagnostics use open_hook_once for a terminal failure.
		writer, err = storage.OpenExistingCapture(ctx, root, 0)
	} else {
		writer, err = openExistingHookStore(ctx, root)
	}
	if err != nil || writer == nil {
		return err
	}
	_, commitErr := writer.CommitHookLearning(ctx, event, *owner)
	return errors.Join(commitErr, writer.Close())
}
