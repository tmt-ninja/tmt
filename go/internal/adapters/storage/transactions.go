package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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
	err := s.transact(ctx, false, func(r records) error { return fn(r) })
	if fault, ok := err.(*HookWriteFailure); ok {
		fault.allowanceSpent = !s.hookAllowance.IsZero() && !time.Now().Before(s.hookAllowance)
	}
	return err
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

// Pin the connection through restoration. PRAGMA busy_timeout applies to the
// whole connection, including later writes in the same API session. The driver
// also interrupts each busy wait on ctx.Done, even after earlier statements
// have consumed part of this budget.
func (s *Storage) withReadConnection(ctx context.Context, read func(*sql.Conn) error) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, ok := ctx.Deadline()
	if !ok {
		return read(conn)
	}
	previous, err := connectionBusyTimeout(ctx, conn)
	if err != nil {
		return err
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return context.DeadlineExceeded
	}
	if previous <= remaining {
		return read(conn)
	}
	defer restoreBusyTimeout(ctx, conn, previous, &err)
	if err := setBusyTimeout(ctx, conn, remaining); err != nil {
		return err
	}
	return read(conn)
}

func (s *Storage) transact(ctx context.Context, readOnly bool, fn func(records) error) error {
	if !readOnly && s.lifecycleSink != nil {
		return s.transactWithLifecycle(ctx, fn)
	}
	if _, bounded := ctx.Deadline(); readOnly && bounded {
		return s.withReadConnection(ctx, func(conn *sql.Conn) error {
			return transactOn(ctx, conn.BeginTx, true, fn)
		})
	}
	if readOnly || s.trial == nil {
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
		if s.trial != nil && !options.ReadOnly {
			return s.trial.beginWrite(ctx, conn)
		}
		return conn.BeginTx(ctx, options)
	}
}

func transactOn(ctx context.Context, begin func(context.Context, *sql.TxOptions) (*sql.Tx, error), readOnly bool, fn func(records) error) error {
	// modernc uses plain BEGIN for ReadOnly even with _txlock=immediate.
	failed := func(phase string, err error) error {
		if err != nil && !readOnly && ctx.Value(hookWritePhaseKey{}) == true {
			return &HookWriteFailure{phase: phase, cause: err}
		}
		return err
	}
	tx, err := begin(ctx, &sql.TxOptions{ReadOnly: readOnly})
	if err != nil {
		return failed("begin", err)
	}
	defer tx.Rollback()
	if err := fn(records{ctx: ctx, tx: tx, readOnly: readOnly}); err != nil {
		return failed("-", err)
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
