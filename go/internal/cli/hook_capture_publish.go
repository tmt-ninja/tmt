package cli

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// publishPreparedProviderCapture preserves the prepared event across the
// durable queue and the native missing/incompatible-queue fallback.
func (app application) publishPreparedProviderCapture(ctx context.Context, root home.Root, store ports.CaptureStore, event core.HookCaptureEvent) (bool, error) {
	return app.publishPreparedProviderCaptureWithFailure(ctx, root, store, event, nil)
}

func (app application) publishPreparedProviderCaptureWithFailure(ctx context.Context, root home.Root,
	store ports.CaptureStore, event core.HookCaptureEvent, recordFailure func(core.HookPublication, error),
) (bool, error) {
	commit := store.CommitCapture
	if reader, ok := store.(ports.HookUsageStore); ok && event.FollowUp.Usage &&
		event.Capture != nil && event.Capture.Provider == "agy" && !event.Capture.Interrupted {
		commit = func(ctx context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
			receipt, err := store.CommitCapture(ctx, event)
			if err == nil {
				// Native runs the same best-effort follow-up after a direct
				// capture receipt when the queue is incompatible.
				_ = finishQueuedHookUsage(ctx, root, reader, event, agy.CollectQueuedUsage)
			}
			return receipt, err
		}
	}
	return settlePreparedProviderCapture(ctx, event, func(ctx context.Context, event core.HookCaptureEvent) (core.HookPublication, error) {
		return app.publishHookCapture(ctx, root, event)
	}, commit, recordFailure)
}

func settlePreparedProviderCapture(ctx context.Context, event core.HookCaptureEvent,
	publish func(context.Context, core.HookCaptureEvent) (core.HookPublication, error),
	commit func(context.Context, core.HookCaptureEvent) (core.HookCaptureReceipt, error),
	recordFailure func(core.HookPublication, error),
) (bool, error) {
	if event.Capture != nil && event.Capture.Interrupted && event.Capture.Admitted != core.HookCaptureCommitted {
		return false, nil
	}
	publication, err := publish(ctx, event)
	switch publication.Status {
	case core.HookPublicationQueued:
		return event.Capture != nil && acceptedCaptureOutcome(event.Capture.Admitted), nil
	case core.HookPublicationRecorded:
		if publication.Receipt != nil {
			return acceptedCaptureOutcome(publication.Receipt.Outcome), nil
		}
	case core.HookPublicationUnpublished:
		if errors.Is(err, storage.ErrHookQueueUnavailable) {
			receipt, err := commit(ctx, event)
			if recordFailure != nil && err != nil {
				recordFailure(publication, err)
			}
			return err == nil && acceptedCaptureOutcome(receipt.Outcome), err
		}
		if recordFailure != nil && err != nil {
			recordFailure(publication, err)
		}
	}
	return false, err
}

func acceptedCaptureOutcome(outcome core.HookCaptureOutcome) bool {
	return outcome == core.HookCaptureCommitted || outcome == core.HookCaptureDuplicate
}

func (app application) drainProviderSnapshot(ctx context.Context, root home.Root, store ports.Store) {
	if capture, ok := store.(ports.CaptureStore); ok {
		_ = app.drainHookCapturesBeforeSnapshot(ctx, root, capture)
	}
}
