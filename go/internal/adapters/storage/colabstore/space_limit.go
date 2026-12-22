package colabstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const (
	// maxPages is how many pages a space holds. Archived pages count and
	// deleted ones do not.
	maxPages = 1000
	// maxKnownPages bounds what one list reads. A deleted page keeps its row,
	// so that its short link never names another page. Reading allows more than
	// maxPages, because earlier versions let a space pass that limit.
	maxKnownPages = 4000
)

// capacityError is a capacity refusal whose whole text a person may read.
type capacityError string

func (e capacityError) Error() string        { return string(e) }
func (e capacityError) Is(target error) bool { return target == ErrCapacity }

// Both refuse new pages before anything is written. Deleting pages makes room
// for the first only.
const (
	ErrSpaceFull   = capacityError("This space is full: it holds at most 1,000 pages, archived ones included. Nothing was created. Delete pages you no longer need, then try again.")
	ErrSpaceUsedUp = capacityError("This space can take no new pages: 4,000 have been made in it, deleted ones included. Nothing was created, and deleting pages makes no room. Its pages keep working: add to one of them instead.")
)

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
	known, err := pageIDs(ctx, tx)
	if errors.Is(err, ErrCapacity) {
		return ErrSpaceUsedUp
	}
	if err != nil {
		return err
	}
	deleted := deletedPages(log)
	live := 0
	for _, id := range known {
		if !deleted[id] {
			live++
		}
	}
	// At both limits deleting pages would not help, so this one answers first.
	if len(known)+count > maxKnownPages {
		return ErrSpaceUsedUp
	}
	if live+count > maxPages {
		return ErrSpaceFull
	}
	return nil
}

// pageIDs lists every page the space has had, in order.
func pageIDs(ctx context.Context, tx *sql.Tx) ([]string, error) {
	ids, err := catalogNames(ctx, tx, "SELECT page FROM pages ORDER BY page LIMIT ?", maxKnownPages+1)
	if err == nil && len(ids) > maxKnownPages {
		return nil, ErrCapacity
	}
	return ids, err
}

// deletedPages reads deletions from the verified log, never from local rows.
func deletedPages(log *colabmodel.VerifiedLog) map[string]bool {
	deleted := map[string]bool{}
	if log == nil {
		return deleted
	}
	for _, d := range log.Deletions() {
		deleted[d.PageID] = true
	}
	return deleted
}
