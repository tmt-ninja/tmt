package extstate

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
)

// Store is a migrated SQLite database in a Layout, shared with native
// writers of the same file (tmt-extension-state Store): same migration
// table, WAL, write wait and refusals.

// NewerStoreReason marks a store written by a newer binary.
const NewerStoreReason = "store is newer than this binary; use the newer binary"

// Migration is one named schema step; history must be a declared prefix.
type Migration struct{ Name, SQL string }

type Store struct {
	path, retry string
	db          *sql.DB
	conn        *sql.Conn
	wal         bool
}

// Newer reports a store a newer binary migrated.
func (e *Error) Newer() bool { return e.Reason == NewerStoreReason }

// MayNotBeSaved reports a failure after which the change may be saved.
func (e *Error) MayNotBeSaved() bool { return e.Uncertain || e.Timeout && e.MaybeSaved }

var sqliteSuffix = regexp.MustCompile(`( \(\d+\))?( \(SQLITE_[A-Z_]+\))?$`)

// SQLiteText is a SQLite error's message without the driver's code
// suffixes, as rusqlite prints it.
func SQLiteText(err error) string { return sqliteText(err) }

func sqliteText(err error) string {
	var failure *sqlite.Error
	if errors.As(err, &failure) {
		return sqliteSuffix.ReplaceAllString(failure.Error(), "")
	}
	return err.Error()
}

type sqliteFailure struct{ err error }

func (f sqliteFailure) Error() string { return sqliteText(f.err) }
func (f sqliteFailure) Unwrap() error { return f.err }

func sqliteError(path, operation string, err error) *Error {
	return &Error{Path: path, Operation: operation, Err: sqliteFailure{err}}
}

func busy(err error) bool {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return false
	}
	code := failure.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

func lockError(path, retry, operation string, uncertain bool, err error) *Error {
	if busy(err) {
		return &Error{Path: path, Operation: operation, Retry: retry, Err: sqliteFailure{err}, Timeout: true, MaybeSaved: uncertain}
	}
	return sqliteError(path, operation, err)
}

func admitExistingFile(path, operation string) (bool, *Error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ioError(path, operation, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return false, ioError(path, operation, symlinkRefusal(path))
	}
	print, err := fingerprintPath(path)
	if errors.Is(err, fs.ErrNotExist) {
		// Another process removed it after the lookup above (a rollback
		// journal lives for one commit): the file is absent, as if the
		// lookup had come later.
		return false, nil
	}
	if err != nil {
		return false, ioError(path, operation, err)
	}
	if !info.Mode().IsRegular() || !owned(print, 0o600) {
		return false, &Error{Path: path, Reason: "state must have the required owner, mode and regular-file type"}
	}
	return true, nil
}

func secureSidecars(path string) *Error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := admitExistingFile(path+suffix, "admit SQLite sidecar"); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) setBusy(ctx context.Context, wait time.Duration, operation string) *Error {
	if _, err := s.conn.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.FormatInt(wait.Milliseconds(), 10)); err != nil {
		return sqliteError(s.path, operation, err)
	}
	return nil
}

// OpenStore opens or creates name in the layout and applies the migrations.
func OpenStore(ctx context.Context, layout *Layout, name string, migrations []Migration, retry string) (*Store, error) {
	path, err := layout.path(name)
	if err != nil {
		return nil, admission(layout.Directory+"/"+name, err)
	}
	seen := map[string]bool{}
	for _, migration := range migrations {
		if migration.Name == "" || migration.SQL == "" || seen[migration.Name] {
			return nil, &Error{Path: path, Reason: "migrations must be uniquely named and the exact retry must be supplied"}
		}
		seen[migration.Name] = true
	}
	if retry == "" {
		return nil, &Error{Path: path, Reason: "migrations must be uniquely named and the exact retry must be supplied"}
	}
	if _, err := admitLayout(layout.Directory, nil); err != nil {
		return nil, admission(path, err)
	}
	exists, serr := admitExistingFile(path, "admit state path")
	if serr != nil {
		return nil, serr
	}
	if !exists {
		file, err := layout.createFile(name)
		if err != nil {
			return nil, admission(path, err)
		}
		file.Close()
	}
	if serr := secureSidecars(path); serr != nil {
		return nil, serr
	}
	dsn, err := sqliteopen.ConfigureDSN(url.URL{Scheme: "file", Path: path}, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return nil, sqliteError(path, "open store", err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, sqliteError(path, "open store", err)
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, sqliteError(path, "open store", err)
	}
	store := &Store{path: path, retry: retry, db: db, conn: conn, wal: true}
	if err := store.open(ctx, migrations); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) open(ctx context.Context, migrations []Migration) error {
	if _, err := s.conn.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return sqliteError(s.path, "enable foreign keys", err)
	}
	// A concurrent first opener may be creating the store; wait for it.
	if err := s.setBusy(ctx, WriteWait, "configure admission wait"); err != nil {
		return err
	}
	// Refuse unrecognized or future history before changing the journal mode.
	if _, err := s.migrationStart(ctx, migrations); err != nil {
		return err
	}
	if err := s.configureWAL(ctx); err != nil {
		return err
	}
	if _, err := s.conn.ExecContext(ctx, "PRAGMA synchronous = NORMAL"); err != nil {
		return sqliteError(s.path, "configure synchronous policy", err)
	}
	if err := s.migrate(ctx, migrations); err != nil {
		return err
	}
	if err := secureSidecars(s.path); err != nil {
		return err
	}
	return nil
}

