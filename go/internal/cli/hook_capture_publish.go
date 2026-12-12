package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type agyFinalAnchor struct {
	step   uint64
	workMs int64
}

// agyFinalID stamps a fresh random v4 ID, or decodes it when anchor is nil.
// The frozen reader denies unknown JSON members. Keep its UUID wire shape
// and 66 random bits (one hex digit and the 62 bits below the RFC variant).
func agyFinalID(id core.HookEventID, anchor *agyFinalAnchor) (core.HookEventID, *agyFinalAnchor) {
	const tag = "a67901"
	s := string(id)
	if !core.ValidUUID(s) || !strings.ContainsRune("89ab", rune(s[19])) {
		return id, nil
	}
	if anchor == nil {
		if !strings.HasPrefix(s, tag) || s[14] != '8' {
			return id, nil
		}
		step, err := strconv.ParseUint(s[6:8]+s[9:12], 16, 20)
		work, workErr := strconv.ParseInt(s[15:18], 16, 64)
		if err != nil || workErr != nil {
			return id, nil
		}
		anchor = &agyFinalAnchor{step, work}
	} else if s[14] != '4' {
		return id, nil
	}
	if anchor.step > 999999 || anchor.workMs <= hookCommitReserve.Milliseconds() || anchor.workMs > (hookBudget-hookParentReserve).Milliseconds() {
		return id, nil
	}
	return core.HookEventID(fmt.Sprintf("%s%02x-%03x%c-8%03x%s", tag, anchor.step>>12, anchor.step&0xfff, s[12], anchor.workMs, s[18:])), anchor
}

func canAwaitAgyFinal(event core.HookCaptureEvent) bool {
	c := event.Capture
	return event.FollowUp.Usage && c != nil && c.Provider == string(core.DriverAgy) &&
		c.Response == nil && !c.Interrupted && c.Batch != nil && !c.Provisional && c.Admitted == core.HookCaptureCommitted
}

// readPendingAgyFinal runs before opening a writer. The original hook work
// deadline already excludes the parent reserve. A shorter drain must leave
// the event uncommitted for the flusher rather than spend the commit reserve.
func readPendingAgyFinal(ctx context.Context, root home.Root, event core.HookCaptureEvent) (core.HookCaptureEvent, error) {
	if !canAwaitAgyFinal(event) {
		return event, nil
	}
	_, anchor := agyFinalID(event.ID, nil)
	if anchor == nil {
		return event, nil
	}
	workDeadline := time.UnixMilli(int64(event.Capture.NowMs) + anchor.workMs)
	if time.Until(workDeadline) > hookBudget-hookParentReserve {
		return event, errHookCapturesRemain
	}
	cutoff := workDeadline.Add(-hookCommitReserve)
	if deadline, ok := ctx.Deadline(); ok {
		if deadline.Before(workDeadline) || time.Until(deadline) <= hookCommitReserve {
			return event, errHookCapturesRemain
		}
	}
	// Leave the last drain window for one scoped tail read. A worker picking
	// up an older event reads immediately with that same bounded allowance.
	readAt := cutoff.Add(-hookDrainReserve)
	if delay := time.Until(readAt); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return event, ctx.Err()
		case <-timer.C:
		}
	}
	// A detached flusher can resume an expired hook. A live callback must
	// still leave its full commit reserve, even if scheduling was delayed.
	readUntil := time.Now().Add(hookDrainReserve)
	if deadline, ok := ctx.Deadline(); ok && deadline.Add(-hookCommitReserve).Before(readUntil) {
		readUntil = deadline.Add(-hookCommitReserve)
	}
	if !time.Now().Before(readUntil) {
		return event, errHookCapturesRemain
	}
	read, cancel := context.WithDeadline(ctx, readUntil)
	defer cancel()
	current, err := storage.CurrentAgyFinal(read, root, event.Capture)
	if err != nil || !current {
		return event, err
	}
	capture := *event.Capture
	result, err := agy.ReadStopTranscript(read, root, agy.StopCapture{Session: capture.Session, Transcript: event.FollowUp.Transcript}, &anchor.step)
	if err != nil {
		return event, err
	}
	if read.Err() != nil {
		return event, errHookCapturesRemain
	}
	if result.InputStep == nil {
		// A rotated or unreadable tail cannot prove an empty turn.
		capture.Admitted = core.HookCaptureNotApplicable
	} else {
		capture.Response = result.Final
	}
	event.Capture = &capture
	return event, nil
}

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
		resolved, err := readPendingAgyFinal(ctx, root, event)
		if err != nil {
			return core.HookCaptureReceipt{}, err
		}
		return commitDirectProviderCapture(ctx, resolved, store, openDirect, followUp)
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
