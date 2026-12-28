package storage

import (
	"context"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const maxNoticeTimeoutMs = 86_400_000

var _ ports.RequestNoticeService = (*RequestService)(nil)

var errNoticeEvidence = errors.New("invalid stored request notification")

func (s *RequestService) EnableNotifications(ctx context.Context, id core.RequestID, policy core.NotificationPolicy) error {
	if id == "" {
		return requestState()
	}
	return s.transact(ctx, false, func(r records, now uint64) error {
		attempt, err := r.Requests().FindByID(id)
		if err != nil {
			return err
		}
		if attempt == nil {
			return noticeRequestMissing()
		}
		return enableNotifications(r, *attempt, policy, now)
	})
}

func enableNotifications(r records, attempt core.RequestAttempt, policy core.NotificationPolicy, now uint64) error {
	if !validNoticePolicy(policy) || attempt.Originator.IdentityID == nil || attempt.Kind != core.RequestKindRequest ||
		attempt.Status != core.AttemptPrepared && attempt.Status != core.AttemptQueued ||
		attempt.ResponseSubmittedAtMs != nil || attempt.Withdrawal != nil || attempt.RetentionExpiresAtMs <= now {
		return requestState()
	}
	existing, err := readNotification(r, attempt.RequestID)
	if err != nil {
		return err
	}
	if existing != nil {
		if !sameNoticePolicy(existing.Policy, policy) {
			return requestState()
		}
		return nil
	}
	var pid *uint64
	var start *string
	if policy.Waiter != nil {
		pid, start = &policy.Waiter.PID, &policy.Waiter.StartIdentity
	}
	_, err = r.exec(`INSERT INTO request_notifications(request_id,deadline_ms,timeout_ms,waiter_pid,waiter_start)
		VALUES(?,?,?,?,?)`, attempt.RequestID, policy.DeadlineMs, policy.TimeoutMs, pid, start)
	return err
}

func validNoticePolicy(p core.NotificationPolicy) bool {
	return safeTime(p.DeadlineMs) && p.TimeoutMs > 0 && p.TimeoutMs <= maxNoticeTimeoutMs &&
		(p.Waiter == nil || safeTime(p.Waiter.PID) && validStart(p.Waiter.StartIdentity))
}

func sameNoticePolicy(a, b core.NotificationPolicy) bool {
	if a.DeadlineMs != b.DeadlineMs || a.TimeoutMs != b.TimeoutMs || (a.Waiter == nil) != (b.Waiter == nil) {
		return false
	}
	return a.Waiter == nil || *a.Waiter == *b.Waiter
}

func noticeRequestMissing() *core.RequestFailure {
	return requestFailure("REQUEST_STATE_ERROR", "Request attempt was not found.", 1)
}

func readNotification(r records, id core.RequestID) (*core.RequestNotification, error) {
	var out core.RequestNotification
	var pid *uint64
	var start *string
	err := r.one(`SELECT deadline_ms,timeout_ms,waiter_pid,waiter_start,reply_state,timeout_state,observed
		FROM request_notifications WHERE request_id=?`, id).Scan(&out.Policy.DeadlineMs, &out.Policy.TimeoutMs,
		&pid, &start, &out.Reply, &out.Timeout, &out.Observed)
	if err != nil {
		return optional(&out, err)
	}
	out.Policy.Waiter, err = readIncarnation(pid, start)
	if err != nil || !out.Reply.Valid() || !out.Timeout.Valid() || !validNoticePolicy(out.Policy) {
		return nil, errNoticeEvidence
	}
	return &out, nil
}

func (s *RequestService) ReadNotification(ctx context.Context, id core.RequestID) (*core.RequestNotification, error) {
	if id == "" {
		return nil, requestState()
	}
	var out *core.RequestNotification
	err := s.store.transact(ctx, true, func(r records) error {
		var err error
		out, err = readNotification(r, id)
		return err
	})
	return out, err
}

type responseNotice struct {
	gone     *core.GoneWaiter
	calendar digestCalendar
	quiet    bool
}

func (s *RequestService) responseNotice(ctx context.Context, gone *core.GoneWaiter, claim bool) (*responseNotice, error) {
	if !claim {
		return nil, nil
	}
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return nil, err
	}
	return &responseNotice{gone: gone, calendar: cal}, nil
}

