package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const usageCursorSQL = "SELECT value FROM usage_cursor WHERE id=1"

var _ ports.Store = (*Storage)(nil)
var _ ports.ChangeCursorStore = (*Storage)(nil)

type records struct {
	ctx      context.Context
	tx       *sql.Tx
	readOnly bool
}

func (r records) Identities() ports.IdentityRepo { return identityRows{r} }
func (r records) Bindings() ports.BindingRepo    { return bindingRows{r} }
func (r records) Requests() ports.RequestRepo    { return requestRows{r} }
func (r records) Responses() ports.ResponseRepo  { return responseRows{r} }
func (r records) Profiles() ports.ProfileRepo    { return profileRows{r} }
func (r records) Rooms() ports.RoomRepo          { return roomRows{r} }

func (s *Storage) Read(ctx context.Context, fn func(ports.StoreTx) error) error {
	return s.transact(ctx, true, func(r records) error { return fn(r) })
}

func (s *Storage) Write(ctx context.Context, fn func(ports.StoreTx) error) error {
	allowance := s.hookAllowance
	write := func(r records) error { return fn(r) }
	var err error
	if until, ok := ctx.Value(hookWriterDeadlineKey{}).(time.Time); ok && !allowance.IsZero() {
		// Only an existing capture store opts into this lifecycle budget.
		// Keep the original context for the commit after BEGIN IMMEDIATE.
		allowance = until
		err = s.withBusyConnection(ctx, until, false, func(conn *sql.Conn) error {
			return transactOn(ctx, s.beginOn(conn), false, write)
		})
	} else {
		err = s.transact(ctx, false, write)
	}
	if fault, ok := err.(*HookWriteFailure); ok {
		fault.allowanceSpent = !allowance.IsZero() && !time.Now().Before(allowance)
	}
	return err
}

type hookWriterDeadlineKey struct{}

// WithHookWriterReserve lets a lifecycle writer wait until the work deadline
// less the time reserved for committing. Reads retain their own contention cap.
func WithHookWriterReserve(ctx context.Context, reserve time.Duration) context.Context {
	if deadline, ok := ctx.Deadline(); ok && reserve > 0 {
		return context.WithValue(ctx, hookWriterDeadlineKey{}, deadline.Add(-reserve))
	}
	return ctx
}

type hookWritePhaseKey struct{}

// WithHookWritePhase marks a hook write for transaction diagnostics without
// changing the errors returned by ordinary storage callers.
func WithHookWritePhase(ctx context.Context) context.Context {
	return context.WithValue(ctx, hookWritePhaseKey{}, true)
}

type HookWriteFailure struct {
	phase          string
	cause          error
	allowanceSpent bool
}

func (e *HookWriteFailure) Error() string { return e.cause.Error() }
func (e *HookWriteFailure) Unwrap() error { return e.cause }

// Diagnostic exposes only the closed vocabulary and SQLite result number.
// Native storage/errors.rs classifies the cause, and session_learning.rs
// distinguishes a plain BUSY that outlasted the hook allowance.
func (e *HookWriteFailure) Diagnostic() (phase, class string, code int, spent bool) {
	var raw *sqlite.Error
	if errors.As(e.cause, &raw) {
		code = raw.Code()
	}
	return e.phase, hookWriteClass(code, e.cause), code, code == sqlite3.SQLITE_BUSY && e.allowanceSpent
}

func hookWriteClass(code int, cause error) string {
	var path *os.PathError
	var link *os.LinkError
	var syscall *os.SyscallError
	switch code & 0xff {
	case sqlite3.SQLITE_BUSY:
		return "busy"
	case sqlite3.SQLITE_LOCKED:
		return "locked"
	case sqlite3.SQLITE_IOERR:
		return "io"
	case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
		return "corrupt"
	case sqlite3.SQLITE_READONLY, sqlite3.SQLITE_PERM:
		return "not-writable"
	case sqlite3.SQLITE_CANTOPEN:
		return "permission"
	default:
		if errors.As(cause, &path) || errors.As(cause, &link) || errors.As(cause, &syscall) {
			return "io"
		}
		return "unknown"
	}
}

