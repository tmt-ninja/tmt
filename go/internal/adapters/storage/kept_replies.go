package storage

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.KeptReplyStore = (*Storage)(nil)

var errInvalidKeptReply = errors.New("invalid kept reply selection")

const keptReplyLimit = 64

// Native storage/requests/kept.rs::PROJECTION prefers a request final to its
// linked capture, and separately shows captures pinned directly by the owner.
const keptAnswers = `WITH kept AS (
	SELECT a.request_id AS key,a.recipient_identity_id AS member_id,
		'request' AS source,f.submitted_at_ms AS at_ms,f.body AS body,0 AS truncated
	FROM request_attempts a JOIN request_responses f ON f.request_id=a.request_id
	WHERE a.originator_identity_id=?1 AND a.keep_reply=1 AND a.keep_removed=0
	UNION ALL
	SELECT a.request_id,a.recipient_identity_id,'passthrough',r.ended_ms,r.text,r.truncated
	FROM request_attempts a JOIN recent_responses r ON r.sequence=a.kept_capture_sequence
	WHERE a.originator_identity_id=?1 AND a.keep_reply=1 AND a.keep_removed=0
		AND NOT EXISTS (SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
	UNION ALL
	SELECT 'rsp_'||sequence,identity_id,'terminal',ended_ms,text,truncated
	FROM recent_responses WHERE kept_owner_identity_id=?1`

func keptReplyProjection(r records) (string, error) {
	present, err := sentPinTable(r, false)
	if err != nil {
		return "", err
	}
	if present {
		return keptAnswers + `
        UNION ALL SELECT 'msg_'||request_id, member_id, 'sent', at_ms, body, 0
        FROM kept_messages WHERE owner_id=?1)`, nil
	}
	return keptAnswers + ")", nil
}

func (s *Storage) ListKeptReplies(ctx context.Context, owner core.IdentityID, member *core.IdentityID, before *core.KeptReplyCursor, limit uint32) (core.KeptReplyPage, error) {
	if !canonicalBindingID(string(owner)) || (member != nil && !canonicalBindingID(string(*member))) ||
		limit < 1 || limit > keptReplyLimit {
		return core.KeptReplyPage{}, errInvalidKeptReply
	}
	var at *uint64
	var key *string
	if before != nil {
		if !safeTime(before.AtMs) || !validKeptReplyKey(before.Key) {
			return core.KeptReplyPage{}, errInvalidKeptReply
		}
		at, key = &before.AtMs, &before.Key
	}

	var page core.KeptReplyPage
	err := s.transact(ctx, true, func(r records) error {
		projection, err := keptReplyProjection(r)
		if err != nil {
			return err
		}
		items, err := scanRows(r, projection+`
			SELECT key,member_id,source,at_ms,substr(body,1,160)
			FROM kept WHERE (?2 IS NULL OR member_id=?2)
				AND (?3 IS NULL OR (at_ms,key)<(?3,?4))
			ORDER BY at_ms DESC,key DESC LIMIT ?5`, scanKeptReplyItem, owner, member, at, key, limit+1)
		if err != nil {
			return err
		}
		if len(items) > int(limit) {
			items = items[:limit]
			last := items[len(items)-1]
			page.NextBefore = &core.KeptReplyCursor{AtMs: last.AtMs, Key: last.Key}
		}
		page.Items = items
		return nil
	})
	if err != nil {
		return core.KeptReplyPage{}, err
	}
	return page, nil
}

func scanKeptReplyItem(row scanner) (core.KeptReplyItem, error) {
	var item core.KeptReplyItem
	err := row.Scan(&item.Key, &item.MemberID, &item.Source, &item.AtMs, &item.Excerpt)
	if err == nil && !utf8.ValidString(item.Excerpt) {
		err = errors.New("invalid UTF-8 in stored kept reply excerpt")
	}
	return item, err
}

