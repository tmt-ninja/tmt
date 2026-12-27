package colabstore

import (
	"context"
	"database/sql"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// maxPages is how many pages a space holds. Archived pages count and deleted
// ones do not. Earlier versions let a space pass it, and such a space still reads.
const maxPages = 1000

// capacityError is a capacity refusal whose whole text a person may read.
type capacityError string

func (e capacityError) Error() string        { return string(e) }
func (e capacityError) Is(target error) bool { return target == ErrCapacity }

// ErrSpaceFull refuses new pages before anything is written.
const ErrSpaceFull = capacityError("This space is full: it holds at most 1,000 pages, archived ones included. Nothing was created. Delete pages you no longer need, then try again.")

// AdmitPages refuses count more pages that the space has no room for. A
// request that makes several calls it first, so that it makes all or none.
func (s *Store) AdmitPages(ctx context.Context, key *Keyring, count int) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	log, err := readMembership(ctx, tx, key)
	if err != nil {
		return err
	}
	return admitPages(ctx, tx, log, count)
}

func admitPages(ctx context.Context, tx *sql.Tx, log *colabmodel.VerifiedLog, count int) error {
	pages, err := livePages(ctx, tx, log)
	if err == nil && len(pages)+count > maxPages {
		return ErrSpaceFull
	}
	return err
}

// livePages are the pages the signed log does not delete, in ID order. A
// deleted page keeps its row, so that its short link never names another page,
// and costs a list no more than reading its ID.
func livePages(ctx context.Context, tx *sql.Tx, log *colabmodel.VerifiedLog) ([]CatalogPage, error) {
	ids, err := catalogNames(ctx, tx, "SELECT page FROM pages ORDER BY page")
	if err != nil {
		return nil, err
	}
	var live []CatalogPage
	for i, id := range ids {
		if !colabmodel.ValidGeneratedID(id) {
			return nil, ErrInvalid
		}
		if log.Deleted(id) {
			continue
		}
		p := CatalogPage{ID: id}
		// In order, the longest start two IDs share is with a neighbour.
		for _, n := range []int{i - 1, i + 1} {
			if n >= 0 && n < len(ids) {
				p.ShortLength = max(p.ShortLength, sharedStart(id, ids[n])+1)
			}
		}
		if p.ShortLength <= shortPrefix {
			p.ShortLength = 0
		}
		live = append(live, p)
	}
	return live, nil
}

func sharedStart(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}
