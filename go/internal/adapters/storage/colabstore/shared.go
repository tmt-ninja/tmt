package colabstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// The space of a share service has addresses that let other people in, which
// earlier releases do not know. Its format number is this much higher, so they
// refuse it and say that a newer Colab saved it.
const sharedFormat = 1000

var (
	// ErrShared reports the space of a share service, which only that opens.
	ErrShared = errors.New("this folder belongs to a Colab share service")
	// ErrNotShared reports a space that a share service must leave alone.
	ErrNotShared = errors.New("this folder holds a Colab that is not a share service; name another one")
)

func formatNumber(ctx context.Context, reader rowReader) (version uint32, shared bool, err error) {
	err = reader.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	return version % sharedFormat, version >= sharedFormat, err
}

func setFormat(ctx context.Context, tx *sql.Tx, version uint32, shared bool) error {
	if shared {
		version += sharedFormat
	}
	_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", version))
	return err
}

// OpenShared is Open for the space of a share service. A new space has the mark
// before anything else, and one that others made never gets it.
func OpenShared(ctx context.Context, root string) (*Store, error) {
	return open(ctx, root, nil, true)
}

// admitShared keeps each kind of space to those who know it.
func admitShared(ctx context.Context, db *sql.DB, shared bool) error {
	if shared {
		// SQLite writes no file outside the folder.
		if _, err := db.ExecContext(ctx, "PRAGMA temp_store=MEMORY"); err != nil {
			return err
		}
	}
	version, marked, err := formatNumber(ctx, db)
	switch {
	case err != nil || marked == shared:
		return err
	case marked:
		return ErrShared
	case version != 0:
		return ErrNotShared
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = setFormat(ctx, tx, 0, true); err != nil {
		return err
	}
	return tx.Commit()
}

// PageDeleted reports whether the space had this page and deleted it.
func (s *Store) PageDeleted(ctx context.Context, key *Keyring, page string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	log, err := readMembership(ctx, tx, key)
	if err != nil {
		return false, err
	}
	a, err := log.Fold(page)
	return err == nil && a.Policy.Deleted, err
}
