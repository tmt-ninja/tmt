package cli

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// publishPreparedProviderCapture preserves the prepared event across the
// durable queue and the native missing/incompatible-queue fallback.
func (app application) publishPreparedProviderCapture(ctx context.Context, root home.Root, store ports.CaptureStore, event core.HookCaptureEvent) (bool, error) {
	return app.publishPreparedProviderCaptureWithFailure(ctx, root, store, event, nil, nil)
}

type directCaptureOpener func(context.Context) (ports.CaptureStore, func() error, error)

func (app application) publishPreparedProviderCaptureWithFailure(ctx context.Context, root home.Root,
	store ports.CaptureStore, event core.HookCaptureEvent, openDirect directCaptureOpener,
	recordFailure func(core.HookPublication, error),
) (bool, error) {
	// Native follows a direct capture with the same follow-up the queue's
	// flusher runs, for every provider (provider_hook_command.rs:619-623,
	// flush_capture_follow_up :648-725).
	var followUp func(context.Context, core.HookCaptureEvent)
	if reader, ok := store.(ports.HookUsageStore); ok && event.FollowUp.Usage &&
		event.Capture != nil && !event.Capture.Interrupted {
		if collect := hookUsageCollector(core.DriverName(event.Capture.Provider)); collect != nil {
			followUp = func(ctx context.Context, event core.HookCaptureEvent) {
				_ = finishQueuedHookUsage(ctx, root, reader, event, collect)
			}
		}
	}
	return settlePreparedProviderCapture(ctx, event, func(ctx context.Context, event core.HookCaptureEvent) (core.HookPublication, error) {
		return app.publishHookCapture(ctx, root, event)
	}, func(ctx context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
		return commitDirectProviderCapture(ctx, event, store, openDirect, followUp)
	}, recordFailure)
}

func commitDirectProviderCapture(ctx context.Context, event core.HookCaptureEvent, store ports.CaptureStore,
	openDirect directCaptureOpener, followUp func(context.Context, core.HookCaptureEvent),
) (core.HookCaptureReceipt, error) {
	var closeWriter func() error
	if openDirect != nil {
		writer, closeDirect, err := openDirect(ctx)
		if err != nil {
			return core.HookCaptureReceipt{}, err
		}
		if writer == nil {
			return core.HookCaptureReceipt{}, errors.New("direct capture writer unavailable")
		}
		store, closeWriter = writer, closeDirect
	}
	receipt, err := store.CommitCapture(ctx, event)
	if closeWriter != nil {
		closeErr := closeWriter()
		if err == nil {
			err = closeErr
		}
	}
	if err == nil && followUp != nil {
		followUp(ctx, event)
	}
	return receipt, err
}

func settlePreparedProviderCapture(ctx context.Context, event core.HookCaptureEvent,
	publish func(context.Context, core.HookCaptureEvent) (core.HookPublication, error),
	commit func(context.Context, core.HookCaptureEvent) (core.HookCaptureReceipt, error),
	recordFailure func(core.HookPublication, error),
) (bool, error) {
	if event.Capture != nil && event.Capture.Interrupted && event.Capture.Admitted != core.HookCaptureCommitted {
		probeDiag("capture.settle.interrupt.dropped", "admitted", event.Capture.Admitted)
		return false, nil
	}
	publication, err := publish(ctx, event)
	probeDiag("capture.settle.published", "status", publication.Status, "err", err)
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
