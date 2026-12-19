package colabstore

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"log"
)

// A page keeps a row for every update it ever had, so that a retry or an old
// position is still recognized. These optional objects let everyday work pass
// the covered rows by: two indexes, and a counter row for each page that
// triggers keep. Like page_views they are no schema step. A build that does not
// know them keeps them right, because SQLite maintains indexes and runs
// triggers for it too.
//
//go:embed page_usage.sql
var pageUsageSQL string

// pageUsage is what a page's limits count, apart from its baselines and cloud
// publications, which are few.
type pageUsage struct {
	receipts, receiptBytes, checkpointBytes, operations, operationBytes int64
}

func (u *pageUsage) fields() []any {
	return []any{&u.receipts, &u.receiptBytes, &u.checkpointBytes, &u.operations, &u.operationBytes}
}

// usage reads a page's counters. The first time in this process, and whenever
// there are none, it counts the rows themselves.
func (s *Store) usage(ctx context.Context, tx *sql.Tx, page string) (pageUsage, error) {
	if by, counted := s.counted.Load(page); counted && by == (*sql.Tx)(nil) {
		if u, err := storedUsage(ctx, tx, page); err == nil {
			return u, nil
		}
	}
	return s.recount(ctx, tx, page)
}

// recount counts a page's rows and corrects its counters. The count is the
// answer, so counters that are wrong, or cannot be kept, refuse no write.
// They are relied on only after a count in a later transaction found them
// right, because a correction can be rolled back with the one that made it.
func (s *Store) recount(ctx context.Context, tx *sql.Tx, page string) (pageUsage, error) {
	var u pageUsage
	if err := tx.QueryRowContext(ctx, `SELECT r.n,r.bytes,c.bytes,o.n,o.bytes FROM
		(SELECT count(*) n,coalesce(sum(length(payload)),0) bytes FROM receipts WHERE page=?1) r,
		(SELECT coalesce(sum(length(payload)),0) bytes FROM checkpoints WHERE page=?1) c,
		(SELECT count(*) n,coalesce(sum(length(outcome)+length(digest)+length(CAST(id AS BLOB))+
			length(CAST(publication_kind AS BLOB))+length(CAST(space AS BLOB))+length(CAST(page AS BLOB))+
			length(CAST(original_epoch AS BLOB))+length(CAST(original_stream AS BLOB))),0) bytes
			FROM owner_operations WHERE page=?1 AND publication_kind IS NOT NULL) o`, page).Scan(u.fields()...); err != nil {
		return pageUsage{}, err
	}
	stored, err := storedUsage(ctx, tx, page)
	if err == nil && stored == u {
		if by, _ := s.counted.Load(page); by != tx {
			s.counted.Store(page, (*sql.Tx)(nil))
		}
		return u, nil
	}
	s.counted.Store(page, tx)
	if err == nil {
		log.Printf("colab: corrected a page's counters from %+v to %+v", stored, u)
	}
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		_, _ = tx.ExecContext(ctx, "INSERT OR REPLACE INTO page_usage VALUES(?,?,?,?,?,?)",
			page, u.receipts, u.receiptBytes, u.checkpointBytes, u.operations, u.operationBytes)
	}
	return u, nil
}

func storedUsage(ctx context.Context, tx *sql.Tx, page string) (u pageUsage, err error) {
	err = tx.QueryRowContext(ctx, "SELECT receipts,receipt_bytes,checkpoint_bytes,operations,operation_bytes FROM page_usage WHERE page=?", page).Scan(u.fields()...)
	return u, err
}

// Recount checks a page's counters against its rows while nobody waits.
func (s *Store) Recount(ctx context.Context, page string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = s.recount(ctx, tx, page); err != nil {
		return err
	}
	return tx.Commit()
}
