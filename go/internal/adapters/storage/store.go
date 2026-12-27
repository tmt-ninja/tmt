package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	// ReadTimeout bounds contention across one API read, including first open.
	ReadTimeout = busyTimeout
	busyTimeout = 5 * time.Second
	walAttempt  = 50 * time.Millisecond
	walRetry    = 10 * time.Millisecond
	walLimit    = 4 * 1024 * 1024
)

// Storage owns one SQLite connection at a time for one tmt-go invocation.
type Storage struct {
	inspection     *home.Root
	db             *sql.DB
	path           string
	skipCheckpoint bool
	hookAllowance  time.Time
	trial          *trialBackupGate
	lifecycleSink  func([]core.LifecycleObservation)
	closeOnce      sync.Once
	closeErr       error
}

// BusyError reports a bounded SQLite wait that ended in contention.
type BusyError struct{ cause error }

func (e *BusyError) Error() string   { return "storage is busy" }
func (e *BusyError) Unwrap() error   { return e.cause }
func (e *BusyError) Retryable() bool { return true }

// Native deadline diagnostics use a private, per-run Unix socket. A deadline's
// stacks, and the runtime's own fatal dump, are copied there because an extension
// can capture Core's stderr. Never send SQL, paths or command data in a phase marker.
var debugStorage = sync.OnceValue(func() func(string) {
	path := os.Getenv("TMT_TEST_STORAGE_TRACE")
	if path == "" || os.Getenv("TMT_TEST_ROOT") == "" {
		return nil
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil || !dir.IsDir() || dir.Mode().Perm() != 0o700 || !sys.FileOwnedByEffectiveUser(dir) {
		return nil
	}
	socket, err := os.Lstat(path)
	if err != nil || socket.Mode()&os.ModeSocket == 0 || !sys.FileOwnedByEffectiveUser(socket) {
		return nil
	}
	conn, err := net.DialTimeout("unix", path, 10*time.Millisecond)
	if err != nil {
		return nil
	}
	if file, err := conn.(*net.UnixConn).File(); err == nil {
		_ = debug.SetCrashOutput(file, debug.CrashOptions{})
		_ = file.Close()
	}
	process.DumpStacksOnQuit(conn)
	var count atomic.Uint32
	return func(phase string) {
		if count.Add(1) <= 256 {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Millisecond))
			_, _ = fmt.Fprintf(conn, "%d %s\n", os.Getpid(), phase)
		}
	}
})

func storagePhase(phase string) {
	if emit := debugStorage(); emit != nil {
		emit(phase)
	}
}

// Upgrade brings an existing store to this version's schema, as every command
// that opens it does. A command that otherwise only reads runs it first, or it
// fails when it is the first one after an upgrade. A missing store stays so.
func Upgrade(ctx context.Context, root home.Root) error {
	if _, err := os.Stat(root.Database); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	store, err := Open(ctx, root)
	if err != nil {
		return err
	}
	return store.Close()
}

func Open(ctx context.Context, root home.Root) (store *Storage, err error) {
	err = patiently(ctx, func() (err error) {
		store, err = openStorage(ctx, root, sys.AvailableFilesystemBytes)
		return err
	})
	return store, err
}

func openStorage(ctx context.Context, root home.Root, available func(string) (uint64, error)) (*Storage, error) {
	storagePhase("open")
	defer sys.HoldSuspend()()
	if !filepath.IsAbs(root.Dir) || !home.IsDatabaseOf(root.Dir, root.Database) {
		return nil, errors.New("invalid tmt-go database path")
	}
	if root.TrialNative {
		store, err := openTrialStorage(ctx, root)
		if err != nil {
			return nil, err
		}
		store.lifecycleSink = ports.LifecycleCaptureSink(ctx)
		return store, nil
	}
	if err := secureDirectory(root.Dir); err != nil {
		return nil, fmt.Errorf("secure storage directory: %w", err)
	}
	if err := createDatabase(root.Database); err != nil {
		return nil, fmt.Errorf("admit storage database: %w", err)
	}
	db, err := openSQLite(root.Database)
	if err != nil {
		return nil, fmt.Errorf("open storage: %w", err)
	}
	if err := prepareStorage(ctx, db, root.Database, available); err != nil {
		cause := errors.Join(withWayBack(err, root.Database), db.Close())
		if isBusy(err) {
			return nil, &BusyError{cause: cause}
		}
		return nil, cause
	}
	return &Storage{db: db, path: root.Database, lifecycleSink: ports.LifecycleCaptureSink(ctx)}, nil
}

