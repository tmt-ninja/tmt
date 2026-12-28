package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func scheduleReplyNoticeBatch(ctx context.Context, root home.Root, batches ports.ReplyNoticeBatchStore, batch core.ReplyNoticeBatch) error {
	start := func(batch core.ReplyNoticeBatch) error {
		if !batch.Pending {
			return nil
		}
		if batch.Worker != nil {
			gone, err := noticeProcessGone(ctx, *batch.Worker)
			if err != nil || !gone {
				return err
			}
		}
		logID := talkUUID()
		log, err := replyNoticeWorkerLog(logID)
		if err != nil {
			return err
		}
		return startNoticeWorker(ctx, root, log, "__reply-notice-worker", string(batch.ID), logID)
	}
	if err := start(batch); err != nil {
		return err
	}
	pending, err := batches.PendingReplyNoticeBatches(ctx, batch.BindingID)
	if err != nil {
		return err
	}
	for _, other := range pending {
		if other.ID != batch.ID {
			if err := start(other); err != nil {
				return err
			}
		}
	}
	return nil
}

func (app application) runNoticeWorker(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	// The command that started this worker may have stopped reading.
	process.SurviveClosedOutput()
	starting := boundNoticeStart(stdout, func() {
		_ = warn(stderr, flavor.Binary+": notice worker did not start in time; inspect the retained request.")
		os.Exit(1)
	})
	return app.runNoticeWorkerWith(ctx, root, inv, starting, stderr, process.EnterDetachedSession, discardNoticeLog)
}

// noticeStart is the worker's stdout. Its only write is the acknowledgment,
// which ends the start limit.
type noticeStart struct {
	io.Writer
	limit *time.Timer
}

func boundNoticeStart(stdout io.Writer, expired func()) noticeStart {
	return noticeStart{stdout, time.AfterFunc(noticeWorkerStartLimit, expired)}
}

func (s noticeStart) Write(p []byte) (int, error) {
	s.limit.Stop()
	return s.Writer.Write(p)
}

func (app application) runNoticeWorkerWith(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer,
	enter func() error, discard func(home.Root, string, *os.File) error,
) int {
	id := inv.operands[0]
	batch := inv.path[0] == "__reply-notice-worker"
	var path string
	var err error
	if batch {
		if !core.ValidUUID(id) {
			err = errors.New("Invalid reply notice batch ID")
		} else {
			path, err = replyNoticeWorkerLog(inv.operands[1])
		}
	} else {
		path, err = requestObserverLog(core.RequestID(id))
	}
	if err == nil {
		err = func() (result error) {
			if err := enter(); err != nil {
				return err
			}
			// Native reply_notice_command.rs:128–139 writes the header
			// even if the subsequent storage open fails.
			if batch {
				if _, err := fmt.Fprintf(stderr, "reply_worker_pid=%d\nreply_batch_id=%s\n", os.Getpid(), id); err != nil {
					return err
				}
			}
			store, err := storage.Open(ctx, root)
			if err != nil {
				return err
			}
			defer func() { result = errors.Join(result, store.Close()) }()
			app.store = store
			app.requests = storage.NewRequestService(store, wallClock{})
			if batch {
				return app.runReplyNoticeBatch(ctx, root, core.ReplyNoticeBatchID(id), stdout, stderr)
			}
			return app.runRequestObserver(ctx, root, core.RequestID(id), stdout, stderr)
		}()
	}
	if err != nil {
		if batch {
			_ = warn(stderr, fmt.Sprintf("Reply notice worker unavailable: %v; results remain retrievable.", err))
		} else {
			_ = warn(stderr, flavor.Binary+": request timeout observer unavailable; inspect the retained request.")
		}
		return 1
	}
	if err := discard(root, path, os.Stderr); err != nil {
		if batch {
			file, _ := stderr.(*os.File)
			_ = clistyle.WriteError(stderr, clistyle.DiagnosticTerminal(file, nil), "Could not write CLI output: "+err.Error(), "")
			return 1
		}
		_ = warn(stderr, flavor.Binary+": could not remove the observer log: "+err.Error())
	}
	return 0
}

