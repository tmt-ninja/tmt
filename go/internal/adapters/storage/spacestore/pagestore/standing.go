package pagestore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// How a page of a share service stands: which request makes it, noted before the
// page is there, and its last revision once whoever shares it takes it back.
const standingSchema = `
CREATE TABLE IF NOT EXISTS standing(page TEXT PRIMARY KEY, receipt TEXT NOT NULL, frozen INTEGER) STRICT, WITHOUT ROWID;`

func (s *Store) Standing(ctx context.Context, page string) (at pagerecord.Standing, err error) {
	if !s.addresses.Load() {
		return at, pagerecord.ErrDenied
	}
	err = s.alone(ctx, func(tx *sql.Tx) error {
		at, err = standing(ctx, tx, page)
		return err
	})
	return at, err
}

func standing(ctx context.Context, tx *sql.Tx, page string) (at pagerecord.Standing, err error) {
	err = tx.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS(SELECT 1 FROM gone WHERE page=?1) THEN 'retired' WHEN EXISTS(SELECT 1 FROM standing WHERE page=?1 AND frozen IS NOT NULL) THEN 'frozen'
		WHEN EXISTS(SELECT 1 FROM pages WHERE page=?1) THEN 'live' WHEN EXISTS(SELECT 1 FROM standing WHERE page=?1) THEN 'staged' ELSE 'none' END,
		coalesce((SELECT revision FROM pages WHERE page=?1),0), coalesce((SELECT receipt FROM standing WHERE page=?1),'')`, page).Scan(&at.State, &at.Revision, &at.Receipt)
	return at, err
}

// Stage notes a page that will come. See pageowner.Beside.
func (s *Store) Stage(ctx context.Context, page, receipt string) (at pagerecord.Standing, err error) {
	if !s.addresses.Load() || receipt == "" {
		return at, pagerecord.ErrDenied
	}
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if at, err = standing(ctx, tx, page); err != nil {
			return err
		}
		if at.State == pagerecord.None {
			at = pagerecord.Standing{State: pagerecord.Staged, Receipt: receipt}
			_, err = tx.ExecContext(ctx, "INSERT INTO standing VALUES(?,?,NULL)", page, receipt)
			return err
		}
		if at.Receipt != receipt {
			return pagerecord.ErrPageTaken
		}
		return nil
	})
	return at, err
}

// Freeze stops every change by a guest. See pageowner.Beside.
func (s *Store) Freeze(ctx context.Context, page string) (revision uint64, err error) {
	if !s.addresses.Load() {
		return 0, pagerecord.ErrDenied
	}
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		// A page from before it had a state has no row, and no receipt.
		if _, err := tx.ExecContext(ctx, "INSERT INTO standing SELECT page,'',revision FROM pages WHERE page=? ON CONFLICT(page) DO UPDATE SET frozen=coalesce(frozen,excluded.frozen)", page); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, "SELECT frozen FROM standing WHERE page=? AND frozen IS NOT NULL", page).Scan(&revision)
		if errors.Is(err, sql.ErrNoRows) {
			return pagerecord.ErrNoPage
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
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM standing f JOIN addresses a ON a.page=f.page WHERE f.page=? AND f.frozen IS NOT NULL AND a.id=? AND a.edit=1 AND a.ended IS NULL)", page, address).Scan(&frozen)
	if err == nil && frozen {
		err = pagerecord.ErrFrozen
	}
	return err
}
