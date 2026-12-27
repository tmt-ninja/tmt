package colabstore

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
)

// Moment is a database as it was at one time, to copy while it is written.
type Moment = sqliteopen.Moment

// Hold keeps the store as it is now, to copy it while others go on writing.
func (s *Store) Hold(ctx context.Context) (*Moment, error) {
	return sqliteopen.Hold(ctx, s.path)
}

// HoldFile is Hold for a store that another process has open.
func HoldFile(ctx context.Context, path string) (*Moment, error) {
	return sqliteopen.Hold(ctx, path)
}
