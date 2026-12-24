package remotestore

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// sessionEndNotice keeps a signed end reason briefly after cleanup; later
// admission is generic.
const sessionEndNotice = 60 * time.Second

// exhausted is the counter sentinel past the largest sequence. No canonical
// wire sequence can equal it.
const exhausted = "exhausted"

// immediate begins the serve owner's write transaction under the bounded
// SQLite contention wait. The DSN makes every transaction IMMEDIATE.
func (s *Store) immediate(ctx context.Context) (*sql.Tx, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		cancel()
		return nil, nil, remoteprotocol.StateUnavailable(err)
	}
	return tx, cancel, nil
}

func commit(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

func grantIn(ctx context.Context, tx *sql.Tx, client string) (remoteprotocol.Grant, bool, error) {
	grant, exists, err := readGrant(tx.QueryRowContext(ctx, "SELECT "+grantColumns+" FROM grants WHERE client_id=?1", client))
	if err != nil {
		return grant, false, remoteprotocol.StateUnavailable(err)
	}
	return grant, exists, nil
}

// StartSession adds independent durable counters for one fresh signed open.
// A restart never adopts an old row as a live session.
func (s *Store) StartSession(ctx context.Context, grant remoteprotocol.Grant, session, window string, now uint64) error {
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	current, exists, err := grantIn(ctx, tx, grant.ClientID)
	if err != nil {
		return err
	}
	if !exists || current.Revision != grant.Revision || !current.LiveAt(now) {
		return remoteprotocol.NewError("REMOTE_CLOSED", "Device authority ended.")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(client_id,session_id,window_id,grant_revision,
		next_client_sequence,next_server_sequence) VALUES (?1,?2,?3,?4,'1','2')`,
		grant.ClientID, session, window, int64(grant.Revision)); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if err := recordUse(ctx, tx, grant.ClientID, now); err != nil {
		return err
	}
	return commit(tx)
}

// ConsumeSequence admits exactly the expected client sequence in one
// transaction. Call it only after signature and authority admission; an
// invalid or competing sequence changes nothing.
func (s *Store) ConsumeSequence(ctx context.Context, client, session, window string, sequence, now uint64) error {
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	var revision int64
	err = tx.QueryRowContext(ctx, `SELECT grant_revision FROM sessions
		WHERE client_id=?1 AND session_id=?2 AND window_id=?3 AND ended_reason IS NULL`,
		client, session, window).Scan(&revision)
	live := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return remoteprotocol.StateUnavailable(err)
	}
	grant, exists, err := grantIn(ctx, tx, client)
	if err != nil {
		return err
	}
	if !live || !exists || revision != int64(grant.Revision) || !grant.LiveAt(now) {
		return remoteprotocol.NewError("REMOTE_CLOSED", "Device session ended.")
	}
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET next_client_sequence=?4
		WHERE client_id=?1 AND session_id=?2 AND window_id=?3 AND next_client_sequence=?5`,
		client, session, window, nextCounter(sequence), strconv.FormatUint(sequence, 10))
	if err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if changed, err := result.RowsAffected(); err != nil || sequence == 0 || changed != 1 {
		return remoteprotocol.NewError("REMOTE_REPLAY", "Unexpected client sequence.")
	}
	if err := recordUse(ctx, tx, client, now); err != nil {
		return err
	}
	return commit(tx)
}

// ResponseSequence reserves a fresh machine response sequence, including for
// signed refusals. session.open used 1.
func (s *Store) ResponseSequence(ctx context.Context, client, session, window string) (uint64, error) {
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return 0, err
	}
	defer cancel()
	defer tx.Rollback()
	var text string
	err = tx.QueryRowContext(ctx, `SELECT next_server_sequence FROM sessions
		WHERE client_id=?1 AND session_id=?2 AND window_id=?3`, client, session, window).Scan(&text)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, remoteprotocol.StateUnavailable(err)
	}
	sequence, parseErr := strconv.ParseUint(text, 10, 64)
	if err != nil || parseErr != nil || sequence < 2 || strconv.FormatUint(sequence, 10) != text {
		return 0, remoteprotocol.NewError("REMOTE_CLOSED", "Device response sequence is unavailable.")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET next_server_sequence=?4
		WHERE client_id=?1 AND session_id=?2 AND window_id=?3`, client, session, window, nextCounter(sequence)); err != nil {
		return 0, remoteprotocol.StateUnavailable(err)
	}
	return sequence, commit(tx)
}

func nextCounter(sequence uint64) string {
	if sequence == ^uint64(0) {
		return exhausted
	}
	return strconv.FormatUint(sequence+1, 10)
}

// EndSession records why a live session ended. Session lifetime is
// independent of grant-owned held work.
func (s *Store) EndSession(ctx context.Context, client, session, reason string, limit *int, now uint64) error {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	var ended sql.NullInt64
	if limit != nil {
		ended = sql.NullInt64{Int64: int64(*limit), Valid: true}
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET ended_reason=?3,ended_at_ms=?4,ended_limit=?5
		WHERE client_id=?1 AND session_id=?2 AND ended_reason IS NULL`, client, session, reason, int64(now), ended); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

