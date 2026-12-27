package colabstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const (
	objectBytes  = 16*1024*1024 + 2048
	pageBytes    = 64 * 1024 * 1024
	pageReceipts = 100_000
)

var (
	ErrInvalid         = errors.New("invalid Colab store value")
	ErrStaleEpoch      = errors.New("stale Colab epoch")
	ErrGap             = errors.New("gap in Colab stream")
	ErrConflict        = errors.New("conflicting Colab stream receipt")
	ErrStaleCheckpoint = errors.New("stale Colab checkpoint")
	ErrCapacity        = errors.New("Colab page capacity exceeded")
)

type Store struct {
	db     *sql.DB
	path   string
	writes bool
	now    func() time.Time
	// counted holds the pages whose counters this process has checked: nil
	// when they were right, or the transaction that corrected them.
	counted sync.Map
}

// Close leaves one file that any release and a reader without rights to the
// folder can open. If somebody still reads, the log stays, and is valid.
func (s *Store) Close() error {
	if s.writes {
		_, _ = s.db.Exec("PRAGMA journal_mode=DELETE")
	}
	return s.db.Close()
}

type Namespace string

const (
	Content Namespace = "content"
	Own     Namespace = "own"
)

type Stream struct {
	Page, ID string
	Epoch    uint64
}

// Envelope holds bytes whose signature, context and writer the caller admitted.
type Envelope struct {
	Stream         Stream
	Namespace      Namespace
	Sequence       uint64
	Hash, Previous [32]byte
	Bytes          []byte
}

type Accepted uint8

const (
	New Accepted = iota + 1
	Replay
)

func validID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for i := range len(id) {
		b := id[i]
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '-') {
			return false
		}
	}
	return true
}

func (e Envelope) valid() bool {
	return validID(e.Stream.Page) && validID(e.Stream.ID) &&
		e.Stream.Epoch > 0 && e.Sequence > 0 && len(e.Bytes) > 0 && len(e.Bytes) <= objectBytes &&
		(e.Namespace == Content || e.Namespace == Own)
}

// intact reports whether a stored object still is what was stored. The Rust
// step to schema 22 wrote the objects in a shorter form and kept the digest of
// the old one, so for those the envelope hash decides. It covers every field
// of the object, and the signed chain is made of it (#8424).
func intact(raw, hash, digest []byte) bool {
	if bytes.Equal(digestOf(raw), digest) {
		return true
	}
	object, err := colabmodel.ParseObjectBytes(raw)
	if err != nil {
		return false
	}
	sum, err := object.Hash()
	return err == nil && bytes.Equal(sum[:], hash)
}

func sequence(n uint64) string { return fmt.Sprintf("%020d", n) }

func (s Stream) epochKey() string { return strconv.FormatUint(s.Epoch, 10) }

func (s *Store) CreatePage(ctx context.Context, page string) error {
	if !validID(page) {
		return ErrInvalid
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO pages(page,epoch) VALUES (?,'1')", page)
	return err
}

func current(ctx context.Context, tx *sql.Tx, s Stream) error {
	var epoch string
	err := tx.QueryRowContext(ctx, "SELECT epoch FROM pages WHERE page=?", s.Page).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) || err == nil && epoch != s.epochKey() {
		return ErrStaleEpoch
	}
	return err
}

func unfrozen(ctx context.Context, tx *sql.Tx, s Stream) error {
	var frozen bool
	err := tx.QueryRowContext(ctx, "SELECT frozen FROM streams WHERE page=? AND epoch=? AND stream=?",
		s.Page, s.epochKey(), s.ID).Scan(&frozen)
	if errors.Is(err, sql.ErrNoRows) || err == nil && frozen {
		return ErrConflict
	}
	return err
}

func position(ctx context.Context, tx *sql.Tx, s Stream) (uint64, [32]byte, error) {
	var seq string
	err := tx.QueryRowContext(ctx, `SELECT seq FROM (
		SELECT max(seq) seq FROM receipts WHERE page=?1 AND epoch=?2 AND stream=?3
		UNION ALL SELECT max(seq) FROM checkpoints WHERE page=?1 AND epoch=?2 AND stream=?3 AND namespace='content'
		UNION ALL SELECT max(seq) FROM checkpoints WHERE page=?1 AND epoch=?2 AND stream=?3 AND namespace='own')
		WHERE seq IS NOT NULL ORDER BY seq DESC LIMIT 1`, s.Page, s.epochKey(), s.ID).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, [32]byte{}, nil
	}
	if err != nil {
		return 0, [32]byte{}, err
	}
	number, err := strconv.ParseUint(seq, 10, 64)
	if err != nil {
		return 0, [32]byte{}, ErrInvalid
	}
	var hash []byte
	err = tx.QueryRowContext(ctx, `SELECT hash FROM receipts WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq=?4
		UNION ALL SELECT head FROM checkpoints WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq=?4 LIMIT 1`,
		s.Page, s.epochKey(), s.ID, seq).Scan(&hash)
	if err != nil {
		return 0, [32]byte{}, err
	}
	if len(hash) != 32 {
		return 0, [32]byte{}, ErrInvalid
	}
	return number, [32]byte(hash), nil
}

