package storage

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func (s *RequestService) DivertClaimedHint(ctx context.Context, hint core.OriginatorHint) (core.ReplyNoticeAdmission, error) {
	if !hint.Kind.Valid() || hint.RequestID == "" {
		return core.ReplyNoticeAdmissionLost, requestState()
	}
	return s.admitReplyNotice(ctx, func(r records, now uint64, cal digestCalendar) (core.ReplyNoticeAdmission, error) {
		attempt, err := matchingClaimedHint(r, hint)
		if err != nil || attempt == nil {
			return core.ReplyNoticeAdmissionLost, err
		}
		// A queued reply is owned by its worker. Immediate delivery does
		// not displace it, even when the invocation still has the hint.
		if hint.Kind == core.HintReply {
			var queued bool
			err := r.one("SELECT EXISTS(SELECT 1 FROM reply_notices WHERE request_id=?)", hint.RequestID).Scan(&queued)
			if err != nil || queued {
				return core.ReplyNoticeAdmissionLost, err
			}
		}
		// Native checks for a final when claiming the timeout. This last
		// pre-input check only re-evaluates Digest on that existing claim.
		return divertClaimedOriginatorHint(r, *attempt, hint.Kind, cal, now)
	})
}

func (s *RequestService) admitReplyNotice(ctx context.Context, apply func(records, uint64, digestCalendar) (core.ReplyNoticeAdmission, error)) (core.ReplyNoticeAdmission, error) {
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.ReplyNoticeAdmissionLost, err
	}
	var admission core.ReplyNoticeAdmission
	err = s.transact(ctx, false, func(r records, now uint64) error {
		var err error
		admission, err = apply(r, now, cal)
		return err
	})
	if err != nil {
		return core.ReplyNoticeAdmissionLost, err
	}
	return admission, nil
}

func sendingReplyNoticeBatch(r records, id core.ReplyNoticeBatchID, worker core.ProcessIncarnation) (*core.ReplyNoticeBatch, error) {
	batch, err := exactReplyNoticeBatch(r, id)
	if err != nil || !replyNoticeWorkerMatches(batch, worker) || !batch.Sending {
		return nil, err
	}
	return batch, nil
}

func divertReplyNoticeFrame(r records, batch core.ReplyNoticeBatch, request core.RequestID, cal digestCalendar, now uint64) (core.ReplyNoticeAdmission, error) {
	attempt, err := r.Requests().FindByID(request)
	if err != nil || attempt == nil || !matchesIdentity(attempt.Originator.IdentityID, batch.OriginatorID) {
		return core.ReplyNoticeAdmissionLost, err
	}
	notice, err := readNotification(r, request)
	if err != nil || notice == nil || notice.Reply != core.WakeClaimed {
		return core.ReplyNoticeAdmissionLost, err
	}
	return divertClaimedOriginatorHint(r, *attempt, core.HintReply, cal, now)
}

// Every caller has already verified the claim and that a queued frame, if
// present, is untouched. The hold, removal and lost transport right commit together.
func divertClaimedOriginatorHint(r records, attempt core.RequestAttempt, kind core.HintKind, cal digestCalendar, now uint64) (core.ReplyNoticeAdmission, error) {
	identity, err := r.Identities().FindByID(*attempt.Originator.IdentityID)
	if err != nil {
		return core.ReplyNoticeAdmissionLost, err
	}
	if identity == nil {
		return core.ReplyNoticeAdmitted, nil
	}
	held, err := holdOriginatorHint(r, *identity, attempt, kind, cal, now)
	if err != nil {
		return core.ReplyNoticeAdmissionLost, err
	}
	if !held {
		return core.ReplyNoticeAdmitted, nil
	}
	if kind == core.HintReply {
		if _, err := r.exec("DELETE FROM reply_notices WHERE request_id=? AND attempted=0", attempt.RequestID); err != nil {
			return core.ReplyNoticeAdmissionLost, err
		}
	}
	if err := updateHintState(r, attempt.RequestID, kind, core.WakeClaimed, core.WakeUnavailable); err != nil {
		return core.ReplyNoticeAdmissionLost, err
	}
	return core.ReplyNoticeHeld, nil
}

func (s *RequestService) AdmitReplyNoticeFrame(ctx context.Context, id core.ReplyNoticeBatchID, worker core.ProcessIncarnation, request core.RequestID) (core.ReplyNoticeAdmission, error) {
	return s.admitReplyNotice(ctx, func(r records, now uint64, cal digestCalendar) (core.ReplyNoticeAdmission, error) {
		batch, err := sendingReplyNoticeBatch(r, id, worker)
		if err != nil || batch == nil {
			return core.ReplyNoticeAdmissionLost, err
		}
		var pending bool
		err = r.one("SELECT EXISTS(SELECT 1 FROM reply_notices WHERE batch_id=? AND request_id=? AND attempted=0)", id, request).Scan(&pending)
		if err != nil || !pending {
			return core.ReplyNoticeAdmissionLost, err
		}
		admission, err := divertReplyNoticeFrame(r, *batch, request, cal, now)
		if err != nil || admission != core.ReplyNoticeAdmitted {
			return admission, err
		}
		_, err = r.exec("UPDATE reply_notices SET attempted=1 WHERE batch_id=? AND request_id=? AND attempted=0", id, request)
		return admission, err
	})
}

