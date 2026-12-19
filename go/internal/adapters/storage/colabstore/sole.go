package colabstore

import (
	"context"
	"database/sql"
)

// HistoryKept reports whether a page must keep its stored history whoever
// asks: it is not writable, public, shared by link, past its first epoch, or
// has a pinned content checkpoint. The automatic cleanup, the owner's
// discard and the recovery of a full page share this rule.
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
	if p.Frozen || !policy.Writable() || policy.Public || policy.Link || policy.Epoch != 1 || len(p.Baseline) > 0 {
		return true, nil
	}
	var pinned bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM checkpoints WHERE page=? AND namespace='content' AND pinned=1 AND payload IS NOT NULL)", p.Authority.Page).Scan(&pinned)
	return pinned, err
}

// SoleAccess reports whether no one but the owner can read the page and
// nothing depends on its stored history, so deleted content may be dropped
// for good without asking: HistoryKept does not hold it, and there is no link
// or other member. A full page shared with a member still recovers (#8124).
// The caller checks who wrote the content.
func (s *Store) SoleAccess(ctx context.Context, p *PageSnapshot) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	return soleAccess(ctx, tx, p)
}

func soleAccess(ctx context.Context, tx *sql.Tx, p *PageSnapshot) (bool, error) {
	a := p.Authority
	for _, kind := range []string{"member", "link"} {
		for _, principal := range a.PagePrincipals(kind) {
			if !principal.Revoked && (kind == "link" || principal.ID != a.Head.OwnerMember.ID) {
				return false, nil
			}
		}
	}
	kept, err := historyKept(ctx, tx, p)
	return !kept, err
}

// fenceSole repeats the check inside the transaction that drops content, so
// a share that raced with its preparation aborts it.
func fenceSole(ctx context.Context, tx *sql.Tx, current, base *PageSnapshot) error {
	sole, err := soleAccess(ctx, tx, current)
	if err != nil {
		return err
	}
	if !sole || current.Authority.PublicationHead() != base.Authority.PublicationHead() || current.Authority.Policy.Epoch != base.Authority.Policy.Epoch {
		return ErrConflict
	}
	return nil
}

// MarkCleaned records when an automatic pass last compacted the page.
func (s *Store) MarkCleaned(ctx context.Context, page string, at int64) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO page_auto_cleaned VALUES (?,?) ON CONFLICT(page) DO UPDATE SET at_ms=excluded.at_ms", page, at)
	return err
}