func (s *Storage) ReadKeptReply(ctx context.Context, owner core.IdentityID, key string) (*core.KeptReplyDetail, error) {
	if !canonicalBindingID(string(owner)) || !validKeptReplyKey(key) {
		return nil, errInvalidKeptReply
	}
	var detail *core.KeptReplyDetail
	err := s.transact(ctx, true, func(r records) error {
		item := core.KeptReplyDetail{Key: key}
		projection, err := keptReplyProjection(r)
		if err != nil {
			return err
		}
		err = r.one(projection+` SELECT member_id,source,at_ms,body,truncated FROM kept WHERE key=?2`,
			owner, key).Scan(&item.MemberID, &item.Source, &item.AtMs, &item.Text, &item.Truncated)
		if err == nil && !utf8.ValidString(item.Text) {
			return errors.New("invalid UTF-8 in stored kept reply")
		}
		detail, err = optional(&item, err)
		return err
	})
	if err != nil {
		return nil, err
	}
	return detail, nil
}

func (s *Storage) RemoveKeptReply(ctx context.Context, owner core.IdentityID, key string) (bool, error) {
	if !canonicalBindingID(string(owner)) || !validKeptReplyKey(key) {
		return false, errInvalidKeptReply
	}
	var removed bool
	err := s.transact(ctx, false, func(r records) error {
		if request, ok := strings.CutPrefix(key, "msg_"); ok {
			if present, err := sentPinTable(r, false); err != nil || !present {
				return err
			}
			result, err := r.exec("DELETE FROM kept_messages WHERE owner_id=? AND request_id=?", owner, request)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			removed = n == 1
			return err
		}
		var capture *int64
		var err error
		if seq := keptReplySequence(key); seq != 0 {
			err = r.one(`UPDATE recent_responses SET kept_owner_identity_id=NULL
				WHERE sequence=?1 AND kept_owner_identity_id=?2 RETURNING sequence`, seq, owner).Scan(&capture)
		} else {
			err = r.one(`UPDATE request_attempts SET keep_removed=1
				WHERE request_id=?1 AND originator_identity_id=?2
					AND keep_reply=1 AND keep_removed=0
					AND (kept_capture_sequence IS NOT NULL
						OR EXISTS (SELECT 1 FROM request_responses f WHERE f.request_id=request_attempts.request_id))
				RETURNING kept_capture_sequence`, key, owner).Scan(&capture)
		}
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		removed = true
		if capture != nil {
			_, err = r.exec(`DELETE FROM recent_responses
				WHERE sequence=?1 AND ordinary_dropped=1 AND NOT `+capturePinned, *capture)
		}
		return err
	})
	return err == nil && removed, err
}

func validKeptReplyKey(key string) bool {
	if id, ok := strings.CutPrefix(strings.TrimPrefix(key, "msg_"), "req_"); ok {
		return canonicalBindingID(id)
	}
	return keptReplySequence(key) != 0
}

func keptReplySequence(key string) uint64 {
	digits, ok := strings.CutPrefix(key, "rsp_")
	if !ok {
		return 0
	}
	sequence, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || !safeTime(sequence) || strconv.FormatUint(sequence, 10) != digits {
		return 0
	}
	return sequence
}

// AddKeptReply maps native storage/requests/kept.rs add_kept_reply (#7071): the person keeps
// an existing request answer or terminal final by its kept key, with the pin, retention and
// 64 limit of a keep marked when sent. A capture key for a linked passthrough keeps that request.
func (s *Storage) AddKeptReply(ctx context.Context, owner core.IdentityID, key string, nowMs uint64) (core.KeptReplyAdd, error) {
	if !canonicalBindingID(string(owner)) || !validKeptReplyKey(key) || !safeTime(nowMs) {
		return core.KeptReplyAdd{}, errInvalidKeptReply
	}
	var result core.KeptReplyAdd
	err := s.transact(ctx, false, func(r records) error {
		var err error
		result, err = addKeptReply(r, owner, key, nowMs)
		return err
	})
	if err != nil {
		return core.KeptReplyAdd{}, err
	}
	return result, nil
}