func (app application) runRequestObserver(ctx context.Context, root home.Root, id core.RequestID, stdout, stderr io.Writer) error {
	notices := app.requests.(ports.RequestNoticeService)
	record, err := notices.ReadNotification(ctx, id)
	if err != nil {
		return err
	}
	if record == nil {
		return errors.New("Missing request observer policy")
	}
	deadline := noticeDeadline(record.Policy.DeadlineMs, record.Policy.TimeoutMs)
	if _, err := fmt.Fprintf(stderr, "observer_pid=%d\n", os.Getpid()); err != nil {
		return err
	}
	acknowledgeNoticeWorker(stdout)
	for ctx.Err() == nil {
		current, err := notices.ReadNotification(ctx, id)
		if err != nil || current == nil {
			return err
		}
		response, err := app.requests.Result(ctx, id)
		if err != nil || response.Status != core.ResponseUnavailable {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			hint, err := notices.ClaimTimeoutHint(ctx, id)
			if err != nil {
				return err
			}
			app.notifyClaimedHint(ctx, root, hint, stderr)
			return nil
		}
		waitForTalkTimer(ctx, min(250*time.Millisecond, remaining))
	}
	return ctx.Err()
}

// acknowledgeNoticeWorker tells the starting command, if it still reads, that
// the worker is ready. The work does not depend on it.
func acknowledgeNoticeWorker(stdout io.Writer) {
	_, _ = stdout.Write([]byte{noticeWorkerReady})
}

func noticeDeadline(dueMs, maxMs uint64) time.Time {
	now := time.Now()
	wall := uint64(now.UnixMilli())
	remaining := min(dueMs-min(dueMs, wall), maxMs)
	return now.Add(time.Duration(remaining) * time.Millisecond)
}

func (app application) runReplyNoticeBatch(ctx context.Context, root home.Root, id core.ReplyNoticeBatchID, stdout, stderr io.Writer) error {
	batches := app.requests.(ports.ReplyNoticeBatchStore)
	batch, err := batches.ReadReplyNoticeBatch(ctx, id)
	if err != nil {
		return err
	}
	if batch == nil || !batch.Pending {
		acknowledgeNoticeWorker(stdout)
		return nil
	}
	owner := ownNoticeProcess(ctx)
	if owner == nil {
		return errors.New("could not prove reply worker incarnation")
	}
	if batch.Worker != nil {
		gone, err := noticeProcessGone(ctx, *batch.Worker)
		if err != nil {
			return err
		}
		if !gone {
			acknowledgeNoticeWorker(stdout)
			return nil
		}
	}
	claimed, err := batches.ClaimReplyNoticeWorker(ctx, *batch, *owner)
	if err != nil {
		return err
	}
	acknowledgeNoticeWorker(stdout)
	if !claimed {
		return nil
	}
	return app.awaitReplyNoticeBatch(ctx, root, batches, *batch, *owner)
}

func (app application) awaitReplyNoticeBatch(ctx context.Context, root home.Root, batches ports.ReplyNoticeBatchStore,
	batch core.ReplyNoticeBatch, worker core.ProcessIncarnation,
) error {
	const maxTypingWaitMs = 30000
	window := noticeDeadline(batch.DueMs, batch.WindowMs)
	quietLimit := noticeDeadline(batch.DueMs+maxTypingWaitMs, batch.WindowMs+maxTypingWaitMs)
	transportLimit := quietLimit.Add(8500 * time.Millisecond)
	for ctx.Err() == nil {
		if remaining := time.Until(window); remaining > 0 {
			waitForTalkTimer(ctx, remaining)
			continue
		}
		if time.Now().Before(quietLimit) && batch.QuietMs != 0 {
			elapsed, err := app.replyBatchInputActivity(ctx, root, batch)
			if err != nil {
				return err
			}
			if elapsed != nil && *elapsed < batch.QuietMs {
				waitForTalkTimer(ctx, min(250*time.Millisecond, time.Until(quietLimit)))
				continue
			}
		}
		claim, err := batches.ClaimReplyNoticeSend(ctx, batch.ID, worker)
		if err != nil {
			return err
		}
		switch claim.Kind {
		case core.ReplyNoticeLost:
			return nil
		case core.ReplyNoticeReady:
			return app.flushReplyNoticeBatch(ctx, root, batches, batch, worker, claim.Frames)
		case core.ReplyNoticeWaiting:
			if claim.Blocking == nil || claim.Blocking.Worker == nil {
				return errors.New("active reply batch has no worker")
			}
			gone, err := noticeProcessGone(ctx, *claim.Blocking.Worker)
			if err != nil {
				return err
			}
			if gone {
				if _, err := batches.ReleaseReplyNoticeSend(ctx, *claim.Blocking); err != nil {
					return err
				}
				continue
			}
		default:
			return errors.New("invalid reply batch claim")
		}
		remaining := time.Until(transportLimit)
		if remaining <= 0 {
			return errors.New("reply sender is still busy; untouched notices remain queued")
		}
		waitForTalkTimer(ctx, min(250*time.Millisecond, remaining))
	}
	return ctx.Err()
}

