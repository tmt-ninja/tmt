package colabstore

import (
	"context"
	"database/sql"
)

// HistoryKept reports whether the page or a pin requires retaining history.
// The caller checks who wrote and signed the content.
func (s *Store) HistoryKept(ctx context.Context, p *PageSnapshot) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	return historyKept(ctx, tx, p)
}

func historyKept(ctx context.Context, tx *sql.Tx, p *PageSnapshot) (bool, error) {
	policy := p.Authority.Policy
	if p.Frozen || !policy.Writable() || policy.Epoch != 1 || len(p.Baseline) > 0 {
		return true, nil
	}
	var pinned bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM checkpoints WHERE page=? AND namespace='content' AND pinned=1 AND payload IS NOT NULL)", p.Authority.Page).Scan(&pinned)
	return pinned, err
}

// fenceCollection rechecks eligibility inside the write transaction. Even a
// share that leaves the page eligible invalidates a prepared collection.
func fenceCollection(ctx context.Context, tx *sql.Tx, current, base *PageSnapshot) error {
	kept, err := historyKept(ctx, tx, current)
	if err != nil {
		return err
	}
	if kept || current.Authority.PublicationHead() != base.Authority.PublicationHead() || current.Authority.Policy.Epoch != base.Authority.Policy.Epoch {
		return ErrConflict
	}
	return nil
}

// MarkCleaned records when an automatic pass last compacted the page.
func (s *Store) MarkCleaned(ctx context.Context, page string, at int64) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO page_auto_cleaned VALUES (?,?) ON CONFLICT(page) DO UPDATE SET at_ms=excluded.at_ms", page, at)
	return err
}