// ErrJoinedReplyNoticeClaim identifies the attempted-input write failure.
var ErrJoinedReplyNoticeClaim = errors.New("Claim joined reply notice input failed")

func (s *RequestService) AdmitReplyNoticeFallback(ctx context.Context, id core.ReplyNoticeBatchID, worker core.ProcessIncarnation) (core.ReplyNoticeAdmission, error) {
	return s.admitReplyNotice(ctx, func(r records, now uint64, cal digestCalendar) (core.ReplyNoticeAdmission, error) {
		batch, err := sendingReplyNoticeBatch(r, id, worker)
		if err != nil || batch == nil {
			return core.ReplyNoticeAdmissionLost, err
		}
		frames, err := unattemptedReplyNoticeFrames(r, id)
		if err != nil {
			return core.ReplyNoticeAdmissionLost, err
		}
		var held, lost bool
		for _, frame := range frames {
			admission, err := divertReplyNoticeFrame(r, *batch, frame.RequestID, cal, now)
			if err != nil {
				return core.ReplyNoticeAdmissionLost, err
			}
			held = held || admission == core.ReplyNoticeHeld
			lost = lost || admission == core.ReplyNoticeAdmissionLost
		}
		// A previously attempted frame may belong to a driver path that
		// the same worker proved unsent. It never goes back into Digest.
		if held {
			return core.ReplyNoticeHeld, nil
		}
		if lost {
			return core.ReplyNoticeAdmissionLost, nil
		}
		if _, err := r.exec("UPDATE reply_notices SET attempted=1 WHERE batch_id=? AND attempted=0", id); err != nil {
			return core.ReplyNoticeAdmissionLost, errors.Join(ErrJoinedReplyNoticeClaim, err)
		}
		return core.ReplyNoticeAdmitted, nil
	})
}

func (s *RequestService) SettleReplyNoticeFrame(ctx context.Context, id core.ReplyNoticeBatchID, worker core.ProcessIncarnation, request core.RequestID, outcome core.WakeState) error {
	held := outcome == core.WakeQuestion
	if held {
		outcome = core.WakeUnavailable
	}
	if request == "" || !outcome.IsSettlement() {
		return requestState()
	}
	return s.transact(ctx, false, func(r records, now uint64) error {
		batch, err := sendingReplyNoticeBatch(r, id, worker)
		if err != nil || batch == nil {
			return err
		}
		if held {
			var attempted bool
			if err := r.one("SELECT EXISTS(SELECT 1 FROM reply_notices WHERE batch_id=? AND request_id=? AND attempted=1)", id, request).Scan(&attempted); err != nil || !attempted {
				return err
			}
			if err := queueQuestion(r, batch.OriginatorID, request, core.DigestKindResult, core.DigestSourceResult, now); err != nil {
				return err
			}
		}
		if _, err := r.exec(`UPDATE request_notifications SET reply_state=? WHERE request_id=? AND reply_state='claimed'
			AND EXISTS(SELECT 1 FROM reply_notices WHERE batch_id=? AND request_id=? AND attempted=1)`, outcome, request, id, request); err != nil {
			return err
		}
		_, err = r.exec("DELETE FROM reply_notices WHERE batch_id=? AND request_id=? AND attempted=1", id, request)
		return err
	})
}

func (s *RequestService) SettleReplyNoticeBatch(ctx context.Context, id core.ReplyNoticeBatchID, worker core.ProcessIncarnation, outcome core.WakeState) error {
	held := outcome == core.WakeQuestion
	if held {
		outcome = core.WakeUnavailable
	}
	if !outcome.IsSettlement() {
		return requestState()
	}
	return s.transact(ctx, false, func(r records, now uint64) error {
		batch, err := sendingReplyNoticeBatch(r, id, worker)
		if err != nil || batch == nil {
			return err
		}
		if held {
			ids, err := scanRows(r, "SELECT request_id FROM reply_notices WHERE batch_id=? AND attempted=1", func(row scanner) (core.RequestID, error) {
				var req core.RequestID
				err := row.Scan(&req)
				return req, err
			}, id)
			if err != nil {
				return err
			}
			for _, req := range ids {
				if err := queueQuestion(r, batch.OriginatorID, req, core.DigestKindResult, core.DigestSourceResult, now); err != nil {
					return err
				}
			}
		}
		if _, err := r.exec(`UPDATE request_notifications SET reply_state=? WHERE reply_state='claimed'
			AND request_id IN (SELECT request_id FROM reply_notices WHERE batch_id=? AND attempted=1)`, outcome, id); err != nil {
			return err
		}
		if _, err := r.exec("DELETE FROM reply_notices WHERE batch_id=? AND attempted=1", id); err != nil {
			return err
		}
		return finishReplyNoticeBatch(r, id)
	})
}

func (s *RequestService) FinishReplyNoticeBatch(ctx context.Context, id core.ReplyNoticeBatchID, worker core.ProcessIncarnation) error {
	return s.store.transact(ctx, false, func(r records) error {
		batch, err := sendingReplyNoticeBatch(r, id, worker)
		if err != nil || batch == nil {
			return err
		}
		return finishReplyNoticeBatch(r, id)
	})
}
