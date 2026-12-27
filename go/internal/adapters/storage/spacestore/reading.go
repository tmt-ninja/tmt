package colabstore

import (
	"context"
	"database/sql"
)

// Reading is the space as one read transaction sees it. Nothing written
// meanwhile is in any of what it returns, so its answers agree with each other.
type Reading struct {
	tx  *sql.Tx
	key *Keyring
}

// Consistent runs read against one state of the space. read must take what it
// needs and decode it afterwards: it must not call the Store, whose one
// connection holds the transaction, and writers can wait while it runs.
func (s *Store) Consistent(ctx context.Context, key *Keyring, read func(*Reading) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return read(&Reading{tx, key})
}

func (r *Reading) Catalog(ctx context.Context) (*Catalog, error) {
	return catalog(ctx, r.tx, r.key)
}

func (r *Reading) Snapshot(ctx context.Context, page string) (*PageSnapshot, error) {
	return snapshot(ctx, r.tx, r.key, page)
}

// Usage also returns the snapshot it measured.
func (r *Reading) Usage(ctx context.Context, page string) (*Usage, *PageSnapshot, error) {
	return measureUsage(ctx, r.tx, r.key, page)
}

// StoredHistory is what a history preview needs beside the page's snapshot.
type StoredHistory struct {
	// Pinned names the first pinned content checkpoint the page keeps.
	Pinned    string
	PinnedSeq uint64
	// Discard is what dropping the writer's content history would free.
	Discard *HistoryDiscard
}

// History measures what writer's stream of this snapshot holds.
func (r *Reading) History(ctx context.Context, p *PageSnapshot, writer string) (StoredHistory, error) {
	var out StoredHistory
	var err error
	a := p.Authority
	if out.Pinned, out.PinnedSeq, err = pinnedContent(ctx, r.tx, a.Page); err != nil {
		return out, err
	}
	if stream := p.Streams[writer]; stream != nil {
		out.Discard, err = historyDiscardSize(ctx, r.tx, Stream{Page: a.Page, Epoch: a.Policy.Epoch, ID: writer}, stream.Last)
	}
	return out, err
}