func coreSQLiteDSN(path string) url.URL {
	dsn := url.URL{Scheme: "file", Path: path}
	params := url.Values{"_txlock": {"immediate"}}
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeout.Milliseconds()))
	params.Add("_pragma", "foreign_keys(ON)")
	params.Add("_pragma", fmt.Sprintf("journal_size_limit(%d)", walLimit))
	dsn.RawQuery = params.Encode()
	return dsn
}

func openSQLite(path string) (*sql.DB, error) {
	name, err := sqliteopen.ConfigureDSN(coreSQLiteDSN(path), sqliteopen.Options{NoCheckpointOnClose: true})
	if err != nil {
		return nil, err
	}
	return openCorePool(name)
}

// The driver executes DSN pragmas with a background context. Setting
// synchronous reads the database header, so an exclusive lock can otherwise
// spend the entire default timeout before the first contextual query.
// Configure every physical connection, including pool replacements.
type coreConnector struct{ driver.Connector }

func (c coreConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	exec, ok := conn.(driver.ExecerContext)
	if !ok {
		return nil, errors.Join(errors.New("SQLite driver lacks contextual execution"), conn.Close())
	}
	if _, err := exec.ExecContext(ctx, "PRAGMA synchronous(NORMAL)", nil); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return conn, nil
}

func openCorePool(name string) (*sql.DB, error) {
	base, err := sqlite.NewConnector(name)
	if err != nil {
		return nil, err
	}
	return singleConnectionPool(sql.OpenDB(coreConnector{base})), nil
}

func openSQLitePool(name string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return nil, err
	}
	return singleConnectionPool(db), nil
}

func singleConnectionPool(db *sql.DB) *sql.DB {
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db
}

func prepareStorage(ctx context.Context, db *sql.DB, path string, available func(string) (uint64, error)) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open storage connection: %w", err)
	}
	defer conn.Close()
	storagePhase("wal")
	if err := configureWAL(ctx, conn); err != nil {
		return err
	}
	if err := checkFTS5(ctx, conn); err != nil {
		return fmt.Errorf("SQLite runtime does not provide FTS5: %w", err)
	}
	storagePhase("history")
	if err := migrateStore(ctx, conn, path, SchemaVersion, available); err != nil {
		return err
	}
	if err := provisionMissingHookQueue(ctx, conn, path); err != nil {
		return err
	}
	storagePhase("secure")
	return secureDatabaseFiles(path)
}

// Check registration on this connection without creating temporary tables on
// every CLI invocation. ObserveProbe also exercises table creation.
func checkFTS5(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, "PRAGMA module_list")
	if err != nil {
		return err
	}
	defer rows.Close()
	var name string
	for rows.Next() {
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == "fts5" {
			return rows.Close()
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return errors.New("fts5 module is not registered")
}

func configureWAL(ctx context.Context, conn *sql.Conn) (err error) {
	defer func() {
		err = errors.Join(err, setBusyTimeout(context.WithoutCancel(ctx), conn, busyTimeout))
	}()
	deadline := time.Now().Add(busyTimeout)
	for {
		if err := setBusyTimeout(ctx, conn, min(walAttempt, time.Until(deadline))); err != nil {
			return err
		}
		var mode string
		err := conn.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode)
		if err == nil {
			if mode != "wal" {
				return fmt.Errorf("SQLite could not enable WAL (journal mode %q)", mode)
			}
			return nil
		}
		if !isBusy(err) || time.Until(deadline) <= 0 {
			return fmt.Errorf("configure WAL: %w", err)
		}
		timer := time.NewTimer(min(walRetry, time.Until(deadline)))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("configure WAL: %w", err)
		}
	}
}

func connectionBusyTimeout(ctx context.Context, conn *sql.Conn) (time.Duration, error) {
	var ms int
	err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&ms)
	return time.Duration(ms) * time.Millisecond, err
}

