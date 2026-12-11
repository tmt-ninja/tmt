package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	terminalSendIntervalMs = 1_000
	terminalSendQueueLimit = 3
	terminalSendExpiryMs   = 10 * 60_000
	terminalSendListedMs   = 10 * 60_000
)

const terminalSendColumns = `request_id,terminal_id,member_identity_id,sender_identity_id,line,
	created_at_ms,expires_at_ms,state,settled_at_ms,failure,answered_via`

var _ ports.TerminalSendStore = (*RequestService)(nil)

func readTerminalSend(row scanner) (core.TerminalSend, error) {
	var send core.TerminalSend
	err := row.Scan(&send.RequestID, &send.TerminalID, &send.MemberIdentityID, &send.SenderIdentityID,
		&send.Line, &send.CreatedAtMs, &send.ExpiresAtMs, &send.State, &send.SettledAtMs, &send.Failure, &send.AnsweredVia)
	if err == nil && !send.State.Valid() {
		err = requestState()
	}
	return send, err
}

func findTerminalSend(r records, id core.RequestID) (*core.TerminalSend, error) {
	send, err := readTerminalSend(r.one("SELECT "+terminalSendColumns+" FROM terminal_sends WHERE request_id=?", id))
	return optional(&send, err)
}

func (s *RequestService) TerminalSend(ctx context.Context, id core.RequestID) (*core.TerminalSend, error) {
	var send *core.TerminalSend
	err := s.store.transact(ctx, true, func(r records) error {
		var err error
		send, err = findTerminalSend(r, id)
		return err
	})
	return send, err
}

func (s *RequestService) ExpireTerminalSends(ctx context.Context) error {
	return s.transact(ctx, false, expireTerminalSends)
}

func (s *RequestService) expireTerminalSendsAt(ctx context.Context, now uint64) error {
	return s.store.transact(ctx, false, func(r records) error { return expireTerminalSends(r, now) })
}

func expireTerminalSends(r records, now uint64) error {
	ids, err := scanRows(r,
		"SELECT request_id FROM terminal_sends WHERE state='pending' AND expires_at_ms<=?",
		func(row scanner) (core.RequestID, error) {
			var id core.RequestID
			err := row.Scan(&id)
			return id, err
		}, now)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := settleTerminalSend(r, id, core.TerminalSendExpired, core.TerminalSendTyping{}, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *RequestService) ListTerminalSends(ctx context.Context) ([]core.TerminalSend, error) {
	var sends []core.TerminalSend
	err := s.transact(ctx, false, func(r records, now uint64) error {
		if err := expireTerminalSends(r, now); err != nil {
			return err
		}
		var err error
		sends, err = scanRows(r, "SELECT "+terminalSendColumns+` FROM terminal_sends
			WHERE state IN ('pending','allowed') OR settled_at_ms>=?
			ORDER BY created_at_ms,request_id`, readTerminalSend, now-min(now, terminalSendListedMs))
		return err
	})
	if err != nil {
		return nil, err
	}
	return sends, nil
}

func (s *RequestService) CreateTerminalSend(ctx context.Context, input core.DispatchInput, newSend core.NewTerminalSend,
	retentionDays uint64,
) (core.DispatchReceipt, core.TerminalSend, error) {
	now, err := requestNow(s.clock)
	if err != nil {
		return core.DispatchReceipt{}, core.TerminalSend{}, err
	}
	// Expiry commits even if the later create is refused.
	if err := s.expireTerminalSendsAt(ctx, now); err != nil {
		return core.DispatchReceipt{}, core.TerminalSend{}, err
	}
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.DispatchReceipt{}, core.TerminalSend{}, err
	}
	var receipt core.DispatchReceipt
	var send core.TerminalSend
	err = s.store.transact(ctx, false, func(r records) error {
		var recent, open int
		if err := r.one(`SELECT count(*) FROM terminal_sends
			WHERE sender_identity_id=? AND terminal_id=? AND created_at_ms>?`,
			newSend.SenderIdentityID, newSend.TerminalID, int64(now)-terminalSendIntervalMs).Scan(&recent); err != nil {
			return err
		}
		if recent > 0 {
			return requestFailure("TERMINAL_SEND_RATE", "Send at most one line a second to a terminal; nothing was stored.", 1)
		}
		if err := r.one(`SELECT count(*) FROM terminal_sends
			WHERE terminal_id=? AND state IN ('pending','allowed')`, newSend.TerminalID).Scan(&open); err != nil {
			return err
		}
		if open >= terminalSendQueueLimit {
			return requestFailure("TERMINAL_SEND_QUEUE_FULL", "Three lines already wait for an answer on this terminal; nothing was stored.", 1)
		}
		intent, ok := normalizeDispatchIntent(input, retentionDays)
		if !ok {
			return invalidDirectDispatch()
		}
		digest, err := dispatchDigest(intent)
		if err != nil {
			return err
		}
		receipt, _, err = dispatchInTransaction(r, intent, digest, cal, func() (uint64, *roomSendingPolicy, error) {
			policy, err := readDispatchSending(r, intent, cal, now)
			return now, policy, err
		})
		if err != nil {
			return err
		}
		if len(receipt.Items) != 1 || receipt.Items[0].Acceptance != core.DispatchQueued {
			if len(receipt.Items) == 1 && receipt.Items[0].Acceptance == core.DispatchRestricted {
				return requestFailure("ROUTE_RESTRICTED", "Your sending rule does not allow messages to the person; nothing was stored.", 1)
			}
			return requestFailure("TERMINAL_SEND_NO_PERSON", "No person is configured to allow the line; nothing was stored.", 1)
		}
		expires := now + terminalSendExpiryMs
		if !safeTime(expires) {
			return core.ErrAttemptDeadline
		}
		send = core.TerminalSend{
			RequestID: receipt.Items[0].RequestID, TerminalID: newSend.TerminalID,
			MemberIdentityID: newSend.MemberIdentityID, SenderIdentityID: newSend.SenderIdentityID, Line: newSend.Line,
			CreatedAtMs: now, ExpiresAtMs: expires, State: core.TerminalSendPending,
		}
		_, err = r.exec(`INSERT INTO terminal_sends(request_id,terminal_id,member_identity_id,sender_identity_id,
			line,created_at_ms,expires_at_ms,state) VALUES(?,?,?,?,?,?,?,'pending')`,
			send.RequestID, send.TerminalID, send.MemberIdentityID, send.SenderIdentityID, send.Line, now, expires)
		return err
	})
	if err != nil {
		return core.DispatchReceipt{}, core.TerminalSend{}, err
	}
	return receipt, send, nil
}

