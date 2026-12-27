package colabstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Recorded returns only a publication for the caller's exact writer and page.
func (s *Store) Recorded(ctx context.Context, space, page, epoch, writer, operation string) (*Outcome, error) {
	if !colabmodel.ValidGeneratedID(operation) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var digest []byte
	err = tx.QueryRowContext(ctx, "SELECT digest FROM owner_operations WHERE id=?", operation).Scan(&digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := lookup(ctx, tx, JobKey{operation, b64(digest), space, page, epoch, writer})
	if err != nil {
		return nil, err
	}
	var out Outcome
	if json.Unmarshal(data, &out) != nil {
		return nil, ErrInvalid
	}
	return &out, nil
}
