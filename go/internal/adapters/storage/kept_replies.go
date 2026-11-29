package storage

import (
	"context"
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
const keptReplyProjection = `WITH kept AS (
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
	FROM recent_responses WHERE kept_owner_identity_id=?1
)`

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
		items, err := scanRows(r, keptReplyProjection+`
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
		err := r.one(keptReplyProjection+` SELECT member_id,source,at_ms,body,truncated FROM kept WHERE key=?2`,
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
	if id, ok := strings.CutPrefix(key, "req_"); ok {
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
