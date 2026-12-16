package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func resolveDispatchThreadRoot(r records, in dispatchIntent, now uint64) (*core.RequestID, error) {
	invalid := func() error {
		return requestFailure("DISPATCH_PARENT_INVALID", "The parent request is outside this dispatch's scope.", 1)
	}
	var root *core.RequestID
	var room *core.RoomID
	var from, to *core.IdentityID
	err := r.one(`SELECT thread_root_request_id,room_id,originator_identity_id,recipient_identity_id
		FROM request_attempts WHERE request_id=? AND retention_expires_at_ms>?`, *in.parent, now).
		Scan(&root, &room, &from, &to)
	if isNoRows(err) {
		return nil, invalid()
	}
	if err != nil {
		return nil, err
	}
	if in.roomID != nil {
		if room == nil || *room != *in.roomID {
			return nil, invalid()
		}
	} else {
		sender := in.originator.IdentityID
		if room != nil || sender == nil || from == nil || to == nil {
			return nil, invalid()
		}
		for _, recipient := range in.recipients {
			if !(*from == *sender && *to == recipient || *to == *sender && *from == recipient) {
				return nil, invalid()
			}
		}
	}
	if root == nil {
		root = in.parent
	}
	return root, nil
}

const keptReplyBudget = 64

// Sent inputs, dispatched answers and terminal pins share the same budget.
func keptReplyCountSQL(r records) (string, error) {
	present, err := sentPinTable(r, false)
	if err != nil {
		return "", err
	}
	if present {
		return "(" + answerCountSQL + " + (SELECT COUNT(*) FROM kept_messages WHERE owner_id=?1))", nil
	}
	return answerCountSQL, nil
}

var answerCountSQL = `(
	(SELECT COUNT(*) FROM request_attempts a
		WHERE a.originator_identity_id=?1 AND a.keep_reply=1 AND a.keep_removed=0 AND (
			EXISTS (SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
			OR EXISTS (SELECT 1 FROM recent_responses f WHERE f.sequence=a.kept_capture_sequence)
			OR (` + keptRequestPendingSQL("?2", "?3") + `)))
	+ (SELECT COUNT(*) FROM recent_responses WHERE kept_owner_identity_id=?1)
	+ (SELECT COUNT(*) FROM capture_batches WHERE kept_owner_identity_id=?1 AND closed_ms IS NULL)
)`

// The native kept.rs predicate is shared by admission budgets and conversation display.
func keptRequestPendingSQL(now, floor string) string {
	return "a.withdrawn_at_ms IS NULL AND a.response_submitted_at_ms IS NULL " +
		"AND a.status IN ('sending','sent','queued','uncertain') " +
		"AND (a.expires_at_ms>" + now + " OR a.prepared_at_ms>" + floor + ") " +
		"AND NOT EXISTS (SELECT 1 FROM request_passthrough p WHERE p.request_id=a.request_id " +
		"AND p.state IN ('answered','no_answer'))"
}

func admitDispatchKeep(r records, sender *core.IdentityID, now uint64) error {
	if sender == nil {
		return requestFailure("KEEP_REPLY_NOT_ALLOWED", "Only a person can mark a reply to keep.", 1)
	}
	person, err := digestIsUser(r, *sender)
	if err != nil {
		return err
	}
	if !person {
		return requestFailure("KEEP_REPLY_NOT_ALLOWED", "Only a person can mark a reply to keep.", 1)
	}
	var room bool
	count, err := keptReplyCountSQL(r)
	if err != nil {
		return err
	}
	err = r.one("SELECT "+count+" < ?4",
		*sender, now, int64(now)-core.ResponseAcceptanceWindowMs, keptReplyBudget).Scan(&room)
	if err != nil {
		return err
	}
	if !room {
		return requestFailure("KEEP_REPLY_LIMIT", "Kept replies are full. Remove a kept reply before marking another.", 1)
	}
	return nil
}

// ReadDispatchInline selects the bounded, replyable prompt used by the native
// advisory wake. A missing prompt or closed reply window falls back to a pointer.
func (s *RequestService) ReadDispatchInline(ctx context.Context, id core.RequestID) (*core.ReleasedWakePayload, error) {
	var payload *core.ReleasedWakePayload
	err := s.transact(ctx, true, func(r records, now uint64) error {
		attempt, err := r.Requests().FindByID(id)
		if err != nil || attempt == nil {
			return err
		}
		var message string
		err = r.one(`SELECT message_text FROM request_attempts WHERE request_id=? AND message_expires_at_ms>?
			AND message_bytes BETWEEN 1 AND 2048 AND message_text IS NOT NULL`, id, now).Scan(&message)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		policy, err := deliveryPolicy(r, id)
		if err != nil {
			return err
		}
		if len(message) > 2048 || firstFinalRefusal(*attempt, policy.mode, now) != nil {
			return nil
		}
		sender := "unknown"
		if attempt.Originator.IdentityID != nil {
			identity, err := r.Identities().FindByID(*attempt.Originator.IdentityID)
			if err != nil {
				return err
			}
			if identity != nil {
				sender = string(identity.Name)
			}
		} else if attempt.Origin == core.RequestOriginAutomation {
			sender, err = automationSenderLabel(r, id)
			if err != nil {
				return err
			}
		}
		root, err := readRequestThreadRoot(r, id, now)
		if err != nil {
			return err
		}
		payload = &core.ReleasedWakePayload{Attempt: *attempt, Message: message, SenderName: sender, ThreadRoot: root}
		return nil
	})
	return payload, err
}
