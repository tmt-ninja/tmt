package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const hookFlusherWait = 30 * time.Second

var errHookFlushUsage = errors.New("unsupported_usage")

func (app application) runHookFlush(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	if len(inv.operands) != 1 || !validHookFlushLogID(inv.operands[0]) {
		fmt.Fprintln(stderr, "Invalid hook flusher log id")
		return 1
	}
	if process.EnterDetachedSession() != nil {
		return 1
	}
	if _, err := fmt.Fprintf(stderr, "flusher_pid=%d\n", os.Getpid()); err != nil {
		return 1
	}
	// Match native hook_flush_command.rs: readiness is independent of SQLite.
	if err := acknowledgeNoticeWorker(stdout); err != nil {
		return 1
	}
	err := runHookFlushDatabase(ctx, root)
	if err != nil {
		stage := "storage"
		if errors.Is(err, errHookFlushUsage) {
			stage = errHookFlushUsage.Error()
		}
		fmt.Fprintf(stderr, "hook_flush=failed stage=%s\n", stage)
		return 1
	}
	if file, ok := stderr.(*os.File); ok {
		_ = discardNoticeLog(root, hookFlushLog(inv.operands[0]), file)
	}
	return 0
}

func validHookFlushLogID(id string) bool {
	return core.ValidUUID(strings.ToLower(id))
}

func hookFlushLog(id string) string { return "hook-flush-" + id + ".log" }

func runHookFlushDatabase(ctx context.Context, root home.Root) (err error) {
	queue, err := storage.OpenHookQueue(ctx, root, hookFlusherWait)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, queue.Close()) }()
	claim, acquired, err := queue.TryClaim(ctx)
	if err != nil || !acquired {
		return err
	}
	defer func() { err = errors.Join(err, claim.Close()) }()
	store, err := storage.OpenHookFlusher(ctx, root)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	return flushClaimedHookQueue(ctx, queue, claim, store, func(ctx context.Context, event core.HookCaptureEvent, receipt core.HookCaptureReceipt) error {
		return finishQueuedHookLearning(ctx, root, store, event, receipt.Outcome)
	})
}

func flushClaimedHookQueue(ctx context.Context, queue ports.HookQueue, claim ports.HookQueueClaim, store ports.CaptureStore,
	followUp func(context.Context, core.HookCaptureEvent, core.HookCaptureReceipt) error,
) error {
	for {
		entry, err := queue.Next(ctx)
		if err != nil {
			return err
		}
		if entry == nil {
			empty, err := queue.FinishIfEmpty(ctx, claim)
			if err != nil || empty {
				return err
			}
			continue // A producer published before the empty handoff.
		}
		event := entry.Event
		receipt, err := store.CommitCapture(ctx, event)
		if err != nil {
			return err
		}
		// Leave the row available to native until all of its follow-up
		// can be performed. Queued usage adapters are tracked in GO1-43.
		if event.FollowUp.Usage {
			return errHookFlushUsage
		}
		if event.FollowUp.Learning != nil {
			if err := followUp(ctx, event, receipt); err != nil {
				return err
			}
		}
		if err := queue.Acknowledge(ctx, event.ID); err != nil {
			return err
		}
	}
}
