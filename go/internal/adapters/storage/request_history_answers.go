package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type RequestAnswerItem struct {
	RequestID        core.RequestID
	Originator       core.Originator
	Recipient        *core.IdentityID
	Kind             core.RequestKind
	AtMs             uint64
	Turn             bool
	Revision         uint64
	Acknowledged     bool
	ResponseSequence *uint64
}

type RequestAnswersPage struct {
	Items      []RequestAnswerItem
	NextBefore *RequestHistoryBefore
}

// ReadRequestAnswers pages submitted finals and captured turns without loading their text.
func (s *Storage) ReadRequestAnswers(ctx context.Context, originator core.IdentityID, before *RequestHistoryBefore, limit, now uint64) (RequestAnswersPage, error) {
	if !canonicalBindingID(string(originator)) || !safeTime(now) || limit == 0 || limit > RequestHistoryMaxLimit ||
		before != nil && (!safeTime(before.AtMs) || before.RequestID == "") {
		return RequestAnswersPage{}, requestFailure("REQUEST_INPUT_INVALID", "Invalid request answers query.", 1)
	}

	var page RequestAnswersPage
	err := s.transact(ctx, true, func(r records) error {
		items, err := readRequestAnswerRows(r, originator, before, limit, now)
		if err != nil {
			return err
		}
		if uint64(len(items)) > limit {
			items = items[:limit]
			last := items[len(items)-1]
			page.NextBefore = &RequestHistoryBefore{AtMs: last.AtMs, RequestID: last.RequestID}
		}
		page.Items = items
		return nil
	})
	return page, err
}

func readRequestAnswerRows(r records, originator core.IdentityID, before *RequestHistoryBefore, limit, now uint64) ([]RequestAnswerItem, error) {
	var timestamp *uint64
	var id *core.RequestID
	finalCursor, turnCursor := "?2 IS NULL AND ?3 IS NULL", "?2 IS NULL AND ?3 IS NULL"
	if before != nil {
		timestamp, id = &before.AtMs, &before.RequestID
		finalCursor = "(a.response_submitted_at_ms,a.request_id)<(?2,?3)"
		turnCursor = "(p.settled_at_ms,p.request_id)<(?2,?3)"
	}
	const columns = `a.request_id,a.request_kind,a.originator_kind,a.originator_identity_id,
		a.recipient_identity_id,a.attention_revision,
		a.attention_revision<=MAX(a.attention_acknowledged_revision,
			COALESCE((SELECT acknowledged_through FROM request_attention_identities WHERE identity_id=?1),0))`
	rows, err := r.query(`SELECT * FROM (
		SELECT `+columns+`,a.response_submitted_at_ms AS answered_at_ms,0,NULL
		FROM request_attempts AS a INDEXED BY request_history_originator_results
		WHERE a.originator_identity_id=?1 AND a.response_submitted_at_ms IS NOT NULL
			AND a.retention_expires_at_ms>?5 AND (`+finalCursor+`)
		ORDER BY a.response_submitted_at_ms DESC,a.request_id DESC LIMIT ?4)
		UNION ALL SELECT * FROM (
		SELECT `+columns+`,p.settled_at_ms AS answered_at_ms,1,p.answer_response
		FROM request_passthrough AS p INDEXED BY request_passthrough_answered
		JOIN request_attempts AS a ON a.request_id=p.request_id
		WHERE p.state='answered' AND a.originator_identity_id=?1 AND a.response_submitted_at_ms IS NULL
			AND a.retention_expires_at_ms>?5 AND (`+turnCursor+`)
		ORDER BY p.settled_at_ms DESC,p.request_id DESC LIMIT ?4)
		ORDER BY answered_at_ms DESC,request_id DESC LIMIT ?4`,
		originator, timestamp, id, limit+1, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]RequestAnswerItem, 0)
	for rows.Next() {
		var item RequestAnswerItem
		if err := rows.Scan(&item.RequestID, &item.Kind, &item.Originator.Kind, &item.Originator.IdentityID,
			&item.Recipient, &item.Revision, &item.Acknowledged, &item.AtMs, &item.Turn, &item.ResponseSequence); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
