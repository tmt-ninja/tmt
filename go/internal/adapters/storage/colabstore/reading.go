package colabstore

import (
	"context"
	"database/sql"
	"errors"
)

// Reading is the space as one transaction reads it, for a command that prints
// several facts together. No writer changes it meanwhile, so what one reads
// from it never has to be compared or read again. The store has one connection
// and ReadTogether holds it: collect inside, then decode and print after it
// returns.
type Reading struct {
	ctx context.Context
	tx  *sql.Tx
	key *Keyring
}

// ReadTogether calls read with the space at one moment. It writes nothing.
func (s *Store) ReadTogether(ctx context.Context, key *Keyring, read func(*Reading) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return read(&Reading{ctx, tx, key})
}

func (r *Reading) Catalog() (*Catalog, error) { return catalog(r.ctx, r.tx, r.key) }

// Page is what one page's fold reads.
func (r *Reading) Page(id string) (*PageSnapshot, error) { return snapshot(r.ctx, r.tx, r.key, id) }

// Usage measures a page that this reading read.
func (r *Reading) Usage(p *PageSnapshot) (*Usage, error) { return measure(r.ctx, r.tx, p) }

// PinnedContent names the first pinned content checkpoint a page keeps.
func (r *Reading) PinnedContent(page string) (pinned string, seq uint64, err error) {
	err = r.tx.QueryRowContext(r.ctx, "SELECT stream,seq FROM checkpoints WHERE page=? AND namespace='content' AND pinned=1 AND payload IS NOT NULL ORDER BY epoch,stream,seq LIMIT 1", page).Scan(&pinned, &seq)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

// HistoryDiscardSize measures what discarding a stream's content history up to
// through would remove.
func (r *Reading) HistoryDiscardSize(stream Stream, through uint64) (*HistoryDiscard, error) {
	var d HistoryDiscard
	const where = " WHERE page=? AND epoch=? AND stream=? AND seq<=? AND namespace='content' AND payload IS NOT NULL"
	args := []any{stream.Page, stream.epochKey(), stream.ID, sequence(through)}
	if err := r.tx.QueryRowContext(r.ctx, "SELECT count(*),COALESCE(sum(length(payload)),0) FROM checkpoints"+where, args...).Scan(&d.Checkpoints, &d.CheckpointBytes); err != nil {
		return nil, err
	}
	if err := r.tx.QueryRowContext(r.ctx, "SELECT count(*),COALESCE(sum(length(payload)),0) FROM receipts"+where, args...).Scan(&d.Updates, &d.UpdateBytes); err != nil {
		return nil, err
	}
	return &d, nil
}
