package storage

import (
	"context"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	RequestHistoryLimit    = 20
	RequestHistoryMaxLimit = 50
	historyPreviewScalars  = 160
	historyPreviewBytes    = utf8.UTFMax * historyPreviewScalars
)

type RequestHistoryBefore struct {
	PreparedAtMs uint64         `json:"preparedAtMs"`
	RequestID    core.RequestID `json:"requestId"`
}

type RecipientHistoryQuery struct {
	RecipientID core.IdentityID
	RoomID      *core.RoomID
	Before      *RequestHistoryBefore
	Limit       uint64
}

type RecipientHistoryPage struct {
	Items      []RequestHistoryItem
	NextBefore *RequestHistoryBefore
}

type RequestHistoryItem struct {
	Summary     core.OrchJobRequest
	Passthrough *core.RequestHistoryPassthrough
	Preview     *string
	ReplyCount  uint64
}

// ReadRecipientHistory observes retained work, including acknowledged rows,
// in the same deferred snapshot as its cursor and delivery projection.
func (s *Storage) ReadRecipientHistory(ctx context.Context, q RecipientHistoryQuery, now uint64) (RecipientHistoryPage, error) {
	var page RecipientHistoryPage
	if !safeTime(now) || q.Limit == 0 || q.Limit > RequestHistoryMaxLimit ||
		!canonicalBindingID(string(q.RecipientID)) || q.RoomID != nil && !canonicalBindingID(string(*q.RoomID)) ||
		q.Before != nil && (!safeTime(q.Before.PreparedAtMs) || q.Before.RequestID == "") {
		return page, requestFailure("REQUEST_INPUT_INVALID", "Invalid request history query.", 1)
	}
	err := s.transact(ctx, true, func(r records) error {
		rows, err := readRecipientHistoryKeys(r, q, now)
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

type requestHistoryKey struct {
	before  RequestHistoryBefore
	preview []byte
	replies uint64
}

func readRecipientHistoryKeys(r records, q RecipientHistoryQuery, now uint64) ([]requestHistoryKey, error) {
	index := "request_history_recipient"
	scope := "a.recipient_identity_id=?1 AND ?2 IS NULL"
	if q.RoomID != nil {
		index = "request_history_recipient_room"
		scope = "a.recipient_identity_id=?1 AND a.room_id=?2"
	}
	before := "?3 IS NULL AND ?4 IS NULL"
	var timestamp *uint64
	var id *core.RequestID
	if q.Before != nil {
		before = "(a.prepared_at_ms,a.request_id)<(?3,?4)"
		timestamp, id = &q.Before.PreparedAtMs, &q.Before.RequestID
	}
	rows, err := r.query(`SELECT a.prepared_at_ms,a.request_id,
		CASE WHEN a.message_expires_at_ms>?5 THEN substr(CAST(a.message_text AS BLOB),1,?7) END,
		(SELECT COUNT(*) FROM request_attempts AS reply INDEXED BY request_thread_root
			WHERE reply.thread_root_request_id=a.request_id AND reply.retention_expires_at_ms>?5)
		FROM request_attempts AS a INDEXED BY `+index+`
		WHERE `+scope+` AND (`+before+`) AND a.retention_expires_at_ms>?5
		ORDER BY a.prepared_at_ms DESC,a.request_id DESC LIMIT ?6`,
		q.RecipientID, q.RoomID, timestamp, id, now, q.Limit+1, historyPreviewBytes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []requestHistoryKey
	for rows.Next() {
		var key requestHistoryKey
		if err := rows.Scan(&key.before.PreparedAtMs, &key.before.RequestID, &key.preview, &key.replies); err != nil {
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
	if item.Summary.Mode == string(core.RequestDeliveryPassthrough) {
		item.Passthrough, err = readHistoryPassthrough(d.r, id, d.now)
	}
	return item, err
}

func requestHistoryPreview(data []byte) (string, error) {
	end := 0
	for at, count := 0, 0; at < len(data); count++ {
		if len(data) == historyPreviewBytes && !utf8.FullRune(data[at:]) {
			break
		}
		r, size := utf8.DecodeRune(data[at:])
		if r == utf8.RuneError && size == 1 {
			return "", errRequestHistoryEvidence
		}
		at += size
		if count < historyPreviewScalars {
			end = at
		}
	}
	return string(data[:end]), nil
}