func releaseGoneWaiter(r records, attempt *core.RequestAttempt, gone *core.GoneWaiter, now uint64) error {
	if !attempt.WaitActive || gone == nil || gone.RequestID != attempt.RequestID || gone.Policy.Waiter == nil {
		return nil
	}
	current, err := readNotification(r, attempt.RequestID)
	if err != nil || current == nil || !sameNoticePolicy(current.Policy, gone.Policy) {
		return err
	}
	if err := r.Requests().ReleaseWait(attempt.AttemptID, now); err != nil {
		return err
	}
	attempt.WaitActive = false
	return nil
}

func hasStoredFinal(r records, id core.RequestID) (bool, error) {
	var exists bool
	err := r.one("SELECT EXISTS(SELECT 1"+exactResponse+")", id).Scan(&exists)
	return exists, err
}

func (s *RequestService) FinishWaitWithHint(ctx context.Context, id core.AttemptID, delivered bool) (*core.OriginatorHint, error) {
	if id == "" {
		return nil, requestState()
	}
	var cal digestCalendar
	if !delivered {
		var err error
		cal, err = s.store.loadDigestCalendar(ctx)
		if err != nil {
			return nil, err
		}
	}
	var hint *core.OriginatorHint
	err := s.transact(ctx, false, func(r records, now uint64) error {
		attempt, err := r.Requests().FindByAttemptID(id)
		if err != nil {
			return err
		}
		if attempt == nil {
			return noticeRequestMissing()
		}
		if !attempt.WaitActive {
			return nil
		}
		if err := r.Requests().ReleaseWait(id, now); err != nil {
			return err
		}
		if delivered {
			_, err := r.exec("UPDATE request_notifications SET observed=1 WHERE request_id=? AND observed=0", attempt.RequestID)
			return err
		}
		final, err := hasStoredFinal(r, attempt.RequestID)
		if err != nil || !final {
			return err
		}
		attempt.WaitActive = false
		hint, err = claimOriginatorHint(r, *attempt, core.HintReply, cal, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return hint, nil
}

func (s *RequestService) ClaimTimeoutHint(ctx context.Context, id core.RequestID) (*core.OriginatorHint, error) {
	if id == "" {
		return nil, requestState()
	}
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return nil, err
	}
	var hint *core.OriginatorHint
	err = s.transact(ctx, false, func(r records, now uint64) error {
		attempt, err := r.Requests().FindByID(id)
		if err != nil {
			return err
		}
		if attempt == nil {
			return noticeRequestMissing()
		}
		final, err := hasStoredFinal(r, id)
		if err != nil || final {
			return err
		}
		hint, err = claimOriginatorHint(r, *attempt, core.HintTimeout, cal, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return hint, nil
}

func claimOriginatorHint(r records, attempt core.RequestAttempt, kind core.HintKind, cal digestCalendar, now uint64) (*core.OriginatorHint, error) {
	originator := attempt.Originator.IdentityID
	if originator == nil || attempt.RetentionExpiresAtMs <= now || attempt.WaitActive || attempt.Withdrawal != nil {
		return nil, nil
	}
	notification, err := readNotification(r, attempt.RequestID)
	if err != nil || notification == nil || notification.Observed {
		return nil, err
	}
	state := notification.Reply
	if kind == core.HintTimeout {
		state = notification.Timeout
		if now < notification.Policy.DeadlineMs {
			return nil, nil
		}
	}
	if state != core.WakeNotAttempted {
		return nil, nil
	}
	identity, err := r.Identities().FindByID(*originator)
	if err != nil {
		return nil, err
	}
	next := core.WakeUnavailable
	if identity != nil {
		held, err := holdOriginatorHint(r, *identity, attempt, kind, cal, now)
		if err != nil || held {
			return nil, err
		}
		next = core.WakeClaimed
	}
	if err := updateHintState(r, attempt.RequestID, kind, state, next); err != nil || next != core.WakeClaimed {
		return nil, err
	}
	return &core.OriginatorHint{RequestID: attempt.RequestID, OriginatorID: *originator,
		RecipientID: attempt.Recipient, Kind: kind, TimeoutMs: notification.Policy.TimeoutMs}, nil
}

func updateHintState(r records, id core.RequestID, kind core.HintKind, old, next core.WakeState) error {
	column := "reply_state"
	if kind == core.HintTimeout {
		column = "timeout_state"
	}
	ok, err := affectedOne(r.exec("UPDATE request_notifications SET "+column+"=? WHERE request_id=? AND "+column+"=?", next, id, old))
	if !ok && err == nil {
		return requestState()
	}
	return err
}

func (s *RequestService) SettleHint(ctx context.Context, hint core.OriginatorHint, outcome core.WakeState) error {
	held := outcome == core.WakeQuestion
	if held {
		outcome = core.WakeUnavailable
	}
	if hint.RequestID == "" || !hint.Kind.Valid() || !outcome.IsSettlement() {
		return requestState()
	}
	return s.transact(ctx, false, func(r records, now uint64) error {
		attempt, err := r.Requests().FindByID(hint.RequestID)
		if err != nil {
			return err
		}
		if attempt == nil {
			return noticeRequestMissing()
		}
		if attempt.Originator.IdentityID == nil || *attempt.Originator.IdentityID != hint.OriginatorID ||
			!sameOptionalIdentity(attempt.Recipient, hint.RecipientID) {
			return requestState()
		}
		notice, err := readNotification(r, hint.RequestID)
		if err != nil {
			return err
		}
		if notice == nil || notice.Policy.TimeoutMs != hint.TimeoutMs {
			return requestState()
		}
		if held {
			kind, source := core.DigestKindResult, core.DigestSourceResult
			if hint.Kind == core.HintTimeout {
				kind, source = core.DigestKindFyi, core.DigestSourceTimeout
			}
			if err := queueQuestion(r, hint.OriginatorID, hint.RequestID, kind, source, now); err != nil {
				return err
			}
		}
		return updateHintState(r, hint.RequestID, hint.Kind, core.WakeClaimed, outcome)
	})
}

func sameOptionalIdentity(a, b *core.IdentityID) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func (s *RequestService) ReadNoticeContext(ctx context.Context, id core.RequestID, withReply bool) (*core.NoticeContext, error) {
	if id == "" {
		return nil, requestState()
	}
	var out *core.NoticeContext
	err := s.transact(ctx, true, func(r records, now uint64) error {
		attempt, err := r.Requests().FindByID(id)
		if err != nil || attempt == nil || attempt.RetentionExpiresAtMs <= now {
			return err
		}
		result := core.NoticeContext{RecipientID: attempt.Recipient, ResultID: id}
		err = r.one(`SELECT CASE WHEN message_expires_at_ms>? AND message_bytes IS NOT NULL THEN message_text END
			FROM request_attempts WHERE request_id=?`, now, id).Scan(&result.Prompt)
		if err != nil {
			return err
		}
		if withReply {
			if reply, err := lookupResponse(r, id, now); err == nil && reply.Final != nil {
				result.Reply = &reply.Final.Body
			}
		}
		if err := shortenNoticeResult(r, &result, now); err != nil {
			return err
		}
		out = &result
		return nil
	})
	return out, err
}

func shortenNoticeResult(r records, result *core.NoticeContext, now uint64) error {
	uuid, ok := strings.CutPrefix(string(result.ResultID), "req_")
	if !ok || !core.ValidUUID(uuid) || uuid == "00000000-0000-0000-0000-000000000000" {
		return nil
	}
	short := uuid[:8]
	lower, upper, err := resultPrefixRange(short)
	if err != nil {
		return err
	}
	var count uint64
	var matched *core.RequestID
	var shadowed bool
	err = r.one(`SELECT COUNT(*), MIN(request_id), EXISTS(
		SELECT 1 FROM request_attempts WHERE request_id=?1 AND retention_expires_at_ms>?2)
		FROM (SELECT request_id FROM request_attempts WHERE request_id>=?3 AND request_id<?4
			AND retention_expires_at_ms>?2 LIMIT 2)`, short, now, lower, upper).Scan(&count, &matched, &shadowed)
	if err == nil && !shadowed && count == 1 && matched != nil && *matched == result.ResultID {
		result.ResultID = core.RequestID(short)
	}
	return err
}