func (s *RequestService) AnswerTerminalSend(ctx context.Context, id core.RequestID,
	allow bool, via *string,
) (core.TerminalSend, error) {
	now, err := requestNow(s.clock)
	if err != nil {
		return core.TerminalSend{}, err
	}
	if err := s.expireTerminalSendsAt(ctx, now); err != nil {
		return core.TerminalSend{}, err
	}
	var settled *core.TerminalSend
	err = s.store.transact(ctx, false, func(r records) error {
		current, err := findTerminalSend(r, id)
		if err != nil {
			return err
		}
		if current == nil || current.State != core.TerminalSendPending {
			return requestFailure("TERMINAL_SEND_NOT_OPEN", "This send is no longer waiting: it was answered or has expired.", 1)
		}
		if _, err := r.exec("UPDATE terminal_sends SET answered_via=? WHERE request_id=?", via, id); err != nil {
			return err
		}
		if allow {
			_, err = r.exec("UPDATE terminal_sends SET state='allowed' WHERE request_id=? AND state='pending'", id)
		} else {
			err = settleTerminalSend(r, id, core.TerminalSendDenied, core.TerminalSendTyping{}, now)
		}
		if err != nil {
			return err
		}
		settled, err = findTerminalSend(r, id)
		if err == nil && settled == nil {
			return requestState()
		}
		return err
	})
	if err != nil {
		return core.TerminalSend{}, err
	}
	return *settled, nil
}

func (s *RequestService) FinishTerminalSend(ctx context.Context, id core.RequestID, typing core.TerminalSendTyping) error {
	state := core.TerminalSendTyped
	if typing.Failure != nil {
		state = core.TerminalSendFailed
	}
	return s.transact(ctx, false, func(r records, now uint64) error {
		return settleTerminalSend(r, id, state, typing, now)
	})
}

// A settled send keeps its state even when normal request rules forbid a
// final. Repository failures roll back both writes.
func settleTerminalSend(r records, id core.RequestID, state core.TerminalSendState, typing core.TerminalSendTyping, now uint64) error {
	moved, err := affectedOne(r.exec(`UPDATE terminal_sends SET state=?2,settled_at_ms=?3,failure=?4
		WHERE request_id=?1 AND state IN ('pending','allowed')`, id, state, now, typing.Failure))
	if err != nil || !moved {
		return err
	}
	existing, err := r.Responses().FindByRequest(id)
	if err != nil || existing != nil {
		return err
	}
	attempt, err := r.Requests().FindByID(id)
	if err != nil || attempt == nil || firstFinalRefusal(*attempt, "", now) != nil {
		return err
	}
	_, err = storeFinal(r, *attempt, terminalSendFinalText(state, typing), now)
	return err
}

func terminalSendFinalText(state core.TerminalSendState, typing core.TerminalSendTyping) string {
	switch state {
	case core.TerminalSendTyped:
		return "Allowed: the line was typed into " + typing.Member + " › " + typing.Terminal + "."
	case core.TerminalSendDenied:
		return "Denied: nothing was typed."
	case core.TerminalSendExpired:
		return "Expired: nobody answered within 10 minutes; nothing was typed."
	default:
		failure := "TERMINAL_UNAVAILABLE"
		if typing.Failure != nil {
			failure = *typing.Failure
		}
		return "Allowed, but nothing was typed into " + typing.Member + " › " + typing.Terminal + ": " + failure + "."
	}
}