func restoreBusyTimeout(ctx context.Context, conn *sql.Conn, previous time.Duration, err *error) {
	if resetErr := setBusyTimeout(context.WithoutCancel(ctx), conn, previous); resetErr != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		*err = errors.Join(*err, resetErr)
	}
}

func setBusyTimeout(ctx context.Context, conn *sql.Conn, wait time.Duration) error {
	ms := max(0, wait.Milliseconds())
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", ms)); err != nil {
		return fmt.Errorf("configure busy timeout: %w", err)
	}
	return nil
}

// IsBusy reports SQLite contention, including a bounded wait wrapped in BusyError.
func IsBusy(err error) bool {
	var busy *BusyError
	return errors.As(err, &busy) || isBusy(err)
}

func isBusy(err error) bool {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return false
	}
	code := failure.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

// Problem says in one sentence what a store's error is, and whether another
// process has the store locked.
func Problem(err error) (cause string, locked bool) {
	code := 0
	if failure := (*sqlite.Error)(nil); errors.As(err, &failure) {
		code = failure.Code() & 0xff
	}
	switch {
	// SQLite gives up with PROTOCOL while another process holds the WAL index.
	case IsBusy(err), code == sqlite3.SQLITE_PROTOCOL:
		return "Another process holds the store locked.", true
	case IsNotWritable(err):
		return "Access to the store was refused.", false
	case code == sqlite3.SQLITE_CORRUPT, code == sqlite3.SQLITE_NOTADB:
		return "The store's file is damaged.", false
	}
	return "Cause: " + strings.ReplaceAll(err.Error(), "\n", "; ") + ".", false
}

// IsNotWritable reports an OS or SQLite denial of storage writes.
func IsNotWritable(err error) bool {
	if errors.Is(err, fs.ErrPermission) || sys.IsReadOnlyFilesystem(err) {
		return true
	}
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return false
	}
	code := failure.Code()
	switch code & 0xff {
	case sqlite3.SQLITE_READONLY, sqlite3.SQLITE_PERM:
		return true
	}
	return code == sqlite3.SQLITE_IOERR_SHMOPEN || code == sqlite3.SQLITE_IOERR_SHMSIZE
}

func (s *Storage) Close() error {
	if s.inspection != nil {
		return nil
	}
	s.closeOnce.Do(func() {
		defer sys.HoldSuspend()()
		if !s.skipCheckpoint && s.trial.checkpointAllowed() {
			storagePhase("checkpoint")
			s.closeErr = s.checkpoint()
		}
		storagePhase("close")
		s.closeErr = errors.Join(s.closeErr, s.db.Close())
		storagePhase("closed")
	})
	return s.closeErr
}

func (s *Storage) checkpoint() error {
	if s.trial != nil {
		if err := s.trial.checkSource(); err != nil {
			return err
		}
	}
	if err := checkpointSQLite(s.db); err != nil {
		return err
	}
	if s.trial != nil {
		return nil
	}
	return secureDatabaseFiles(s.path)
}

func checkpointSQLite(db *sql.DB) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire close checkpoint connection: %w", err)
	}
	defer conn.Close()
	if err := setBusyTimeout(ctx, conn, 0); err != nil {
		return err
	}
	// The explicit checkpoint follows the native no-wait policy.
	var busy, logFrames, copied int
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &copied); err != nil {
		return fmt.Errorf("checkpoint storage: %w", err)
	}
	return nil
}

func secureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o200 == 0 {
		return &fs.PathError{Op: "admit data directory", Path: path, Err: fs.ErrPermission}
	}
	return os.Chmod(path, 0o700)
}

func createDatabase(path string) error {
	if err := secureDatabaseFiles(path); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return secureDatabaseFiles(path)
	}
	if err != nil {
		return err
	}
	return file.Close()
}

func secureDatabaseFiles(path string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		name := path + suffix
		info, err := os.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return &fs.PathError{Op: "admit database file", Path: name, Err: fs.ErrInvalid}
		}
		if info.Mode().Perm() != 0o600 {
			if err := os.Chmod(name, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}
