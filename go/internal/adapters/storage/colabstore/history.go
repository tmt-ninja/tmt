package colabstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// DiscardHistory replaces one writer's content history with a rebuilt
// checkpoint, all or nothing: an empty anchor update advances the stream,
// then a content and an own checkpoint at the anchor's sequence cover every
// earlier entry, whose payloads are dropped. The page records when its
// history was reclaimed, for the owner's audit.
func (s *Store) DiscardHistory(ctx context.Context, key *Keyring, base *PageSnapshot, anchor Envelope, pair [2]Envelope, at uint64) error {
	stream := anchor.Stream
	first, second := pair[0], pair[1]
	if !anchor.valid() || !first.valid() || !second.valid() || anchor.Namespace != Content || first.Namespace != Content || second.Namespace != Own ||
		first.Stream != stream || second.Stream != stream || first.Sequence != anchor.Sequence || second.Sequence != anchor.Sequence ||
		first.Previous != anchor.Hash || second.Previous != anchor.Hash || stream.Page != base.Authority.Page || stream.Epoch != base.Authority.Policy.Epoch {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := snapshot(ctx, tx, key, stream.Page)
	if err != nil {
		return err
	}
	if !current.same(base) {
		return ErrConflict
	}
	var pinned bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM checkpoints WHERE page=? AND namespace='content' AND pinned=1 AND payload IS NOT NULL)", stream.Page).Scan(&pinned); err != nil || pinned {
		return cmpErr(err, ErrInvalid)
	}
	// The anchor adds a few bytes to a page that may be at its limit; the
	// checkpoint below frees far more before the commit is checked.
	epoch, seq := stream.epochKey(), sequence(anchor.Sequence)
	latest, previous, err := position(ctx, tx, stream)
	switch {
	case err != nil:
		return err
	case anchor.Sequence != latest+1 || previous != anchor.Previous:
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO receipts VALUES (?,?,?,?,?,?,?,?)",
		stream.Page, epoch, stream.ID, seq, anchor.Namespace, anchor.Hash[:], digestOf(anchor.Bytes), anchor.Bytes); err != nil {
		return err
	}
	for _, e := range pair {
		if result, err := checkpointIn(ctx, tx, e, nil); err != nil || result != New {
			return cmpErr(err, ErrInvalid)
		}
	}
	if err := pruneCheckpointPrefix(ctx, tx, []any{stream.Page, epoch, stream.ID, seq}); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE pages SET history_reclaimed_at_ms=? WHERE page=?", at, stream.Page); err != nil {
		return err
	}
	if err := s.capacity(ctx, tx, stream.Page, 0, 0); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.ReclaimFreePages(ctx)
	return nil
}

func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

func digestOf(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

// ReadGeneration fences multi-step previews on a single-connection, read-only
// store. Any commit by another connection invalidates a pending estimate.
func (s *Store) ReadGeneration(ctx context.Context) (int64, error) {
	var generation int64
	err := s.db.QueryRowContext(ctx, "PRAGMA data_version").Scan(&generation)
	return generation, err
}

// LocalWriterID derives the ID without registering a device during a preview.
func (k *Keyring) LocalWriterID() (string, error) {
	if k.closed {
		return "", ErrDenied
	}
	id, seed, _, err := colabmodel.LocalWriter(k.seed, k.space)
	clear(seed[:])
	return id, err
}

type HistoryDiscard struct {
	Checkpoints     int64 `json:"checkpoints"`
	CheckpointBytes int64 `json:"checkpointBytes"`
	Updates         int64 `json:"updates"`
	UpdateBytes     int64 `json:"updateBytes"`
}

func (s *Store) HistoryDependencies(ctx context.Context, page string) (cloud bool, pinned string, seq uint64, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM cloud_page_rows WHERE page=?)", page).Scan(&cloud)
	if err != nil || cloud {
		return
	}
	err = s.db.QueryRowContext(ctx, "SELECT stream,seq FROM checkpoints WHERE page=? AND namespace='content' AND pinned=1 AND payload IS NOT NULL ORDER BY epoch,stream,seq LIMIT 1", page).Scan(&pinned, &seq)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

func (s *Store) HistoryDiscardSize(ctx context.Context, stream Stream, through uint64) (*HistoryDiscard, error) {
	var d HistoryDiscard
	const where = " WHERE page=? AND epoch=? AND stream=? AND seq<=? AND namespace='content' AND payload IS NOT NULL"
	args := []any{stream.Page, stream.epochKey(), stream.ID, sequence(through)}
	if err := s.db.QueryRowContext(ctx, "SELECT count(*),COALESCE(sum(length(payload)),0) FROM checkpoints"+where, args...).Scan(&d.Checkpoints, &d.CheckpointBytes); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, "SELECT count(*),COALESCE(sum(length(payload)),0) FROM receipts"+where, args...).Scan(&d.Updates, &d.UpdateBytes); err != nil {
		return nil, err
	}
	return &d, nil
}
