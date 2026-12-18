package colabstore

import (
	"context"
	"database/sql"
)

// SoleAccess reports whether no one but the owner can read the page and
// nothing else depends on its stored history, so deleted content may be
// dropped for good: the page is writable, private, without a link or another
// member, still on its first epoch, and has no cloud copy or pinned content
// checkpoint. The caller checks who wrote the content.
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
	if p.Frozen || !a.Policy.Writable() || a.Policy.Public || a.Policy.Link || a.Policy.Epoch != 1 || len(p.Baseline) > 0 {
		return false, nil
	}
	for _, kind := range []string{"member", "link"} {
		for _, principal := range a.PagePrincipals(kind) {
			if !principal.Revoked && (kind == "link" || principal.ID != a.Head.OwnerMember.ID) {
				return false, nil
			}
		}
	}
	var held bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cloud_page_rows WHERE page=?1) OR
 EXISTS(SELECT 1 FROM cloud_publications WHERE page=?1) OR
 EXISTS(SELECT 1 FROM checkpoints WHERE page=?1 AND namespace='content' AND pinned=1 AND payload IS NOT NULL)`, a.Page).Scan(&held)
	return !held, err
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
