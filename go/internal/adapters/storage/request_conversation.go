package storage

import (
	"context"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type ConversationPosition struct {
	Viewer, Member, Retained uint64
}

type ConversationHistoryQuery struct {
	Viewer, Member core.IdentityID
	Before         *RequestHistoryBefore
	Limit          uint64
	Since          *ConversationPosition // nil for an absent or foreign position
}

type ConversationHistoryItem struct {
	RequestHistoryItem
	Position  ConversationPosition
	KeepReply string
}

type ConversationHistoryPage struct {
	Member       string
	Items        []ConversationHistoryItem
	NextBefore   *RequestHistoryBefore
	Position     ConversationPosition
	ChangedSince *HistoryChangeCount
}

// ReadConversationHistory observes the two private directions, their change
// positions, and the member's current existence in one deferred transaction.
func (s *Storage) ReadConversationHistory(ctx context.Context, q ConversationHistoryQuery, now uint64) (ConversationHistoryPage, error) {
	page := ConversationHistoryPage{Items: make([]ConversationHistoryItem, 0)}
	if !safeTime(now) || !canonicalBindingID(string(q.Viewer)) || !canonicalBindingID(string(q.Member)) ||
		q.Viewer == q.Member || q.Limit == 0 || q.Limit > RequestHistoryMaxLimit ||
		q.Before != nil && (!safeTime(q.Before.AtMs) || q.Before.RequestID == "") {
		return page, requestFailure("REQUEST_INPUT_INVALID", "Invalid conversation query.", 1)
	}
	err := s.transact(ctx, true, func(r records) error {
		member, retired, err := r.Identities().FindHistoricalIdentity(q.Member)
		if err != nil {
			return err
		}
		switch {
		case member == nil:
			page.Member = "unknown"
			return nil
		case retired:
			page.Member = "retired"
			return nil
		}
		page.Member = "active"
		page.Position, page.ChangedSince, err = readConversationPosition(r, q, now)
		if err != nil {
			return err
		}
		rows, err := readConversationKeys(r, q, now)
		if err != nil || len(rows) == 0 {
			return err
		}
		if uint64(len(rows)) > q.Limit {
			rows = rows[:q.Limit]
			page.NextBefore = &rows[len(rows)-1].before
		}
		calendar, err := readDigestCalendar(r.one(digestCalendarSelection))
		if err != nil {
			return err
		}
		projection := deliveryProjector{r: r, now: now, calendar: calendar}
		for _, row := range rows {
			item, err := readRequestHistoryItem(&projection, row.requestHistoryKey)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, ConversationHistoryItem{
				RequestHistoryItem: item, Position: row.position, KeepReply: row.keepReply,
			})
		}
		return nil
	})
	return page, err
}

const conversationToMember = "a.room_id IS NULL AND a.recipient_identity_id=?2 AND a.originator_identity_id=?1"
const conversationFromMember = "a.room_id IS NULL AND a.recipient_identity_id=?1 AND a.originator_identity_id=?2"

const conversationSides = "CASE WHEN a.originator_identity_id=?1 THEN a.attention_revision ELSE a.recipient_attention_revision END AS viewer_side, " +
	"CASE WHEN a.originator_identity_id=?1 THEN a.recipient_attention_revision ELSE a.attention_revision END AS member_side"

