package colabstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strconv"
)

var ErrResync = errors.New("Colab stream no longer covers cursor")

type Cursor struct {
	Sequence uint64
	Hash     [32]byte
}
type ReadObject struct {
	Cursor
	Checkpoint bool
	Bytes      []byte
}

// Acknowledgement grants frame credit even after compaction. A new
// subscription needs the original bytes to still be available.
func resolveCursor(ctx context.Context, tx *sql.Tx, stream Stream, ns Namespace, c Cursor, ack bool) error {
	if !validID(stream.Page) || !validID(stream.ID) || ns != Content && ns != Own {
		return ErrInvalid
	}
	if err := current(ctx, tx, stream); err != nil {
		return err
	}
	if c.Sequence == 0 {
		if c.Hash != [32]byte{} {
			return ErrInvalid
		}
		return nil
	}
	var found bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM receipts WHERE page=?1 AND epoch=?2 AND stream=?3 AND namespace=?4 AND seq=?5 AND hash=?6 AND (?7 OR payload IS NOT NULL)
 UNION ALL SELECT 1 FROM checkpoints WHERE page=?1 AND epoch=?2 AND stream=?3 AND namespace=?4 AND seq=?5 AND hash=?6 AND (?7 OR payload IS NOT NULL))`,
		stream.Page, stream.epochKey(), stream.ID, ns, sequence(c.Sequence), c.Hash[:], ack).Scan(&found)
	if err != nil {
		return err
	}
	if !found {
		return ErrResync
	}
	return nil
}

func (s *Store) ResolveCursor(ctx context.Context, stream Stream, ns Namespace, c Cursor, ack bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return resolveCursor(ctx, tx, stream, ns, c, ack)
}

// NamespaceNext rechecks the previous cursor in the read transaction. A
// checkpoint can replace a prefix only when all represented namespaces
// have a retained checkpoint through the same sequence.
func (s *Store) NamespaceNext(ctx context.Context, stream Stream, ns Namespace, c Cursor) (*ReadObject, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = resolveCursor(ctx, tx, stream, ns, c, false); err != nil {
		return nil, err
	}
	args := []any{stream.Page, stream.epochKey(), stream.ID, ns}
	var seq string
	var hash, digest []byte
	var size sql.NullInt64
	var item ReadObject
	if c.Sequence == 0 {
		err = tx.QueryRowContext(ctx, `SELECT c.seq,c.hash,c.digest,length(c.payload) FROM checkpoints c
 WHERE c.page=? AND c.epoch=? AND c.stream=? AND c.namespace=? AND c.payload IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM (VALUES('content'),('own')) n
 WHERE EXISTS(SELECT 1 FROM receipts r WHERE r.page=c.page AND r.epoch=c.epoch AND r.stream=c.stream AND r.namespace=n.column1 AND r.seq<=c.seq)
 AND NOT EXISTS(SELECT 1 FROM checkpoints p WHERE p.page=c.page AND p.epoch=c.epoch AND p.stream=c.stream
 AND p.namespace=n.column1 AND p.seq=c.seq AND p.payload IS NOT NULL))
 ORDER BY c.seq DESC LIMIT 1`, args...).Scan(&seq, &hash, &digest, &size)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		item.Checkpoint = err == nil
	}
	query := "SELECT payload FROM checkpoints WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq=?"
	if !item.Checkpoint {
		err = tx.QueryRowContext(ctx, `SELECT seq,hash,digest,length(payload) FROM receipts WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq>? ORDER BY seq LIMIT 1`, append(args, sequence(c.Sequence))...).Scan(&seq, &hash, &digest, &size)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		query = "SELECT payload FROM receipts WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq=?"
	}
	if !size.Valid {
		return nil, ErrResync
	}
	if size.Int64 < 1 || size.Int64 > objectBytes {
		return nil, ErrCapacity
	}
	n, err := strconv.ParseUint(seq, 10, 64)
	if err != nil || n <= c.Sequence || sequence(n) != seq || len(hash) != 32 || len(digest) != 32 {
		return nil, ErrInvalid
	}
	item.Cursor = Cursor{n, [32]byte(hash)}
	if err = tx.QueryRowContext(ctx, query, append(args, seq)...).Scan(&item.Bytes); err != nil {
		return nil, err
	}
	if sha256.Sum256(item.Bytes) != [32]byte(digest) {
		return nil, ErrInvalid
	}
	return &item, nil
}
