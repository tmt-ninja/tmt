package storage

import (
	"context"
	"errors"
	"math"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.RecentResponseReader = (*Storage)(nil)

var errInvalidRecentResponseQuery = errors.New("invalid recent response query")
var errRecentResponseText = errors.New("invalid UTF-8 in stored recent response evidence")

const recentResponsePageLimit = 50

// ReadRecentResponses follows native storage/responses.rs. Read items,
// coverage and the remembered driver against a single deferred snapshot.
func (s *Storage) ReadRecentResponses(ctx context.Context, q core.RecentResponseQuery) (core.RecentResponsePage, error) {
	if !canonicalBindingID(string(q.IdentityID)) || q.Limit < 1 || q.Limit > recentResponsePageLimit ||
		!core.ValidJSSafeInteger(q.NowMs) || (q.Before != nil && !core.ValidJSSafeInteger(*q.Before)) {
		return core.RecentResponsePage{}, errInvalidRecentResponseQuery
	}
	upper := int64(math.MaxInt64)
	if q.Before != nil {
		upper = int64(*q.Before)
	}
	var page core.RecentResponsePage
	err := s.transact(ctx, true, func(r records) error {
		items, err := scanRows(r, "SELECT "+recentResponseColumns+`
			FROM recent_responses r JOIN identities i ON i.id=r.identity_id AND i.retired_at_ms IS NULL
			WHERE r.identity_id=?1 AND r.ordinary_dropped=0 AND r.expires_ms>?2 AND r.sequence<?3
			ORDER BY r.sequence DESC LIMIT ?4`, scanRecentResponse, q.IdentityID, q.NowMs, upper, q.Limit+1)
		if err != nil {
			return err
		}
		if uint64(len(items)) > q.Limit {
			items = items[:q.Limit]
			page.NextBefore = new(items[len(items)-1].Sequence)
		}
		page.Items = items
		if err := r.one(`SELECT MAX(v) FROM (
			SELECT dropped_through_ms v FROM recent_response_floor WHERE identity_id=?1
			UNION ALL SELECT MAX(ended_ms) FROM recent_responses WHERE identity_id=?1 AND ordinary_dropped=0 AND expires_ms<=?2)`,
			q.IdentityID, q.NowMs).Scan(&page.DroppedThroughMs); err != nil {
			return err
		}
		page.RememberedDriver, err = readRecentRememberedDriver(r, q.IdentityID)
		return err
	})
	if err != nil {
		return core.RecentResponsePage{}, err
	}
	return page, nil
}

const recentResponseColumns = `r.sequence,r.text,r.ended_ms,r.provider,r.truncated,r.session_id,r.original_bytes,
			(SELECT p.request_id FROM request_passthrough p INDEXED BY request_passthrough_response
			 JOIN request_attempts a ON a.request_id=p.request_id AND a.retention_expires_at_ms>?2
			 WHERE p.answer_response=r.sequence ORDER BY p.delivered_at_ms,p.request_id LIMIT 1),
			(SELECT e.batch_id FROM capture_entries e WHERE e.kind='final' AND e.response_sequence=r.sequence)`

func readRecentRememberedDriver(r records, id core.IdentityID) (*core.DriverName, error) {
	var driver *core.DriverName
	err := r.one("SELECT remembered_harness FROM identity_session_preferences WHERE identity_id=?", id).Scan(&driver)
	if isNoRows(err) {
		return nil, nil
	}
	if err == nil && !validRecentText(driver) {
		return nil, errRecentResponseText
	}
	return driver, err
}

func scanRecentResponse(row scanner) (core.RecentResponseItem, error) {
	var item core.RecentResponseItem
	err := row.Scan(&item.Sequence, &item.Text, &item.EndedMs, &item.Provider, &item.Truncated, &item.SessionID,
		&item.OriginalBytes, &item.RequestID, &item.InputBatchID)
	if err == nil && (!utf8.ValidString(item.Text) || !utf8.ValidString(item.Provider) ||
		!validRecentText(item.SessionID) || !validRecentText(item.RequestID) || !validRecentText(item.InputBatchID)) {
		err = errRecentResponseText
	}
	return item, err
}

func validRecentText[T ~string](value *T) bool {
	return value == nil || utf8.ValidString(string(*value))
}
