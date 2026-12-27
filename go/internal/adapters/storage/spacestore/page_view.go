package colabstore

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A page view is this machine's sealed copy of a page as it was last decoded,
// one row per page. It is derived: the signed history stays the only source,
// and a row that is missing or was sealed under another name does not open. The
// schema's triggers delete it in the transaction that drops any of the history
// it was made from, changes the page's epoch or deletes the page, so it never
// outlives the text it shows.

// The table is optional and no schema step: a build that does not know it opens
// the space as before, and the triggers work in that build too. A space without
// it has no views, so its pages are decoded.
//
//go:embed page_view.sql
var pageViewSQL string

// addPageViews creates the table and its triggers together or not at all.
func addPageViews(ctx context.Context, db *sql.DB) error { return addOptional(ctx, db, pageViewSQL) }

// addOptional creates derived objects that other builds can ignore.
func addOptional(ctx context.Context, db *sql.DB, objects string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, objects); err != nil {
		return err
	}
	return tx.Commit()
}

// maxPageView keeps an extreme page from being copied on every cold read.
const maxPageView = 8 << 20

func viewContext(a *colabmodel.Authority, name string) colabmodel.PageViewContext {
	return colabmodel.PageViewContext{Space: a.Space, Page: a.Page, Epoch: a.Policy.Epoch, Name: name}
}

// PageView opens the view stored for this snapshot's page under this name, or
// returns nil.
func (s *Store) PageView(ctx context.Context, p *PageSnapshot, name string) ([]byte, error) {
	var sealed []byte
	err := s.db.QueryRowContext(ctx, "SELECT sealed FROM page_views WHERE page=?", p.Authority.Page).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	body, err := colabmodel.OpenPageView(viewContext(p.Authority, name), p.Secret, sealed)
	if err != nil {
		return nil, nil // A copy of something else, or a damaged one, is a missing one.
	}
	return body, nil
}

// RecordPageView stores a view of this snapshot. A page that moved meanwhile
// keeps no view: the text it was made from may already have been purged.
func (s *Store) RecordPageView(ctx context.Context, key *Keyring, p *PageSnapshot, name string, body []byte) error {
	a := p.Authority
	if p.Frozen || len(body) > maxPageView {
		return nil
	}
	sealed, err := colabmodel.SealPageView(viewContext(a, name), p.Secret, body)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now, err := readLog(ctx, tx, key, a.Page)
	if err != nil {
		return err
	}
	if now.Policy.Deleted || now.Policy.Epoch != a.Policy.Epoch {
		return nil
	}
	if due, err := keyDue(ctx, tx, a.Page); err != nil || due {
		return err // it is made again under the new key
	}
	revision, err := listedRevision(ctx, tx, now)
	if err != nil || revision != p.Revision {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO page_views(page,sealed) VALUES (?,?)
 ON CONFLICT(page) DO UPDATE SET sealed=excluded.sealed`, a.Page, sealed); err != nil {
		return err
	}
	return tx.Commit()
}
