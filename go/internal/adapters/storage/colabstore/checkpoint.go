package colabstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
)

// Checkpoint records an admitted checkpoint, or a fold when signer is
// present, and prunes only prefixes covered by every occupied namespace.
func (s *Store) Checkpoint(ctx context.Context, e Envelope, signer *string) (Accepted, error) {
	if !e.valid() || signer != nil && !validID(*signer) {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	return s.commitCheckpoint(ctx, tx, e, signer)
}

func (s *Store) commitCheckpoint(ctx context.Context, tx *sql.Tx, e Envelope, signer *string) (Accepted, error) {
	result, err := checkpointIn(ctx, tx, e, signer)
	if err != nil || result == Replay {
		return result, err
	}
	stream := e.Stream
	args := []any{stream.Page, stream.epochKey(), stream.ID, sequence(e.Sequence)}
	var paired bool
	if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS(
		SELECT 1 FROM receipts r WHERE r.page=?1 AND r.epoch=?2 AND r.stream=?3 AND r.seq<=?4
		AND NOT EXISTS(SELECT 1 FROM checkpoints c WHERE c.page=r.page AND c.epoch=r.epoch AND c.stream=r.stream
			AND c.namespace=r.namespace AND c.seq=?4 AND c.payload IS NOT NULL))`, args...).Scan(&paired); err != nil {
		return 0, err
	}
	if paired {
		if err := pruneCheckpointPrefix(ctx, tx, args); err != nil {
			return 0, err
		}
	}
	if err := capacity(ctx, tx, stream.Page, 0, 0); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if paired {
		s.reclaim(ctx)
	}
	return New, nil
}

func checkpointIn(ctx context.Context, tx *sql.Tx, e Envelope, signer *string) (Accepted, error) {
	stream, epoch, seq := e.Stream, e.Stream.epochKey(), sequence(e.Sequence)
	if err := current(ctx, tx, stream); err != nil {
		return 0, err
	}
	if err := unfrozen(ctx, tx, stream); err != nil {
		return 0, err
	}
	var head []byte
	err := tx.QueryRowContext(ctx, "SELECT hash FROM receipts WHERE page=? AND epoch=? AND stream=? AND seq=?",
		stream.Page, epoch, stream.ID, seq).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !bytes.Equal(head, e.Previous[:]) {
		return 0, ErrGap
	}
	if err != nil {
		return 0, err
	}

	digest := sha256.Sum256(e.Bytes)
	var hash, stored []byte
	err = tx.QueryRowContext(ctx, `SELECT hash,digest FROM checkpoints
		WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq=?`,
		stream.Page, epoch, stream.ID, e.Namespace, seq).Scan(&hash, &stored)
	if err == nil {
		if bytes.Equal(hash, e.Hash[:]) && bytes.Equal(stored, digest[:]) {
			return Replay, nil
		}
		return 0, ErrConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var latest sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT max(seq) FROM checkpoints
		WHERE page=? AND epoch=? AND stream=? AND namespace=?`,
		stream.Page, epoch, stream.ID, e.Namespace).Scan(&latest); err != nil {
		return 0, err
	}
	if latest.Valid && seq <= latest.String {
		return 0, ErrStaleCheckpoint
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(page,epoch,stream,namespace,seq,hash,digest,head,payload,signer)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, stream.Page, epoch, stream.ID, e.Namespace, seq,
		e.Hash[:], digest[:], e.Previous[:], e.Bytes, signer); err != nil {
		return 0, err
	}
	return New, nil
}

func pruneCheckpointPrefix(ctx context.Context, tx *sql.Tx, args []any) error {
	// Fold anchors keep the original update at the checkpoint's sequence.
	var anchored bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM checkpoints
		WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq=?4 AND signer IS NOT NULL AND payload IS NOT NULL)`,
		args...).Scan(&anchored); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE receipts SET payload=NULL
		WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq<=?4 AND (seq<>?4 OR NOT ?5)`,
		append(args, anchored)...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE checkpoints SET payload=NULL
		WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq<?4 AND pinned=0`, args...)
	return err
}

func (s *Store) reclaim(ctx context.Context) {
	// Bound best-effort physical reclaim after commit. SQLite yields one row
	// per page, so drain the statement even though the row values are unused.
	rows, err := s.db.QueryContext(ctx, "PRAGMA incremental_vacuum(64)")
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
	}
}
