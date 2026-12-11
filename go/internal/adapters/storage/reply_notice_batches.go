package storage

import (
	"context"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.ReplyNoticeBatchStore = (*RequestService)(nil)

const (
	replyNoticeMaxFrames   = 128
	replyNoticeMaxPending  = 4
	replyNoticeMaxText     = 1024
	replyNoticeMaxWindowMs = 60_000
	replyNoticeMaxQuietMs  = 30_000
)

const replyNoticeBatchColumns = `id,originator_id,binding_id,due_ms,window_ms,quiet_ms,worker_pid,worker_start,sending,
	EXISTS(SELECT 1 FROM reply_notices n WHERE n.batch_id=reply_notice_batches.id AND n.attempted=0)`

func scanReplyNoticeBatch(row scanner) (core.ReplyNoticeBatch, error) {
	var batch core.ReplyNoticeBatch
	var pid *uint64
	var start *string
	if err := row.Scan(&batch.ID, &batch.OriginatorID, &batch.BindingID, &batch.DueMs, &batch.WindowMs,
		&batch.QuietMs, &pid, &start, &batch.Sending, &batch.Pending); err != nil {
		return batch, err
	}
	var err error
	batch.Worker, err = readIncarnation(pid, start)
	return batch, err
}

func readReplyNoticeBatch(r records, where string, args ...any) (*core.ReplyNoticeBatch, error) {
	batch, err := scanReplyNoticeBatch(r.one("SELECT "+replyNoticeBatchColumns+" FROM reply_notice_batches WHERE "+where, args...))
	return optional(&batch, err)
}

func exactReplyNoticeBatch(r records, id core.ReplyNoticeBatchID) (*core.ReplyNoticeBatch, error) {
	return readReplyNoticeBatch(r, "id=?", id)
}

func (s *RequestService) ReadReplyNoticeBatch(ctx context.Context, id core.ReplyNoticeBatchID) (*core.ReplyNoticeBatch, error) {
	var batch *core.ReplyNoticeBatch
	err := s.store.transact(ctx, true, func(r records) error {
		var err error
		batch, err = exactReplyNoticeBatch(r, id)
		return err
	})
	return batch, err
}

func (s *RequestService) PendingReplyNoticeBatches(ctx context.Context, binding core.BindingID) ([]core.ReplyNoticeBatch, error) {
	var batches []core.ReplyNoticeBatch
	err := s.store.transact(ctx, true, func(r records) error {
		var err error
		batches, err = scanRows(r, "SELECT "+replyNoticeBatchColumns+` FROM reply_notice_batches WHERE binding_id=?
			AND EXISTS(SELECT 1 FROM reply_notices n WHERE n.batch_id=reply_notice_batches.id AND n.attempted=0)
			ORDER BY due_ms LIMIT ?`, scanReplyNoticeBatch, binding, replyNoticeMaxPending)
		return err
	})
	return batches, err
}

func (s *RequestService) QueueReplyNotice(ctx context.Context, in core.ReplyNoticeQueue) (core.ReplyNoticeBatch, error) {
	if in.Hint.Kind != core.HintReply || in.BindingID == "" || len(in.Text) > replyNoticeMaxText ||
		!utf8.ValidString(in.Text) || in.WindowMs > replyNoticeMaxWindowMs || in.QuietMs > replyNoticeMaxQuietMs {
		return core.ReplyNoticeBatch{}, requestState()
	}
	var batch *core.ReplyNoticeBatch
	err := s.transact(ctx, false, func(r records, now uint64) error {
		attempt, err := matchingClaimedHint(r, in.Hint)
		if err != nil {
			return err
		}
		if attempt == nil {
			return requestState()
		}
		batch, err = readReplyNoticeBatch(r, "id=(SELECT batch_id FROM reply_notices WHERE request_id=?)", in.Hint.RequestID)
		if err != nil || batch != nil {
			return err
		}
		batch, err = enqueueReplyNoticeFrame(r, in, now)
		return err
	})
	if err != nil {
		return core.ReplyNoticeBatch{}, err
	}
	return *batch, nil
}

func enqueueReplyNoticeFrame(r records, in core.ReplyNoticeQueue, now uint64) (*core.ReplyNoticeBatch, error) {
	var batch *core.ReplyNoticeBatch
	if in.WindowMs != 0 {
		var err error
		batch, err = readReplyNoticeBatch(r, `binding_id=? AND originator_id=? AND sending=0 AND window_ms>0
			AND (SELECT COUNT(*) FROM reply_notices n WHERE n.batch_id=reply_notice_batches.id) < ?
			ORDER BY due_ms LIMIT 1`, in.BindingID, in.Hint.OriginatorID, replyNoticeMaxFrames)
		if err != nil {
			return nil, err
		}
	}
	if batch == nil {
		due, ok := core.CheckedDeadline(now, in.WindowMs)
		if !ok {
			return nil, core.ErrAttemptDeadline
		}
		id, err := newStorageUUID()
		if err != nil {
			return nil, err
		}
		batch = &core.ReplyNoticeBatch{
			ID: core.ReplyNoticeBatchID(id), OriginatorID: in.Hint.OriginatorID, BindingID: in.BindingID,
			DueMs: due, WindowMs: in.WindowMs, QuietMs: in.QuietMs,
		}
		if _, err := r.exec(`INSERT INTO reply_notice_batches(id,originator_id,binding_id,due_ms,window_ms,quiet_ms)
			VALUES(?,?,?,?,?,?)`, batch.ID, batch.OriginatorID, batch.BindingID, due, in.WindowMs, in.QuietMs); err != nil {
			return nil, err
		}
	}
	if _, err := r.exec("INSERT INTO reply_notices(request_id,batch_id,text) VALUES(?,?,?)", in.Hint.RequestID, batch.ID, in.Text); err != nil {
		return nil, err
	}
	batch.Pending = true
	return batch, nil
}

func matchingClaimedHint(r records, hint core.OriginatorHint) (*core.RequestAttempt, error) {
	attempt, err := r.Requests().FindByID(hint.RequestID)
	if err != nil || attempt == nil {
		return nil, err
	}
	if !matchesIdentity(attempt.Originator.IdentityID, hint.OriginatorID) || !sameOptionalIdentity(attempt.Recipient, hint.RecipientID) {
		return nil, nil
	}
	notice, err := readNotification(r, hint.RequestID)
	if err != nil || notice == nil || notice.Policy.TimeoutMs != hint.TimeoutMs {
		return nil, err
	}
	state := notice.Reply
	if hint.Kind == core.HintTimeout {
		state = notice.Timeout
	}
	if state != core.WakeClaimed {
		return nil, nil
	}
	return attempt, nil
}

func replyNoticeWorkerMatches(batch *core.ReplyNoticeBatch, worker core.ProcessIncarnation) bool {
	return batch != nil && batch.Worker != nil && *batch.Worker == worker
}

func sameReplyNoticeWorker(current *core.ReplyNoticeBatch, expected core.ReplyNoticeBatch) bool {
	return current != nil && current.BindingID == expected.BindingID && current.OriginatorID == expected.OriginatorID &&
		(current.Worker == nil && expected.Worker == nil || expected.Worker != nil && replyNoticeWorkerMatches(current, *expected.Worker))
}

func (s *RequestService) ClaimReplyNoticeWorker(ctx context.Context, expected core.ReplyNoticeBatch, worker core.ProcessIncarnation) (bool, error) {
	if !safeTime(worker.PID) || !validStart(worker.StartIdentity) || expected.Worker != nil && *expected.Worker == worker {
		return false, requestState()
	}
	var changed bool
	err := s.store.transact(ctx, false, func(r records) error {
		batch, err := exactReplyNoticeBatch(r, expected.ID)
		if err != nil || !sameReplyNoticeWorker(batch, expected) || !batch.Pending {
			return err
		}
		if _, err := r.exec("UPDATE reply_notice_batches SET worker_pid=?,worker_start=?,sending=0 WHERE id=?",
			worker.PID, worker.StartIdentity, batch.ID); err != nil {
			return err
		}
		changed = true
		return retireAttemptedReplyFrames(r, batch.ID)
	})
	return changed && err == nil, err
}

func (s *RequestService) ReleaseReplyNoticeSend(ctx context.Context, expected core.ReplyNoticeBatch) (bool, error) {
	if expected.Worker == nil || !expected.Sending {
		return false, nil
	}
	var changed bool
	err := s.store.transact(ctx, false, func(r records) error {
		batch, err := exactReplyNoticeBatch(r, expected.ID)
		if err != nil || !sameReplyNoticeWorker(batch, expected) || !batch.Sending {
			return err
		}
		if _, err := r.exec("UPDATE reply_notice_batches SET sending=0 WHERE id=?", batch.ID); err != nil {
			return err
		}
		if err := retireAttemptedReplyFrames(r, batch.ID); err != nil {
			return err
		}
		changed = true
		return finishReplyNoticeBatch(r, batch.ID)
	})
	return changed && err == nil, err
}

func retireAttemptedReplyFrames(r records, id core.ReplyNoticeBatchID) error {
	if _, err := r.exec(`UPDATE request_notifications SET reply_state='uncertain' WHERE reply_state='claimed'
		AND request_id IN (SELECT request_id FROM reply_notices WHERE batch_id=? AND attempted=1)`, id); err != nil {
		return err
	}
	_, err := r.exec("DELETE FROM reply_notices WHERE batch_id=? AND attempted=1", id)
	return err
}

func finishReplyNoticeBatch(r records, id core.ReplyNoticeBatchID) error {
	_, err := r.exec(`DELETE FROM reply_notice_batches WHERE id=?
		AND NOT EXISTS(SELECT 1 FROM reply_notices WHERE batch_id=?)`, id, id)
	return err
}

func (s *RequestService) ClaimReplyNoticeSend(ctx context.Context, id core.ReplyNoticeBatchID, worker core.ProcessIncarnation) (core.ReplyNoticeSendClaim, error) {
	claim := core.ReplyNoticeSendClaim{Kind: core.ReplyNoticeLost}
	err := s.store.transact(ctx, false, func(r records) error {
		batch, err := exactReplyNoticeBatch(r, id)
		if err != nil || !replyNoticeWorkerMatches(batch, worker) || batch.Sending {
			return err
		}
		blocking, err := readReplyNoticeBatch(r, "binding_id=? AND sending=1", batch.BindingID)
		if err != nil {
			return err
		}
		if blocking != nil {
			claim = core.ReplyNoticeSendClaim{Kind: core.ReplyNoticeWaiting, Blocking: blocking}
			return nil
		}
		frames, err := unattemptedReplyNoticeFrames(r, id)
		if err != nil {
			return err
		}
		if _, err := r.exec("UPDATE reply_notice_batches SET sending=1 WHERE id=?", id); err != nil {
			return err
		}
		claim = core.ReplyNoticeSendClaim{Kind: core.ReplyNoticeReady, Frames: frames}
		return nil
	})
	if err != nil {
		return core.ReplyNoticeSendClaim{}, err
	}
	return claim, nil
}

func unattemptedReplyNoticeFrames(r records, id core.ReplyNoticeBatchID) ([]core.ReplyNoticeFrame, error) {
	frames, err := scanRows(r, `SELECT request_id,text FROM reply_notices
		WHERE batch_id=? AND attempted=0 ORDER BY request_id LIMIT ?`, func(row scanner) (core.ReplyNoticeFrame, error) {
		var frame core.ReplyNoticeFrame
		err := row.Scan(&frame.RequestID, &frame.Text)
		return frame, err
	}, id, replyNoticeMaxFrames+1)
	if len(frames) > replyNoticeMaxFrames {
		return nil, errNoticeEvidence
	}
	return frames, err
}
