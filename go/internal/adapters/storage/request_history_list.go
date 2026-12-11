package storage

import (
	"context"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	RequestHistoryLimit          = 20
	RequestResultsLimit          = 8
	RequestHistoryMaxLimit       = 50
	RequestHistoryPreviewScalars = 160
	historyPreviewBytes          = utf8.UTFMax * RequestHistoryPreviewScalars
)

const historyChangeCountLimit = 50

type RequestHistoryBefore struct {
	AtMs      uint64
	RequestID core.RequestID
}

type RequestHistoryQuery struct {
	RecipientID  *core.IdentityID
	OriginatorID *core.IdentityID
	RoomID       *core.RoomID
	Since        *RoomHistorySince
	Before       *RequestHistoryBefore
	Limit        uint64
}

type RequestHistoryPage struct {
	Items      []RequestHistoryItem
	NextBefore *RequestHistoryBefore
	Room       *RoomHistoryChanges
}

type RequestHistoryItem struct {
	Summary                 core.OrchJobRequest
	Passthrough             *core.RequestHistoryPassthrough
	Preview                 *string
	ReplyCount              uint64
	ResponsePrefix          *string
	ResponsePrefixTruncated bool
}

// ReadRequestHistoryPage observes retained work, including acknowledged rows,
// in the same deferred snapshot as its cursor and delivery projection.
func (s *Storage) ReadRequestHistoryPage(ctx context.Context, q RequestHistoryQuery, now uint64) (RequestHistoryPage, error) {
	var page RequestHistoryPage
	if !safeTime(now) || !validRequestHistoryQuery(q) {
		return page, requestFailure("REQUEST_INPUT_INVALID", "Invalid request history query.", 1)
	}
	err := s.transact(ctx, true, func(r records) error {
		if q.RecipientID == nil && q.OriginatorID == nil {
			room, err := readRoomHistoryChanges(r, *q.RoomID, q.Since, now)
			if err != nil {
				return err
			}
			page.Room = &room
		}
		rows, err := readRequestHistoryKeys(r, q, now)
		if err != nil {
			return err
		}
		page.Items = make([]RequestHistoryItem, 0, min(uint64(len(rows)), q.Limit))
		if len(rows) == 0 {
			return nil
		}
		if uint64(len(rows)) > q.Limit {
			rows = rows[:q.Limit]
			page.NextBefore = &rows[len(rows)-1].before
		}
		calendar, err := readDigestCalendar(r.one(digestCalendarSelection))
		if err != nil {
			return err
		}
		delivery := deliveryProjector{r: r, now: now, calendar: calendar}
		for _, row := range rows {
			item, err := readRequestHistoryItem(&delivery, row)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		return nil
	})
	return page, err
}

func validRequestHistoryQuery(q RequestHistoryQuery) bool {
	return q.Limit >= 1 && q.Limit <= RequestHistoryMaxLimit &&
		(q.OriginatorID != nil || q.RecipientID != nil || q.RoomID != nil) &&
		(q.OriginatorID == nil || canonicalBindingID(string(*q.OriginatorID)) && q.RoomID == nil) &&
		(q.RecipientID == nil || canonicalBindingID(string(*q.RecipientID))) &&
		(q.RoomID == nil || canonicalBindingID(string(*q.RoomID))) &&
		(q.Since == nil || (q.RoomID != nil && q.RecipientID == nil && q.OriginatorID == nil &&
			(q.Since.Position == nil || core.ValidJSSafeInteger(*q.Since.Position)))) &&
		(q.Before == nil || safeTime(q.Before.AtMs) && q.Before.RequestID != "")
}

const historyPromptPrefixSQL = "CASE WHEN a.message_expires_at_ms>?5 THEN substr(CAST(a.message_text AS BLOB),1,?7) END"
const historyReplyCountSQL = "(SELECT COUNT(*) FROM request_attempts AS reply INDEXED BY request_thread_root " +
	"WHERE reply.thread_root_request_id=a.request_id AND reply.retention_expires_at_ms>?5)"
const historyResponsePrefixSQL = "CASE WHEN response.response_expires_at_ms>?5 THEN substr(CAST(response.body AS BLOB),1,?7+4) END"
const historyResponseJoinSQL = " LEFT JOIN request_responses AS response ON response.request_id=a.request_id AND (response.route_kind<>'remote' OR response.attempt_id=a.attempt_id)"

type requestHistoryKey struct {
	before        RequestHistoryBefore
	preview       []byte
	replies       uint64
	response      []byte
	responseBytes *uint64
}

func readRequestHistoryKeys(r records, q RequestHistoryQuery, now uint64) ([]requestHistoryKey, error) {
	var identity any = q.RecipientID
	var narrow any = q.RoomID
	timeColumn := "a.prepared_at_ms"
	index := "request_history_recipient"
	scope := "a.recipient_identity_id=?1 AND ?2 IS NULL"
	response, responseBytes, join := "NULL", "NULL", ""
	switch {
	case q.OriginatorID != nil:
		index = "request_history_originator_results"
		timeColumn = "a.response_submitted_at_ms"
		scope = "a.originator_identity_id=?1 AND (?2 IS NULL OR a.recipient_identity_id=?2) AND a.response_submitted_at_ms IS NOT NULL"
		identity, narrow = q.OriginatorID, q.RecipientID
	case q.RecipientID == nil:
		index = "request_history_room"
		scope = "?1 IS NULL AND a.room_id=?2"
	case q.RoomID != nil:
		index = "request_history_recipient_room"
		scope = "a.recipient_identity_id=?1 AND a.room_id=?2"
	}
	if q.OriginatorID != nil || q.RecipientID == nil {
		response = historyResponsePrefixSQL
		responseBytes = "response.body_bytes"
		join = historyResponseJoinSQL
	}
	before := "?3 IS NULL AND ?4 IS NULL"
	var timestamp *uint64
	var id *core.RequestID
	if q.Before != nil {
		before = "(" + timeColumn + ",a.request_id)<(?3,?4)"
		timestamp, id = &q.Before.AtMs, &q.Before.RequestID
	}
	rows, err := r.query(`SELECT `+timeColumn+`,a.request_id,
		`+historyPromptPrefixSQL+`,`+historyReplyCountSQL+`,`+response+`,`+responseBytes+`
		FROM request_attempts AS a INDEXED BY `+index+join+`
		WHERE `+scope+` AND (`+before+`) AND a.retention_expires_at_ms>?5
		ORDER BY `+timeColumn+` DESC,a.request_id DESC LIMIT ?6`,
		identity, narrow, timestamp, id, now, q.Limit+1, historyPreviewBytes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []requestHistoryKey
	for rows.Next() {
		var key requestHistoryKey
		if err := rows.Scan(&key.before.AtMs, &key.before.RequestID, &key.preview, &key.replies, &key.response, &key.responseBytes); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

func readRequestHistoryItem(d *deliveryProjector, row requestHistoryKey) (RequestHistoryItem, error) {
	id := row.before.RequestID
	attempt, err := d.r.Requests().FindByID(id)
	if err != nil {
		return RequestHistoryItem{}, err
	}
	if attempt == nil {
		return RequestHistoryItem{}, errRequestHistoryEvidence
	}
	summary, err := projectRequestHistorySummary(d, *attempt)
	if err != nil {
		return RequestHistoryItem{}, err
	}
	item := RequestHistoryItem{Summary: *summary, ReplyCount: row.replies}
	if row.preview != nil {
		preview, err := requestHistoryPreview(row.preview)
		if err != nil {
			return RequestHistoryItem{}, err
		}
		item.Preview = &preview
	}
	if row.response != nil {
		if row.responseBytes == nil {
			return RequestHistoryItem{}, errRequestHistoryEvidence
		}
		text, err := completeHistoryPrefix(row.response, historyPreviewBytes+utf8.UTFMax)
		if err != nil {
			return RequestHistoryItem{}, err
		}
		item.ResponsePrefix = &text
		item.ResponsePrefixTruncated = *row.responseBytes > uint64(len(text))
	}
	if item.Summary.Mode == string(core.RequestDeliveryPassthrough) {
		item.Passthrough, err = readHistoryPassthrough(d.r, id, d.now)
	}
	return item, err
}

func completeHistoryPrefix(data []byte, cap int) (string, error) {
	for at := 0; at < len(data); {
		if len(data) == cap && !utf8.FullRune(data[at:]) {
			return string(data[:at]), nil
		}
		r, size := utf8.DecodeRune(data[at:])
		if r == utf8.RuneError && size == 1 {
			return "", errRequestHistoryEvidence
		}
		at += size
	}
	return string(data), nil
}

func requestHistoryPreview(data []byte) (string, error) {
	text, err := completeHistoryPrefix(data, historyPreviewBytes)
	if err != nil {
		return "", err
	}
	count := 0
	for end := range text {
		if count == RequestHistoryPreviewScalars {
			return text[:end], nil
		}
		count++
	}
	return text, nil
}

type RoomHistorySince struct{ Position *uint64 }

type RoomHistoryChanges struct {
	Position     uint64
	ChangedSince *HistoryChangeCount
}

type HistoryChangeCount struct {
	Count uint64 `json:"count"`
	More  bool   `json:"more"`
}

func readRoomHistoryChanges(r records, roomID core.RoomID, since *RoomHistorySince, now uint64) (RoomHistoryChanges, error) {
	var changes RoomHistoryChanges
	var floor uint64
	err := r.one(`SELECT (SELECT value FROM change_cursor WHERE id=1),
		(SELECT value FROM room_change_floor WHERE id=1)`).Scan(&changes.Position, &floor)
	if err != nil || since == nil || since.Position == nil || *since.Position < floor || *since.Position > changes.Position {
		return changes, err
	}
	var count uint64
	err = r.one(`SELECT COUNT(*) FROM (SELECT 1 FROM room_request_changes AS c
		JOIN request_attempts a ON a.request_id=c.request_id
		WHERE c.room_id=? AND c.change_seq>? AND a.retention_expires_at_ms>? LIMIT ?)`,
		roomID, *since.Position, now, historyChangeCountLimit+1).Scan(&count)
	if err == nil {
		changes.ChangedSince = &HistoryChangeCount{Count: min(count, historyChangeCountLimit), More: count > historyChangeCountLimit}
	}
	return changes, err
}
