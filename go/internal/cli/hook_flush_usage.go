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
	if event.FollowUp.Learning != nil {
		if err := finishQueuedHookLearning(ctx, root, reader, event, outcome); err != nil {
			return err
		}
	}
	if collect == nil {
		return nil
	}
	return finishQueuedHookUsage(ctx, root, reader, event, collect)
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
