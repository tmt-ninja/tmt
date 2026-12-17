package storage

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// OpenCaptureBatch is the identity's open input batch, the inputBatchId its
// current turn's timeline entries carry (#8040); nil when no turn is open.
// It only reads.
func (s *Storage) OpenCaptureBatch(ctx context.Context, id core.IdentityID) (*string, error) {
	var batch *string
	err := s.transact(ctx, true, func(r records) error {
		var value string
		err := r.one(`SELECT id FROM capture_batches WHERE identity_id=? AND closed_ms IS NULL`, string(id)).Scan(&value)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err == nil {
			batch = &value
		}
		return err
	})
	return batch, err
}
