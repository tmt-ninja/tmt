package pagestore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
)

// A row stands for a page of a share service that whoever shares it takes back.
const frozenSchema = `
CREATE TABLE IF NOT EXISTS frozen(page TEXT PRIMARY KEY, revision INTEGER NOT NULL) STRICT, WITHOUT ROWID;`

func (s *Store) Standing(ctx context.Context, page string) (at colabpage.Standing, err error) {
	if !s.addresses.Load() {
		return at, colabpage.ErrDenied
	}
	err = s.alone(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS(SELECT 1 FROM frozen WHERE page=?1) THEN 'frozen' WHEN EXISTS(SELECT 1 FROM pages WHERE page=?1) THEN 'live'
			WHEN EXISTS(SELECT 1 FROM gone WHERE page=?1) THEN 'retired' ELSE 'none' END, coalesce((SELECT revision FROM pages WHERE page=?1),0)`, page).Scan(&at.State, &at.Revision)
	})
	return at, err
}

// Freeze stops every change by a guest. See pageowner.Beside.
func (s *Store) Freeze(ctx context.Context, page string) (revision uint64, err error) {
	if !s.addresses.Load() {
		return 0, colabpage.ErrDenied
	}
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO frozen SELECT page,revision FROM pages WHERE page=? ON CONFLICT DO NOTHING", page); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, "SELECT revision FROM frozen WHERE page=?", page).Scan(&revision)
		if errors.Is(err, sql.ErrNoRows) {
			return colabpage.ErrNoPage
		}
		return err
	})
	return revision, err
}

// thawed refuses a guest who may change the page, but for its being frozen.
// Every other refusal is left to may.
func (s *Store) thawed(ctx context.Context, tx *sql.Tx, page, address string) error {
	if address == "" || !s.addresses.Load() {
		return nil
	}
	var frozen bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM frozen f JOIN addresses a ON a.page=f.page WHERE f.page=? AND a.id=? AND a.edit=1 AND a.ended IS NULL)", page, address).Scan(&frozen)
	if err == nil && frozen {
		err = colabpage.ErrFrozen
	}
	return err
}
