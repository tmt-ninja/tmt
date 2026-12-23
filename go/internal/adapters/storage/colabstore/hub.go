package colabstore

import (
	"context"
	"database/sql"
	"fmt"
)

// A hub lets another person in, by grants that earlier releases do not know.
// Its format number is this much higher, so they refuse the whole space and say
// that a newer Colab saved it. A mark in the page store would not do: a release
// that cannot open that one goes on with this store alone.
const hubFormat = 1000

func formatNumber(ctx context.Context, reader rowReader) (version uint32, hub bool, err error) {
	err = reader.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	return version % hubFormat, version >= hubFormat, err
}

func setFormat(ctx context.Context, tx *sql.Tx, version uint32, hub bool) error {
	if hub {
		version += hubFormat
	}
	_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", version))
	return err
}

// MarkHub keeps earlier releases out of the space, or lets them in again once
// it has no grants.
func (s *Store) MarkHub(ctx context.Context, hub bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	version, marked, err := formatNumber(ctx, tx)
	if err != nil || marked == hub {
		return err
	}
	if err = setFormat(ctx, tx, version, hub); err != nil {
		return err
	}
	return tx.Commit()
}

// Hub reports whether the space has been a hub.
func (s *Store) Hub(ctx context.Context) (bool, error) {
	_, hub, err := formatNumber(ctx, s.db)
	return hub, err
}
