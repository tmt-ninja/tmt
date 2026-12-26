// Package digesthistory owns the Digest extension's private evidence database.
// It does not read the Core database.
package digesthistory

import (
	"context"
	"database/sql"
	"database/sql/driver"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	_ "modernc.org/sqlite"
)

const (
	pageCount = 8160
	fileLimit = 32 * 1024 * 1024
	writeWait = 5 * time.Second
)

// Nothing writes usage_minutes or the polling tables any more. They stay in the
// schema, on fresh stores too: binaries up to 5.0.0-alpha.899 check for them and
// would otherwise write the schema on every open, and their timers must still
// send. A later version may drop them, with a store version bump, once no such
// binary can still be running.
const pollingSchema = `
CREATE TABLE IF NOT EXISTS polling_key(id INTEGER PRIMARY KEY CHECK(id=1), secret BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS polling_events(
 rule TEXT NOT NULL, matcher TEXT NOT NULL, seat TEXT NOT NULL,
 driver TEXT NOT NULL, decision TEXT NOT NULL, at_ms INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS polling_age ON polling_events(at_ms);
CREATE INDEX IF NOT EXISTS polling_rule ON polling_events(rule,seat);`

var ErrInvalid = errors.New("invalid Digest history")

//go:embed schema.sql
var schema string

type Store struct {
	db       *sql.DB
	writable bool
	wait     time.Duration
}

func invalid(message string) error { return fmt.Errorf("%w: %s", ErrInvalid, message) }

func notPrivate() error {
	return invalid("History paths must be private regular files/directories without symlinks")
}

// Open resolves the Core-reported root, then admits only private descendants.
// Read-only opening never provisions files or upgrades an existing catalog.
func Open(ctx context.Context, root string, write bool) (*Store, error) {
	return openHistory(ctx, root, write, writeWait)
}

func openHistory(ctx context.Context, root string, write bool, wait time.Duration) (*Store, error) {
	defer sys.HoldSuspend()()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		if !write && errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	digestDir := filepath.Join(resolved, "digest")
	dir := filepath.Join(digestDir, "history")
	for _, name := range []string{digestDir, dir} {
		present, err := admitDirectory(name, write)
		if err != nil || !present {
			return nil, err
		}
	}
	path := filepath.Join(dir, "history.sqlite")
	if write {
		if err := reserveFile(path); err != nil {
			return nil, err
		}
	}
	present, err := admitFile(path, "History store exceeds its budget")
	if err != nil || !present {
		return nil, err
	}
	if _, err := admitFile(path+"-journal", "History journal exceeds its budget"); err != nil {
		return nil, err
	}
	db, err := openHistorySQLite(path, write)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = db.Close()
		}
	}()
	store := &Store{db: db, writable: write, wait: wait}
	if err := store.admitCatalog(ctx); err != nil {
		return nil, err
	}
	keep = true
	return store, nil
}

func (s *Store) Close() error { return s.db.Close() }

func admitDirectory(path string, write bool) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && write {
		if mkdirErr := os.Mkdir(path, 0700); mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) {
			return false, mkdirErr
		}
		info, err = os.Lstat(path)
	}
	if errors.Is(err, os.ErrNotExist) && !write {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return false, notPrivate()
	}
	return true, nil
}

func admitFile(path, sizeMessage string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return false, notPrivate()
	}
	if info.Size() > fileLimit {
		return false, invalid(sizeMessage)
	}
	return true, nil
}

func reserveFile(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, filepath.Base(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

func openHistorySQLite(path string, write bool) (*sql.DB, error) {
	params := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(100)"}}
	if write {
		params.Set("mode", "rw")
	}
	name, err := sqliteopen.ConfigureDSN(url.URL{Scheme: "file", Path: path, RawQuery: params.Encode()}, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return nil, err
	}
	// ConfigureDSN resolves the parent for call sites that own an admitted
	// linked parent. Digest permits links only above its own directory.
	configured, err := url.Parse(name)
	if err != nil || configured.Path != path {
		return nil, notPrivate()
	}
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func (s *Store) admitCatalog(ctx context.Context) error {
	var pageSize, version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		return err
	}
	if pageSize != 4096 {
		return invalid("Unsupported history page size")
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > 3 {
		return invalid("Unsupported history schema")
	}
	if version == 0 {
		var tables int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table'").Scan(&tables); err != nil {
			return err
		}
		if tables > 0 {
			return invalid("Unrecognized history store")
		}
	}
	if !s.writable {
		if version == 0 {
			return invalid("Unsupported history schema")
		}
		return nil
	}
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return err
	}
	if mode != "delete" {
		if _, err := s.db.ExecContext(ctx, "PRAGMA journal_mode=DELETE"); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d; PRAGMA synchronous=FULL", pageCount)); err != nil {
		return err
	}
	needsMigration := version < 3
	if !needsMigration {
		// Older v3 stores predated polling tables; check before skipping DDL.
		var tables int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('timer_runs','polling_key','polling_events')").Scan(&tables); err != nil {
			return err
		}
		needsMigration = tables != 3
	}
	if needsMigration {
		if err := s.write(ctx, func(conn *sql.Conn) error {
			if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
				return err
			}
			if version < 0 || version > 3 {
				return invalid("Unsupported history schema")
			}
			_, err := conn.ExecContext(ctx, schema+timerSchema+pollingSchema+"\nPRAGMA user_version=3")
			return err
		}); err != nil {
			return err
		}
	}
	var maximum int
	if err := s.db.QueryRowContext(ctx, "PRAGMA max_page_count").Scan(&maximum); err != nil {
		return err
	}
	if maximum > pageCount {
		return invalid("History store cannot fit its page budget")
	}
	return nil
}

// write spends one SQLite busy budget across admission and commit. Once
// admitted it runs the operation exactly once; a failed commit is not replayed.
func (s *Store) write(ctx context.Context, apply func(*sql.Conn) error) error {
	defer sys.HoldSuspend()()
	if !s.writable {
		return invalid("History was opened read-only")
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	started := time.Now()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout=%d; BEGIN IMMEDIATE", s.wait.Milliseconds())); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}
	}()
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		return err
	}
	if err := apply(conn); err != nil {
		return err
	}
	remaining := max(0, (s.wait - time.Since(started)).Milliseconds())
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout=%d", remaining)); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "COMMIT")
	committed = err == nil
	return err
}
