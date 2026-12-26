package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// CaptureBatchSpan is one recorded turn and when it was the current one.
type CaptureBatchSpan struct {
	ID        string
	CreatedMs uint64
	ClosedMs  *uint64
}

// CaptureBatchSpans are the identity's recorded turns that were current at
// some moment from since on, oldest first (#8040, #9489). It only reads.
func (s *Storage) CaptureBatchSpans(ctx context.Context, id core.IdentityID, since uint64) ([]CaptureBatchSpan, error) {
	var spans []CaptureBatchSpan
	err := s.transact(ctx, true, func(r records) (err error) {
		spans, err = scanRows(r, `SELECT id,created_ms,closed_ms FROM capture_batches
			WHERE identity_id=?1 AND (closed_ms IS NULL OR closed_ms>=?2) ORDER BY created_ms,rowid`,
			func(row scanner) (CaptureBatchSpan, error) {
				var span CaptureBatchSpan
				err := row.Scan(&span.ID, &span.CreatedMs, &span.ClosedMs)
				return span, err
			}, id, since)
		return err
	})
	return spans, err
}