func addKeptReply(r records, owner core.IdentityID, key string, now uint64) (core.KeptReplyAdd, error) {
	if request, ok := strings.CutPrefix(key, "msg_"); ok {
		return keepSentMessage(r, owner, request, now)
	}
	request := key
	if sequence := keptReplySequence(key); sequence != 0 {
		owned, linked, err := keptTerminalOwner(r, owner, sequence, now)
		switch {
		case err != nil:
			return core.KeptReplyAdd{}, err
		case owned == keptTerminalMissing:
			return core.KeptReplyAdd{Outcome: core.KeptReplyAddNotFound}, nil
		case owned == keptTerminalOther:
			return core.KeptReplyAdd{Outcome: core.KeptReplyAddNotYours}, nil
		case owned == keptTerminalDirect:
			return keepReply(r, owner, key, now, func() (sql.Result, error) {
				return r.exec(`UPDATE recent_responses SET kept_owner_identity_id=?2
					WHERE sequence=?1 AND kept_owner_identity_id IS NULL`, sequence, owner)
			})
		}
		request = linked
	}
	var originator *string
	var canonical bool
	var capture *int64
	err := r.one(`SELECT a.originator_identity_id,
			EXISTS(SELECT 1 FROM request_responses f
				WHERE f.request_id=a.request_id AND f.response_expires_at_ms>?2),
			(SELECT r.sequence FROM request_passthrough p
				JOIN recent_responses r ON r.sequence=p.answer_response
				WHERE p.request_id=a.request_id AND p.state='answered' AND p.folded=0
					AND r.ordinary_dropped=0 AND r.expires_ms>?2
					AND a.retention_expires_at_ms>?2
					AND NOT EXISTS(SELECT 1 FROM request_responses f
						WHERE f.request_id=a.request_id))
		FROM request_attempts a WHERE a.request_id=?1`, request, now).Scan(&originator, &canonical, &capture)
	if isNoRows(err) {
		return core.KeptReplyAdd{Outcome: core.KeptReplyAddNotFound}, nil
	}
	if err != nil {
		return core.KeptReplyAdd{}, err
	}
	if originator == nil || *originator != string(owner) {
		return core.KeptReplyAdd{Outcome: core.KeptReplyAddNotYours}, nil
	}
	if !canonical && capture == nil {
		var answered bool
		if err := r.one(`SELECT EXISTS(SELECT 1 FROM request_attempts a WHERE a.request_id=?1
				AND (a.response_submitted_at_ms IS NOT NULL
					OR EXISTS(SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
					OR EXISTS(SELECT 1 FROM request_passthrough p
						WHERE p.request_id=a.request_id AND p.state='answered')))`, request).Scan(&answered); err != nil {
			return core.KeptReplyAdd{}, err
		}
		if answered {
			return core.KeptReplyAdd{Outcome: core.KeptReplyAddNotFound}, nil
		}
		return core.KeptReplyAdd{Outcome: core.KeptReplyAddNoAnswer}, nil
	}
	return keepReply(r, owner, request, now, func() (sql.Result, error) {
		return r.exec(`UPDATE request_attempts SET keep_reply=1,keep_removed=0,
				kept_capture_sequence=COALESCE(?2,kept_capture_sequence)
			WHERE request_id=?1`, request, capture)
	})
}

type keptTerminal int

const (
	keptTerminalMissing keptTerminal = iota
	keptTerminalRequest
	keptTerminalDirect
	keptTerminalOther
)

// keptTerminalOwner maps native kept.rs terminal_owner: whose live terminal final a
// capture key names, and the request it answers when a passthrough links it.
func keptTerminalOwner(r records, owner core.IdentityID, sequence, now uint64) (keptTerminal, string, error) {
	var live bool
	if err := r.one(`SELECT EXISTS(SELECT 1 FROM recent_responses r JOIN identities i ON i.id=r.identity_id
			WHERE r.sequence=?1 AND r.ordinary_dropped=0 AND r.expires_ms>?2
				AND i.retired_at_ms IS NULL)`, sequence, now).Scan(&live); err != nil {
		return 0, "", err
	}
	if !live {
		return keptTerminalMissing, "", nil
	}
	var linked string
	err := r.one(`SELECT request_id FROM request_passthrough
		WHERE answer_response=?1 AND state='answered' AND folded=0
		ORDER BY delivered_at_ms,request_id LIMIT 1`, sequence).Scan(&linked)
	if err == nil {
		return keptTerminalRequest, linked, nil
	}
	if !isNoRows(err) {
		return 0, "", err
	}
	var foreign bool
	if err := r.one(`SELECT EXISTS(SELECT 1 FROM capture_entries e
			JOIN capture_entries input ON input.batch_id=e.batch_id AND input.kind='input'
			LEFT JOIN request_attempts a ON a.request_id=input.request_id
			WHERE e.kind='final' AND e.response_sequence=?1
				AND a.originator_identity_id IS NOT ?2)`, sequence, owner).Scan(&foreign); err != nil {
		return 0, "", err
	}
	if foreign {
		return keptTerminalOther, "", nil
	}
	return keptTerminalDirect, "", nil
}

