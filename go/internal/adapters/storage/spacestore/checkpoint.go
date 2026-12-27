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
		SELECT 1 FROM (VALUES('content'),('own')) n
		WHERE EXISTS(SELECT 1 FROM receipts WHERE page=?1 AND epoch=?2 AND stream=?3 AND namespace=n.column1 AND seq<=?4)
		AND NOT EXISTS(SELECT 1 FROM checkpoints WHERE page=?1 AND epoch=?2 AND stream=?3
			AND namespace=n.column1 AND seq=?4 AND payload IS NOT NULL))`, args...).Scan(&paired); err != nil {
		return 0, err
	}
	if paired {
		if err := pruneCheckpointPrefix(ctx, tx, args); err != nil {
			return 0, err
		}
	}
	if err := s.capacity(ctx, tx, stream.Page, 0, 0); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if paired {
		s.ReclaimFreePages(ctx)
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
	if err := refuseDue(ctx, tx, stream.Page); err != nil {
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

// Estimates and commits use the same predicates. An owner fold keeps the
// original receipt at the cut, and pinned checkpoints are never candidates.
// Rows pruned before are not visited again.
const (
	receiptCandidates    = "page=?1 AND epoch=?2 AND stream=?3 AND seq<=?4 AND (seq<>?4 OR NOT ?5) AND payload IS NOT NULL"
	checkpointCandidates = "page=?1 AND epoch=?2 AND stream=?3 AND seq<?4 AND pinned=0 AND payload IS NOT NULL"
)

func pruneArgs(ctx context.Context, tx *sql.Tx, args []any) ([]any, error) {
	var anchored bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM checkpoints
 WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq=?4 AND signer IS NOT NULL AND payload IS NOT NULL)`, args...).Scan(&anchored)
	return append(args, anchored), err
}

func pruneCheckpointPrefix(ctx context.Context, tx *sql.Tx, args []any) error {
	receipts, err := pruneArgs(ctx, tx, args)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE receipts SET payload=NULL WHERE "+receiptCandidates, receipts...); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE checkpoints SET payload=NULL WHERE "+checkpointCandidates, args...)
	return err
}

// Count only already covered content, never speculative compression savings.
func eligibleHistory(ctx context.Context, tx *sql.Tx, stream Stream) (int64, error) {
	var cut sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT max(c.seq) FROM checkpoints c
 JOIN checkpoints o USING(page,epoch,stream,seq)
 JOIN receipts r USING(page,epoch,stream,seq)
 WHERE c.page=? AND c.epoch=? AND c.stream=? AND c.namespace='content' AND o.namespace='own'
 AND c.payload IS NOT NULL AND o.payload IS NOT NULL AND r.hash=c.head AND r.hash=o.head`, stream.Page, stream.epochKey(), stream.ID).Scan(&cut)
	if err != nil || !cut.Valid {
		return 0, err
	}
	args, err := pruneArgs(ctx, tx, []any{stream.Page, stream.epochKey(), stream.ID, cut.String})
	if err != nil {
		return 0, err
	}
	var total int64
	err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(length(payload)),0) FROM (
 SELECT payload FROM receipts WHERE namespace='content' AND `+receiptCandidates+`
 UNION ALL SELECT payload FROM checkpoints WHERE namespace='content' AND `+checkpointCandidates+")", args...).Scan(&total)
	return total, err
}

// ReclaimFreePages returns up to 64 free database pages after a committed cleanup.
func (s *Store) ReclaimFreePages(ctx context.Context) {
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
