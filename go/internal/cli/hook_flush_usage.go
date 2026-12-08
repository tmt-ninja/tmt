package cli

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type queuedUsageCollector func(context.Context, home.Root, core.RuntimeUsageTarget, *string, uint64) (*core.RuntimeUsageObservation, error)

func hookUsageCollector(driver core.DriverName) queuedUsageCollector {
	switch driver {
	case core.DriverClaude:
		return claude.CollectQueuedUsage
	case core.DriverCodex:
		return codex.CollectQueuedUsage
	case "pi":
		return pi.CollectQueuedUsage
	case "agy":
		return agy.CollectQueuedUsage
	default:
		return nil
	}
}

func finishQueuedHookFollowUp(ctx context.Context, root home.Root, reader *storage.Storage, event core.HookCaptureEvent, outcome core.HookCaptureOutcome) error {
	ctx, cancel := context.WithTimeout(ctx, hookFlusherWait)
	defer cancel()

	var collect queuedUsageCollector
	if capture := event.Capture; event.FollowUp.Usage && capture != nil && !capture.Interrupted {
		collect = hookUsageCollector(core.DriverName(capture.Provider))
		if collect == nil {
			return errHookFlushUsage
		}
	}
	// Native flush_capture_follow_up treats each supported follow-up as
	// best effort after capture commit. The queue may acknowledge that
	// retained capture even if one of its supported observations fails.
	if event.FollowUp.Learning != nil {
		_ = finishQueuedHookLearning(ctx, root, reader, event, outcome)
	}
	if collect != nil {
		_ = finishQueuedHookUsage(ctx, root, reader, event, collect)
	}
	return nil
}

// finishDirectHookUsage runs the usage follow-up after a direct capture of
// an unavailable queue, as native does after its direct capture
// (provider_hook_command.rs:619-623). It is best effort: the capture and its
// receipt are already committed.
func (app application) finishDirectHookUsage(ctx context.Context, root home.Root, event core.HookCaptureEvent) {
	capture := event.Capture
	if !event.FollowUp.Usage || capture == nil || capture.Interrupted {
		return
	}
	collect := hookUsageCollector(core.DriverName(capture.Provider))
	if collect == nil {
		return
	}
	reader, err := openExistingHookStore(ctx, root)
	if err != nil || reader == nil {
		return
	}
	defer reader.Close()
	_ = finishQueuedHookUsage(ctx, root, reader, event, collect)
}

func finishQueuedHookUsage(ctx context.Context, root home.Root, reader ports.HookUsageStore, event core.HookCaptureEvent, collect queuedUsageCollector) error {
	expected, err := reader.ReadHookUsageTarget(ctx, hookFollowUpCoordinates(event))
	if err != nil || expected == nil {
		return err
	}
	// The Stop path crosses only this provider boundary; SQLite receives the
	// consented observation and any relative source locator.
	sample, err := collect(ctx, root, expected.Usage, event.FollowUp.Transcript, hookNowMs())
	if err != nil || (sample == nil && expected.WakeEndedAtMs == nil) {
		return err
	}
	writer, err := openExistingHookStore(ctx, root)
	if err != nil || writer == nil {
		return err
	}
	_, commitErr := writer.CommitHookUsage(ctx, *expected, sample)
	return errors.Join(commitErr, writer.Close())
}

// directUsageOnlyStore is the receipt-free seam of a usage-only Stop whose
// queue is definitely unavailable (ports.HookUsageStore).
type directUsageOnlyStore interface {
	ReadDirectUsageOnlyHookTarget(context.Context, core.HookCaptureEvent) (*core.RuntimeUsageTarget, error)
	CommitDirectUsageOnlyHookSample(context.Context, core.HookCaptureEvent, core.RuntimeUsageObservation) (bool, error)
}

// finishDirectUsageOnlyHook is native's usage follow-up of a Stop with no
// activity on an unavailable queue (provider_hook_command.rs :586-592,
// :619-623, :648-683): no capture and no receipt; the current target is
// read for the event's coordinates, sampled, and committed against the
// same coordinates. Best effort, as every usage follow-up.
func finishDirectUsageOnlyHook(ctx context.Context, root home.Root, store directUsageOnlyStore, event core.HookCaptureEvent,
	collect queuedUsageCollector,
) {
	if !event.FollowUp.Usage || event.Capture == nil || event.Capture.Interrupted {
		return
	}
	coordinates := hookFollowUpCoordinates(event)
	target, err := store.ReadDirectUsageOnlyHookTarget(ctx, coordinates)
	if err != nil || target == nil {
		return
	}
	sample, err := collect(ctx, root, *target, event.FollowUp.Transcript, hookNowMs())
	if err != nil || sample == nil {
		return
	}
	_, _ = store.CommitDirectUsageOnlyHookSample(ctx, coordinates, *sample)
}

// directUsageOnlyHook opens the store for finishDirectUsageOnlyHook. Only a
// definitely unavailable queue leads here; an uncertain append never does.
func directUsageOnlyHook(ctx context.Context, root home.Root, event core.HookCaptureEvent) {
	if event.Capture == nil {
		return
	}
	collect := hookUsageCollector(core.DriverName(event.Capture.Provider))
	if collect == nil {
		return
	}
	store, err := openExistingHookStore(ctx, root)
	if err != nil || store == nil {
		return
	}
	defer store.Close()
	finishDirectUsageOnlyHook(ctx, root, store, event, collect)
}