// Append stores an admitted original exactly once. A different original at a
// taken sequence freezes its writer stream. Shared link writers instead
// decline that race without freezing it.
func (s *Store) Append(ctx context.Context, e Envelope, shared bool) (Accepted, error) {
	if !e.valid() {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := s.appendIn(ctx, tx, e, shared)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if result == 0 {
		return 0, ErrConflict
	}
	return result, nil
}

func (s *Store) appendIn(ctx context.Context, tx *sql.Tx, e Envelope, shared bool) (Accepted, error) {
	stream, epoch, seq := e.Stream, e.Stream.epochKey(), sequence(e.Sequence)
	if err := current(ctx, tx, stream); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO streams(page,epoch,stream) VALUES (?,?,?)",
		stream.Page, epoch, stream.ID); err != nil {
		return 0, err
	}
	digest := sha256.Sum256(e.Bytes)
	var hash, stored []byte
	var namespace string
	err := tx.QueryRowContext(ctx, "SELECT hash,digest,namespace FROM receipts WHERE page=? AND epoch=? AND stream=? AND seq=?",
		stream.Page, epoch, stream.ID, seq).Scan(&hash, &stored, &namespace)
	switch {
	case err == nil:
		if bytes.Equal(hash, e.Hash[:]) && bytes.Equal(stored, digest[:]) && namespace == string(e.Namespace) {
			return Replay, nil
		}
		if shared {
			return 0, ErrConflict
		}
		_, err := tx.ExecContext(ctx, "UPDATE streams SET frozen=1 WHERE page=? AND epoch=? AND stream=?",
			stream.Page, epoch, stream.ID)
		// Commit the freeze before reporting the conflict to the caller.
		return 0, err
	case !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}
	if err := unfrozen(ctx, tx, stream); err != nil {
		return 0, err
	}
	if err := refuseDue(ctx, tx, stream.Page); err != nil {
		return 0, err
	}
	if e.Namespace == Content {
		if unwritten, err := isUnwritten(ctx, tx, stream.Page); err != nil || unwritten {
			return 0, cmpErr(err, ErrConflict)
		}
	}
	latest, previous, err := position(ctx, tx, stream)
	switch {
	case err != nil:
		return 0, err
	case latest == math.MaxUint64:
		return 0, ErrCapacity
	case e.Sequence != latest+1:
		return 0, ErrGap
	case previous != e.Previous:
		return 0, ErrConflict
	}
	if err := s.capacity(ctx, tx, stream.Page, len(e.Bytes), 1); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO receipts VALUES (?,?,?,?,?,?,?,?)",
		stream.Page, epoch, stream.ID, seq, e.Namespace, e.Hash[:], digest[:], e.Bytes); err != nil {
		return 0, err
	}
	if err := s.touchActivity(ctx, tx, stream.Page, e.Namespace); err != nil {
		return 0, err
	}
	return New, nil
}

func (s *Store) touchActivity(ctx context.Context, tx *sql.Tx, page string, namespace Namespace) error {
	now := s.now().UnixMilli()
	if now < 0 || now > 1<<53-1 {
		return ErrInvalid
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET last_activity_at_ms=
		CASE WHEN last_activity_at_ms IS NULL OR last_activity_at_ms<?1 THEN ?1 ELSE last_activity_at_ms END WHERE page=?2`,
		now, page); err != nil {
		return err
	}
	if namespace == Content {
		_, err := tx.ExecContext(ctx, `UPDATE pages SET last_update_at_ms=
			CASE WHEN last_update_at_ms IS NULL OR last_update_at_ms<?1 THEN ?1 ELSE last_update_at_ms END WHERE page=?2`,
			now, page)
		return err
	}
	return nil
}

// capacity refuses a write that takes a page past its limits.
func (s *Store) capacity(ctx context.Context, tx *sql.Tx, page string, added, identities int) error {
	u, err := s.usage(ctx, tx, page)
	if err != nil {
		return err
	}
	var baselines int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(sum(length(envelope)),0) FROM baselines WHERE page=?", page).Scan(&baselines); err != nil {
		return err
	}
	budget := int64(pageBytes - added)
	for _, used := range []int64{u.receiptBytes, u.checkpointBytes, baselines, u.operationBytes} {
		if used < 0 {
			return ErrInvalid
		}
		if used > budget {
			return ErrCapacity
		}
		budget -= used
	}
	left := int64(pageReceipts - identities)
	if u.receipts > left || u.operations > left-u.receipts {
		return ErrCapacity
	}
	return nil
}

// Payload reads the opaque receipt bytes in the current epoch. A missing or
// pruned receipt has no payload.
func (s *Store) Payload(ctx context.Context, scope Stream, seq uint64) ([]byte, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := current(ctx, tx, scope); err != nil {
		return nil, err
	}
	var payload []byte
	err = tx.QueryRowContext(ctx, "SELECT payload FROM receipts WHERE page=? AND epoch=? AND stream=? AND seq=?",
		scope.Page, scope.epochKey(), scope.ID, sequence(seq)).Scan(&payload)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return payload, tx.Commit()
}
