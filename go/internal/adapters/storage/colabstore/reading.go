package colabstore

import (
	"context"
	"database/sql"
)

// Reading is the space as one transaction sees it, whatever commits meanwhile.
// It holds off a writer of a stopped serve's space, so nothing is decoded or
// printed while it lasts.
type Reading struct {
	tx  *sql.Tx
	key *Keyring
}

// Together gives read one state of the space, for as long as read runs.
func (s *Store) Together(ctx context.Context, key *Keyring, read func(*Reading) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return read(&Reading{tx, key})
}

func (r *Reading) Catalog(ctx context.Context) (*Catalog, error) {
	return readCatalog(ctx, r.tx, r.key)
}

func (r *Reading) Snapshot(ctx context.Context, page string) (*PageSnapshot, error) {
	return snapshot(ctx, r.tx, r.key, page)
}

// Usage also returns the snapshot that it measured.
func (r *Reading) Usage(ctx context.Context, page string) (*Usage, *PageSnapshot, error) {
	return readUsage(ctx, r.tx, r.key, page)
}