func (s *Storage) ReadChangeCursors(ctx context.Context) (cursor, usage uint64, err error) {
	err = s.withReadConnection(ctx, func(conn *sql.Conn) error {
		// Match native api/changes.rs: two reads on the same connection, with
		// usage first so a later change cursor cannot hide a newer usage stamp.
		if err := conn.QueryRowContext(ctx, usageCursorSQL).Scan(&usage); err != nil {
			return fmt.Errorf("read usage cursor: %w", err)
		}
		if err := conn.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&cursor); err != nil {
			return fmt.Errorf("read change cursor: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return cursor, usage, nil
}

func (s *Storage) withReadConnection(ctx context.Context, read func(*sql.Conn) error) error {
	deadline, _ := ctx.Deadline()
	return s.withBusyConnection(ctx, deadline, true, read)
}

// Pin the connection through restoration. PRAGMA busy_timeout applies to the
// whole connection, including later writes in the same API session. The driver
// also interrupts each busy wait on ctx.Done, even after earlier statements
// have consumed part of this budget.
func (s *Storage) withBusyConnection(ctx context.Context, deadline time.Time, capOnly bool, use func(*sql.Conn) error) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline.IsZero() {
		return use(conn)
	}
	previous, err := connectionBusyTimeout(ctx, conn)
	if err != nil {
		return err
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return context.DeadlineExceeded
	}
	if capOnly && previous <= remaining {
		return use(conn)
	}
	defer restoreBusyTimeout(ctx, conn, previous, &err)
	if err := setBusyTimeout(ctx, conn, remaining); err != nil {
		return err
	}
	return use(conn)
}

func (s *Storage) transact(ctx context.Context, readOnly bool, fn func(records) error) error {
	if s.inspection != nil {
		if !readOnly {
			return errors.New("cannot write during workspace inspection")
		}
		return withCurrentReadOnlyDatabase(ctx, *s.inspection, "workspace", 100, fn)
	}
	if !readOnly && s.lifecycleSink != nil {
		return s.transactWithLifecycle(ctx, fn)
	}
	if _, bounded := ctx.Deadline(); readOnly && bounded {
		return s.withReadConnection(ctx, func(conn *sql.Conn) error {
			return transactOn(ctx, conn.BeginTx, true, fn)
		})
	}
	if readOnly || s.trial == nil && !s.skipCheckpoint {
		return transactOn(ctx, s.db.BeginTx, readOnly, fn)
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return transactOn(ctx, s.beginOn(conn), false, fn)
}

func (s *Storage) beginOn(conn *sql.Conn) func(context.Context, *sql.TxOptions) (*sql.Tx, error) {
	return func(ctx context.Context, options *sql.TxOptions) (*sql.Tx, error) {
		if s.skipCheckpoint && !options.ReadOnly {
			s.restartGrownLog(ctx, conn)
		}
		if s.trial != nil && !options.ReadOnly {
			return s.trial.beginWrite(ctx, conn)
		}
		return conn.BeginTx(ctx, options)
	}
}

// logRestartReserve is the time a write must have left to copy a grown log
// first. With less, the log waits for a later write.
const logRestartReserve = 250 * time.Millisecond

// restartGrownLog lets the write that follows start a log over walLimit from
// its beginning; its commit then trims the file to journal_size_limit. A store
// that only capture opens write to has no other way back: each open builds the
// log's index anew and forgets what earlier automatic checkpoints copied.
//
// PASSIVE waits for nobody and never takes the write lock, so it cannot make
// another hook's zero-wait write busy, as TRUNCATE would. If a reader or
// another checkpoint is in the way, the log grows on and a later write tries
// again. No outcome here may fail the write.
func (s *Storage) restartGrownLog(ctx context.Context, conn *sql.Conn) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < logRestartReserve {
		return
	}
	// The log lies beside the file a database link leads to.
	path, err := filepath.EvalSymlinks(s.path)
	if err != nil {
		return
	}
	if log, err := os.Stat(path + "-wal"); err != nil || log.Size() <= walLimit {
		return
	}
	// A trial store changes its database only after the daily backup. When that
	// fails, the write meets the same error and reports it.
	if s.trial != nil && s.trial.ensure(ctx, conn) != nil {
		return
	}
	storagePhase("checkpoint")
	_, _ = conn.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
}

func transactOn(ctx context.Context, begin func(context.Context, *sql.TxOptions) (*sql.Tx, error), readOnly bool, fn func(records) error) error {
	if !readOnly {
		storagePhase("write")
		defer storagePhase("write-end")
	}
	// modernc uses plain BEGIN for ReadOnly even with _txlock=immediate.
	failed := func(phase string, err error) error {
		// Once ctx is done, database/sql rolls back by itself. What comes next
		// finds the transaction over, and the reason is the end of ctx.
		if errors.Is(err, sql.ErrTxDone) && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil && !readOnly && ctx.Value(hookWritePhaseKey{}) == true {
			return &HookWriteFailure{phase: phase, cause: err}
		}
		return err
	}
	var tx *sql.Tx
	release := func() {}
	defer func() { release() }()
	// A transaction that never began has read and written nothing.
	if err := patiently(ctx, func() (err error) {
		if !readOnly {
			// Stopped in the write, this process would keep the store locked. A
			// Ctrl-Z counts again between two tries.
			release = sys.HoldSuspend()
		}
		if tx, err = begin(ctx, &sql.TxOptions{ReadOnly: readOnly}); err != nil {
			release()
			release = func() {}
		}
		return err
	}); err != nil {
		return failed("begin", err)
	}
	defer tx.Rollback()
	if err := fn(records{ctx: ctx, tx: tx, readOnly: readOnly}); err != nil {
		return failed("-", err)
	}
	if !readOnly {
		storagePhase("commit")
	}
	return failed("commit", tx.Commit())
}

func (r records) exec(query string, args ...any) (sql.Result, error) {
	if r.readOnly {
		return nil, errors.New("storage mutation requires a write transaction")
	}
	return r.tx.ExecContext(r.ctx, query, args...)
}

func (r records) one(query string, args ...any) *sql.Row {
	return r.tx.QueryRowContext(r.ctx, query, args...)
}

func (r records) query(query string, args ...any) (*sql.Rows, error) {
	return r.tx.QueryContext(r.ctx, query, args...)
}

type scanner interface{ Scan(...any) error }

func optional[T any](value *T, err error) (*T, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return value, err
}

func safeTime(ms uint64) bool {
	return ms > 0 && core.ValidJSSafeInteger(ms)
}

func storedTimestamp(ms uint64) (string, error) {
	if !safeTime(ms) {
		return "", errors.New("storage timestamp must be a positive safe integer")
	}
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z"), nil
}

func scanRows[T any](r records, query string, decode func(scanner) (T, error), args ...any) ([]T, error) {
	rows, err := r.query(query, args...)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, decode)
}

func collectRows[T any](rows *sql.Rows, decode func(scanner) (T, error)) ([]T, error) {
	defer rows.Close()
	result := make([]T, 0)
	for rows.Next() {
		data, err := decode(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, data)
	}
	return result, rows.Err()
}