func (app application) replyBatchInputActivity(ctx context.Context, root home.Root, batch core.ReplyNoticeBatch) (*uint64, error) {
	target, err := app.noticeTarget(ctx, batch.OriginatorID, batch.BindingID)
	if err != nil || target.Binding == nil {
		return nil, err
	}
	if target.Binding.Server.Host == "pty" {
		state, err := pty.ReadTerminalState(ctx, root, target.Identity, *target.Binding)
		if err != nil {
			if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
				return nil, err
			}
			return nil, nil
		}
		return state.KeyIdleMs, nil
	}
	client, err := app.tmux()
	if err != nil {
		return nil, err
	}
	return client.ReplyNoticeInputActivity(ctx, target.Identity, *target.Binding)
}

func (app application) flushReplyNoticeBatch(ctx context.Context, root home.Root, batches ports.ReplyNoticeBatchStore,
	batch core.ReplyNoticeBatch, worker core.ProcessIncarnation, frames []core.ReplyNoticeFrame,
) error {
	if len(frames) == 0 {
		return batches.FinishReplyNoticeBatch(ctx, batch.ID, worker)
	}
	target, err := app.noticeTarget(ctx, batch.OriginatorID, batch.BindingID)
	if err != nil {
		return err
	}
	notices := app.requests.(ports.RequestNoticeService)
	text := make([]output.ReplyNotice, 0, len(frames))
	for _, frame := range frames {
		text = append(text, app.noticeText(ctx, notices, frame.RequestID, nil, true))
	}
	fallback := func(messages []output.ReplyNotice, unsupported core.RequestID) error {
		if unsupported == "" {
			held, err := app.holdAndWake(ctx, root, target, func() (bool, error) { return batches.HoldReplyNoticeBatch(ctx, batch.ID, worker) })
			if held {
				return errors.Join(batches.FinishReplyNoticeBatch(ctx, batch.ID, worker), err)
			}
			if err != nil {
				return err
			}
		}
		admission, err := batches.AdmitReplyNoticeFallback(ctx, batch.ID, worker)
		if err != nil {
			return err
		}
		if admission != core.ReplyNoticeAdmitted {
			if unsupported != "" {
				if err := batches.SettleReplyNoticeFrame(ctx, batch.ID, worker, unsupported, core.WakeUnavailable); err != nil {
					return err
				}
			}
			return batches.FinishReplyNoticeBatch(ctx, batch.ID, worker)
		}
		state := core.WakeUnavailable
		if target.Binding != nil {
			state = app.pasteBatchNotice(ctx, root, target, replyNoticeBatchText(messages))
		}
		return batches.SettleReplyNoticeBatch(ctx, batch.ID, worker, state)
	}
	if target.Binding == nil || !app.noticeChannelOrUnknown(ctx, root, target) {
		return fallback(text, "")
	}
	for index, frame := range frames {
		admission, err := batches.AdmitReplyNoticeFrame(ctx, batch.ID, worker, frame.RequestID)
		if err != nil {
			return err
		}
		if admission == core.ReplyNoticeHeld {
			continue
		}
		if admission != core.ReplyNoticeAdmitted {
			break
		}
		outcome := app.sendRegisteredNotice(ctx, root, target, text[index].Channel())
		if outcome == channel.SendUnsupported && index == 0 {
			return fallback(text, frame.RequestID)
		}
		if err := batches.SettleReplyNoticeFrame(ctx, batch.ID, worker, frame.RequestID, channelNoticeState(outcome)); err != nil {
			return err
		}
		if outcome != channel.SendQueued && outcome != channel.SendUnacknowledged && outcome != channel.SendQuestion {
			break
		}
	}
	return batches.FinishReplyNoticeBatch(ctx, batch.ID, worker)
}
