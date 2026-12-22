package colabstore

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A page display is this machine's sealed copy of what the page list shows for
// one page, so that a list after a start opens no page. It follows every rule
// of a page view: derived, optional, no schema step, sealed with the page's
// epoch secret, and deleted by triggers with the text it was made from. It is
// named by its maker's format and the page's exact listed revision, so a row
// of any other revision does not open.
//
//go:embed page_display.sql
var pageDisplaySQL string

// maxPageDisplay keeps one extreme page from making every list slow.
const maxPageDisplay = 64 << 10

// One call to KeepDisplays writes at most this many rows and starts no further
// row after this time. The rest are kept by the next lists.
const (
	displayBatch     = 256
	displayBatchTime = 100 * time.Millisecond
)

// PageDisplay is one page's display at the revision the list names.
type PageDisplay struct {
	Page, Revision string
	Body           []byte
}

func displayName(format, revision string) string { return "display " + format + " " + revision }

// CatalogWithDisplays also opens the stored displays of the pages that wanted
// picks. The store has one connection: with two reads, whatever a start runs in
// the background would come between them and make the first list wait for it.
func (s *Store) CatalogWithDisplays(ctx context.Context, key *Keyring, format string, wanted func(*Catalog) []CatalogPage) (*Catalog, map[string][]byte, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	c, err := catalogIn(ctx, tx, key)
	if err != nil {
		return nil, nil, err
	}
	return c, displays(ctx, tx, key, format, wanted(c)), nil
}

// Displays opens the stored displays of these pages. A row that is missing,
// damaged or of another revision, epoch or format is left out, and so is every
// row that a failing store does not return.
func (s *Store) Displays(ctx context.Context, key *Keyring, format string, pages []CatalogPage) map[string][]byte {
	return displays(ctx, s.db, key, format, pages)
}

func displays(ctx context.Context, from interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, key *Keyring, format string, pages []CatalogPage) map[string][]byte {
	wanted := make(map[string]CatalogPage, len(pages))
	ids := make([]string, 0, len(pages))
	for _, p := range pages {
		if p.Revision != "" {
			wanted[p.ID] = p
			ids = append(ids, p.ID)
		}
	}
	found := map[string][]byte{}
	if len(ids) == 0 {
		return found
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return found
	}
	rows, err := from.QueryContext(ctx, `SELECT d.page,d.sealed,e.secret FROM page_displays d
JOIN pages p ON p.page=d.page
JOIN epoch_secrets e ON e.page=p.page AND e.epoch=substr('00000000000000000000'||p.epoch,-20)
WHERE d.page IN (SELECT value FROM json_each(?))`, string(list))
	if err != nil {
		return found
	}
	defer rows.Close()
	for rows.Next() {
		var page string
		var sealed, secret []byte
		if rows.Scan(&page, &sealed, &secret) != nil || len(secret) != 32 {
			continue
		}
		epoch, err := strconv.ParseUint(wanted[page].Epoch, 10, 64)
		if err != nil {
			continue
		}
		at := colabmodel.PageViewContext{Space: key.space, Page: page, Epoch: epoch, Name: displayName(format, wanted[page].Revision)}
		if body, err := colabmodel.OpenPageView(at, [32]byte(secret), sealed); err == nil {
			found[page] = body
		}
	}
	return found
}

// KeepDisplays stores displays in one transaction, which checks each page, its
// epoch and its exact revision first: a page that moved since stores nothing.
// It returns the pages that need no further attempt at their revision.
func (s *Store) KeepDisplays(ctx context.Context, key *Keyring, format string, displays []PageDisplay) ([]string, error) {
	if len(displays) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	log, err := readMembership(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	var settled []string
	for _, d := range displays[:min(len(displays), displayBatch)] {
		if time.Since(start) > displayBatchTime {
			break
		}
		if len(d.Body) > maxPageDisplay {
			settled = append(settled, d.Page)
			continue
		}
		a, err := log.Fold(d.Page)
		if err != nil {
			return nil, err
		}
		if a.Policy.Deleted {
			continue
		}
		revision, err := listedRevision(ctx, tx, a)
		if err != nil {
			return nil, err
		}
		if revision == "" || revision != d.Revision {
			continue
		}
		var secret []byte
		if err = tx.QueryRowContext(ctx, "SELECT secret FROM epoch_secrets WHERE page=? AND epoch=?", d.Page, sequence(a.Policy.Epoch)).Scan(&secret); err != nil {
			return nil, err
		}
		if len(secret) != 32 {
			return nil, ErrInvalid
		}
		sealed, err := colabmodel.SealPageView(viewContext(a, displayName(format, revision)), [32]byte(secret), d.Body)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO page_displays(page,sealed) VALUES (?,?)
 ON CONFLICT(page) DO UPDATE SET sealed=excluded.sealed`, d.Page, sealed); err != nil {
			return nil, err
		}
		settled = append(settled, d.Page)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return settled, nil
}