// EndWindow records all remaining stop notices in one bounded write. Preserve
// earlier end reasons and never change another serving window's sessions.
func (s *Store) EndWindow(ctx context.Context, window, reason string, now uint64) error {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET ended_reason=?2,ended_at_ms=?3,ended_limit=NULL
 WHERE window_id=?1 AND ended_reason IS NULL`, window, reason, int64(now)); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

// EndedReason returns the recorded end code and session cap of a session on
// this window, if one was recorded.
func (s *Store) EndedReason(ctx context.Context, client, session, window string) (string, *int, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	var code sql.NullString
	var limit sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT ended_reason,ended_limit FROM sessions
		WHERE client_id=?1 AND session_id=?2 AND window_id=?3`, client, session, window).Scan(&code, &limit)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !code.Valid {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, remoteprotocol.StateUnavailable(err)
	}
	if !limit.Valid {
		return code.String, nil, true, nil
	}
	if limit.Int64 < 0 || int64(int(limit.Int64)) != limit.Int64 {
		return "", nil, false, remoteprotocol.StateUnavailable("integral value out of range")
	}
	value := int(limit.Int64)
	return code.String, &value, true, nil
}

// PruneSessions drops end notices past their retention. Each entry of a run has
// a window of its own in this store, so a row of another window can be live;
// ForgetSessions drops those of an earlier run. It takes no
// write lock when nothing is stale.
func (s *Store) PruneSessions(ctx context.Context, now uint64) error {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	cutoff := int64(0)
	if notice := uint64(sessionEndNotice.Milliseconds()); now > notice {
		cutoff = int64(now - notice)
	}
	var stale bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE ended_at_ms<=?1)", cutoff).Scan(&stale); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if !stale {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE ended_at_ms<=?1", cutoff); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

// ForgetSessions drops the sessions of the runs before this one. Call it before
// the first entry of a run opens.
func (s *Store) ForgetSessions(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, "DELETE FROM sessions"); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

func recordUse(ctx context.Context, tx *sql.Tx, client string, now uint64) error {
	if now > math.MaxInt64 {
		return remoteprotocol.StateUnavailable("time out of range")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO device_last_use VALUES (?1,?2)
		ON CONFLICT(client_id) DO UPDATE SET used_at_ms=MAX(used_at_ms,excluded.used_at_ms)`, client, int64(now)); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

// HasHeldOperation reports whether any send waits for its owner's approval.
func (s *Store) HasHeldOperation(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	var held bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM operations WHERE phase='held')").Scan(&held); err != nil {
		return false, remoteprotocol.StateUnavailable(err)
	}
	return held, nil
}

// OperationSession returns the session that adopted the device's operation
// id, when one is recorded.
func (s *Store) OperationSession(ctx context.Context, client, id string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	var session sql.NullString
	err := s.db.QueryRowContext(ctx, "SELECT session_id FROM operations WHERE client_id=?1 AND id=?2", client, id).Scan(&session)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, remoteprotocol.StateUnavailable(err)
	}
	return session.String, session.Valid, nil
}