// keepReply maps native kept.rs keep: the existing item unchanged, or a pin under the
// person's budget and the new item.
func keepReply(r records, owner core.IdentityID, key string, now uint64, pin func() (sql.Result, error)) (core.KeptReplyAdd, error) {
	item, err := keptReplyItem(r, owner, key)
	if err != nil || item != nil {
		return core.KeptReplyAdd{Outcome: core.KeptReplyAdded, Item: item}, err
	}
	var room bool
	count, err := keptReplyCountSQL(r)
	if err != nil {
		return core.KeptReplyAdd{}, err
	}
	if err := r.one("SELECT "+count+" < ?4",
		owner, now, int64(now)-core.ResponseAcceptanceWindowMs, keptReplyBudget).Scan(&room); err != nil {
		return core.KeptReplyAdd{}, err
	}
	if !room {
		return core.KeptReplyAdd{Outcome: core.KeptReplyAddFull}, nil
	}
	pinned, err := pin()
	if err != nil {
		return core.KeptReplyAdd{}, err
	}
	changed, err := pinned.RowsAffected()
	if err != nil {
		return core.KeptReplyAdd{}, err
	}
	if changed == 0 {
		return core.KeptReplyAdd{Outcome: core.KeptReplyAddNotYours}, nil
	}
	// The pin and the projection read the same rows, so this fails only on a bug.
	item, err = keptReplyItem(r, owner, key)
	if err != nil {
		return core.KeptReplyAdd{}, err
	}
	if item == nil {
		return core.KeptReplyAdd{}, errors.New("the kept reply did not appear")
	}
	return core.KeptReplyAdd{Outcome: core.KeptReplyAdded, Item: item}, nil
}

func keptReplyItem(r records, owner core.IdentityID, key string) (*core.KeptReplyItem, error) {
	item := core.KeptReplyItem{Key: key}
	projection, err := keptReplyProjection(r)
	if err != nil {
		return nil, err
	}
	err = r.one(projection+` SELECT member_id,source,at_ms,substr(body,1,160) FROM kept WHERE key=?2`,
		owner, key).Scan(&item.MemberID, &item.Source, &item.AtMs, &item.Excerpt)
	if err == nil && !utf8.ValidString(item.Excerpt) {
		return nil, errors.New("invalid UTF-8 in stored kept reply excerpt")
	}
	return optional(&item, err)
}

// Keep only the configured person's retained direct input. The request and
// its answer have independent keys. Repeating a pin after expiry is a no-op.
func keepSentMessage(r records, owner core.IdentityID, request string, now uint64) (core.KeptReplyAdd, error) {
	key := "msg_" + request
	item, err := keptReplyItem(r, owner, key)
	if err != nil || item != nil {
		return core.KeptReplyAdd{Outcome: core.KeptReplyAdded, Item: item}, err
	}
	var mine bool
	err = r.one(`SELECT originator_identity_id IS ?2 FROM request_attempts
        WHERE request_id=?1 AND room_id IS NULL AND recipient_identity_id IS NOT NULL
            AND route_kind!='remote' AND withdrawn_at_ms IS NULL AND status IN ('sent','queued','uncertain')
            AND message_text IS NOT NULL AND message_expires_at_ms>?3`, request, owner, now).Scan(&mine)
	if isNoRows(err) {
		return core.KeptReplyAdd{Outcome: core.KeptReplyAddNotFound}, nil
	}
	if err != nil {
		return core.KeptReplyAdd{}, err
	}
	if !mine {
		return core.KeptReplyAdd{Outcome: core.KeptReplyAddNotYours}, nil
	}
	return keepReply(r, owner, key, now, func() (sql.Result, error) {
		if _, err := sentPinTable(r, true); err != nil {
			return nil, err
		}
		return r.exec(`INSERT INTO kept_messages(owner_id,request_id,member_id,at_ms,body)
        SELECT originator_identity_id,request_id,recipient_identity_id,prepared_at_ms,message_text
        FROM request_attempts WHERE request_id=? AND originator_identity_id=?`, request, owner)
	})
}