func (s *Store) configureWAL(ctx context.Context) error {
	deadline := time.Now().Add(WriteWait)
	for {
		if err := s.setBusy(ctx, min(time.Until(deadline), 50*time.Millisecond), "configure WAL wait"); err != nil {
			return err
		}
		var mode string
		err := s.conn.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode)
		if err == nil {
			if mode != "wal" {
				return &Error{Path: s.path, Reason: "SQLite did not enable WAL"}
			}
			if err := s.setBusy(ctx, WriteWait, "configure write wait"); err != nil {
				return err
			}
			return nil
		}
		remaining := time.Until(deadline)
		if !busy(err) || remaining <= 0 {
			return lockError(s.path, s.retry, "configure WAL", false, err)
		}
		time.Sleep(min(remaining, 10*time.Millisecond))
		if !time.Now().Before(deadline) {
			return lockError(s.path, s.retry, "configure WAL", false, err)
		}
	}
}

// queryer is a connection or its transaction.
type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) migrationStart(ctx context.Context, migrations []Migration) (int, error) {
	return migrationStart(ctx, s.conn, s.path, migrations)
}

func migrationStart(ctx context.Context, q queryer, path string, migrations []Migration) (int, error) {
	// One statement is one snapshot: a concurrent first opener cannot appear between two reads.
	var history, existing bool
	if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='_tmt_state_migrations'), "+
		"EXISTS(SELECT 1 FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*')").Scan(&history, &existing); err != nil {
		return 0, sqliteError(path, "read migration history", err)
	}
	if !history {
		if existing {
			return 0, &Error{Path: path, Reason: "store has no recognized migration history; it was not changed"}
		}
		return -1, nil
	}
	rows, err := q.QueryContext(ctx, "SELECT version,name,sql FROM _tmt_state_migrations ORDER BY version")
	if err != nil {
		return 0, sqliteError(path, "read migration history", err)
	}
	defer rows.Close()
	count := 0
	matches := true
	for rows.Next() {
		var version int64
		var name, text string
		if err := rows.Scan(&version, &name, &text); err != nil {
			return 0, sqliteError(path, "decode migration history", err)
		}
		if count >= len(migrations) {
			count++
			continue
		}
		matches = matches && version == int64(count+1) && name == migrations[count].Name && text == migrations[count].SQL
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, sqliteError(path, "decode migration history", err)
	}
	if count > len(migrations) {
		return 0, &Error{Path: path, Reason: NewerStoreReason}
	}
	if !matches {
		return 0, &Error{Path: path, Reason: "store migration history is not the declared prefix; it was not changed"}
	}
	return count, nil
}

// transaction runs work in BEGIN IMMEDIATE (or a read snapshot) on the
// store's one connection.
type Tx struct {
	conn *sql.Conn
	ctx  context.Context
}

// IsNoRows reports whether scanning a single-row query found no match.
func IsNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func (t *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.conn.ExecContext(ctx, query, args...)
}
func (t *Tx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return t.conn.QueryRowContext(ctx, query, args...)
}
func (t *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.conn.QueryContext(ctx, query, args...)
}