func readConversationPosition(r records, q ConversationHistoryQuery, now uint64) (ConversationPosition, *HistoryChangeCount, error) {
	var pos ConversationPosition
	err := r.one("SELECT COALESCE((SELECT latest_revision FROM request_attention_identities WHERE identity_id=?1),0),"+
		"COALESCE((SELECT latest_revision FROM request_attention_identities WHERE identity_id=?2),0)", q.Viewer, q.Member).Scan(&pos.Viewer, &pos.Member)
	if err != nil {
		return pos, nil, err
	}
	current := q.Since
	if current == nil {
		current = &ConversationPosition{Viewer: math.MaxInt64, Member: math.MaxInt64}
	}
	var atSince, changed uint64
	query := "SELECT COUNT(*)," +
		"COALESCE(SUM(recipient_attention_revision<=CASE WHEN originator_identity_id=?1 THEN ?4 ELSE ?3 END),0)," +
		"COALESCE(SUM(viewer_side>?3 OR member_side>?4),0) FROM (" +
		"SELECT a.recipient_attention_revision,a.originator_identity_id," + conversationSides +
		" FROM request_attempts a INDEXED BY request_history_pair WHERE " + conversationToMember + " AND a.retention_expires_at_ms>?5" +
		" UNION ALL SELECT a.recipient_attention_revision,a.originator_identity_id," + conversationSides +
		" FROM request_attempts a INDEXED BY request_history_pair WHERE " + conversationFromMember + " AND a.retention_expires_at_ms>?5)"
	err = r.one(query, q.Viewer, q.Member, current.Viewer, current.Member, now).Scan(&pos.Retained, &atSince, &changed)
	if err != nil || q.Since == nil || current.Viewer > pos.Viewer || current.Member > pos.Member || atSince < current.Retained {
		return pos, nil, err
	}
	return pos, &HistoryChangeCount{Count: min(changed, historyChangeCountLimit), More: changed > historyChangeCountLimit}, nil
}

type conversationKey struct {
	requestHistoryKey
	position  ConversationPosition
	keepReply string
}

// keepReplyStateSQL is what became of a wish to keep the reply, "" without one.
func keepReplyStateSQL(now, floor string) string {
	return "CASE WHEN a.keep_reply=0 THEN '' WHEN a.keep_removed=1 THEN 'removed' " +
		"WHEN response.request_id IS NOT NULL OR a.kept_capture_sequence IS NOT NULL THEN 'kept' " +
		"WHEN " + keptRequestPendingSQL(now, floor) + " THEN 'pending' ELSE 'notKept' END"
}

func readConversationKeys(r records, q ConversationHistoryQuery, now uint64) ([]conversationKey, error) {
	before := "?3 IS NULL AND ?4 IS NULL"
	var timestamp *uint64
	var id *core.RequestID
	if q.Before != nil {
		before = "(a.prepared_at_ms,a.request_id)<(?3,?4)"
		timestamp, id = &q.Before.AtMs, &q.Before.RequestID
	}
	// The shared summary hydrator handles the retained row; these two index
	// ranges carry only bounded previews and per-item change and keep metadata.
	selectRow := "SELECT a.prepared_at_ms AS prepared_at_ms,a.request_id AS request_id," +
		historyPromptPrefixSQL + "," + historyReplyCountSQL + "," + historyResponsePrefixSQL + ",response.body_bytes," + conversationSides + "," +
		"CASE WHEN a.originator_identity_id IS NOT ?1 THEN '' ELSE " + keepReplyStateSQL("?5", "(?5-?8)") + " END " +
		"FROM request_attempts AS a INDEXED BY request_history_pair" + historyResponseJoinSQL + " WHERE "
	query := selectRow + conversationToMember + " AND a.retention_expires_at_ms>?5 AND (" + before + ") " +
		"UNION ALL " + selectRow + conversationFromMember + " AND a.retention_expires_at_ms>?5 AND (" + before + ") " +
		"ORDER BY prepared_at_ms DESC,request_id DESC LIMIT ?6"
	rows, err := r.query(query, q.Viewer, q.Member, timestamp, id, now, q.Limit+1, historyPreviewBytes, core.ResponseAcceptanceWindowMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []conversationKey
	for rows.Next() {
		var row conversationKey
		if err := rows.Scan(&row.before.AtMs, &row.before.RequestID, &row.preview, &row.replies, &row.response,
			&row.responseBytes, &row.position.Viewer, &row.position.Member, &row.keepReply); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