func (s *Store) rollback() { s.conn.ExecContext(context.Background(), "ROLLBACK") }

func (s *Store) migrate(ctx context.Context, migrations []Migration) error {
	if err := s.setBusy(ctx, WriteWait, "configure write wait"); err != nil {
		return err
	}
	if _, err := s.conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return lockError(s.path, s.retry, "begin migration", false, err)
	}
	// The admission budget ends at BEGIN; COMMIT surfaces Busy at once.
	if err := s.setBusy(ctx, 0, "finish migration admission"); err != nil {
		s.rollback()
		return err
	}
	start, err := s.migrationStart(ctx, migrations)
	if err != nil {
		s.rollback()
		return err
	}
	if start < 0 {
		if _, err := s.conn.ExecContext(ctx, "CREATE TABLE _tmt_state_migrations(version INTEGER PRIMARY KEY, name TEXT NOT NULL, sql TEXT NOT NULL);"); err != nil {
			s.rollback()
			return sqliteError(s.path, "create migration history", err)
		}
		start = 0
	}
	for index := start; index < len(migrations); index++ {
		if _, err := s.conn.ExecContext(ctx, migrations[index].SQL); err != nil {
			s.rollback()
			return sqliteError(s.path, "apply migration", err)
		}
		if _, err := s.conn.ExecContext(ctx, "INSERT INTO _tmt_state_migrations(version,name,sql) VALUES(?,?,?)", int64(index+1), migrations[index].Name, migrations[index].SQL); err != nil {
			s.rollback()
			return sqliteError(s.path, "record migration", err)
		}
	}
	if _, err := s.conn.ExecContext(ctx, "COMMIT"); err != nil {
		s.rollback()
		return lockError(s.path, s.retry, "commit migration", true, err)
	}
	return nil
}

// Write runs change in one immediate transaction. Errors from change come
// back unwrapped and roll the transaction back.
func (s *Store) Write(ctx context.Context, change func(*Tx) error) error {
	start := time.Now()
	if err := s.setBusy(ctx, WriteWait, "configure write wait"); err != nil {
		return err
	}
	if _, err := s.conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return lockError(s.path, s.retry, "begin write", false, err)
	}
	if err := s.setBusy(ctx, 0, "finish write admission"); err != nil {
		s.rollback()
		return err
	}
	if err := change(&Tx{s.conn, ctx}); err != nil {
		s.rollback()
		return err
	}
	// Rollback-journal readers can hold SHARED through BEGIN IMMEDIATE; give
	// COMMIT only what remains of this write's window.
	wait := time.Duration(0)
	if !s.wal {
		wait = max(0, WriteWait-time.Since(start))
	}
	if err := s.setBusy(ctx, wait, "configure commit wait"); err != nil {
		s.rollback()
		return err
	}
	if _, err := s.conn.ExecContext(ctx, "COMMIT"); err != nil {
		s.rollback()
		return lockError(s.path, s.retry, "commit write", true, err)
	}
	return nil
}

// Read runs read in a query-only snapshot.
func (s *Store) Read(ctx context.Context, read func(*Tx) error) error {
	if err := s.setBusy(ctx, WriteWait, "configure read wait"); err != nil {
		return err
	}
	var queryOnly bool
	if err := s.conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		return sqliteError(s.path, "read connection policy", err)
	}
	if _, err := s.conn.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
		return sqliteError(s.path, "begin query-only snapshot", err)
	}
	result := func() error {
		if _, err := s.conn.ExecContext(ctx, "BEGIN"); err != nil {
			return sqliteError(s.path, "begin read snapshot", err)
		}
		if err := read(&Tx{s.conn, ctx}); err != nil {
			s.rollback()
			return err
		}
		if _, err := s.conn.ExecContext(ctx, "COMMIT"); err != nil {
			s.rollback()
			return sqliteError(s.path, "finish read snapshot", err)
		}
		return nil
	}()
	restore := "PRAGMA query_only = OFF"
	if queryOnly {
		restore = "PRAGMA query_only = ON"
	}
	if _, err := s.conn.ExecContext(context.WithoutCancel(ctx), restore); err != nil && result == nil {
		return sqliteError(s.path, "restore connection policy", err)
	}
	return result
}

// Close releases the connection.
func (s *Store) Close() error {
	return errors.Join(s.conn.Close(), s.db.Close())
}
