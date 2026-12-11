package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"modernc.org/sqlite"
)

type trialBackupGate struct {
	path     string
	source   os.FileInfo
	validate func(context.Context, *sql.Tx) error
	day      atomic.Pointer[string]
}

func newTrialBackupGate(path string, validate func(context.Context, *sql.Tx) error) (*trialBackupGate, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) {
		return nil, errors.New("trial database must be an existing user-owned regular file")
	}
	gate := &trialBackupGate{path: path, source: info, validate: validate}
	if err := gate.checkSidecars(); err != nil {
		return nil, err
	}
	return gate, nil
}

func trialDay() string { return time.Now().UTC().Format(time.DateOnly) }

func (g *trialBackupGate) checkpointAllowed() bool {
	if g == nil {
		return true
	}
	day := g.day.Load()
	return day != nil && *day == trialDay()
}

func (g *trialBackupGate) beginWrite(ctx context.Context, conn *sql.Conn) (*sql.Tx, error) {
	if err := g.ensure(ctx, conn); err != nil {
		return nil, fmt.Errorf("trial write requires a daily SQLite backup: %w", err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Another process may have changed the schema since the backup snapshot.
	if err := g.validate(ctx, tx); err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err := g.checkSource(); err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	return tx, nil
}

func (g *trialBackupGate) ensure(ctx context.Context, conn *sql.Conn) error {
	day := trialDay()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := g.checkSource(); err != nil {
		return err
	}
	if completed := g.day.Load(); completed != nil && *completed == day {
		return nil
	}
	lock, err := openHookLock(g.path + ".pre-go.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	locked, err := sys.TryLockExclusive(lock)
	if err != nil {
		return err
	}
	if !locked {
		return &BusyError{cause: errors.New("another process is preparing the trial backup")}
	}
	if err := g.checkSource(); err != nil {
		return err
	}
	if err := g.ensureDailyFile(ctx, conn, day); err != nil {
		return err
	}
	g.day.Store(&day)
	return nil
}

func (g *trialBackupGate) checkSource() error {
	info, err := os.Lstat(g.path)
	if err != nil {
		return err
	}
	if !os.SameFile(g.source, info) {
		return errors.New("trial database file changed")
	}
	return g.checkSidecars()
}

func (g *trialBackupGate) checkSidecars() error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		info, err := os.Lstat(g.path + suffix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) {
			return fmt.Errorf("trial database %s sidecar is not a user-owned regular file", suffix)
		}
	}
	return nil
}

func (g *trialBackupGate) ensureDailyFile(ctx context.Context, conn *sql.Conn, day string) error {
	root, err := os.OpenRoot(filepath.Dir(g.path))
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(g.path) + ".pre-go-" + day + ".sqlite"
	_, err = root.Lstat(name)
	if err == nil {
		// Reopen the published file independently of its parent database.
		if err := validateTrialBackup(ctx, root, name, g.source, g.validate); err != nil {
			return err
		}
		return syncTrialBackupDirectory(root)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	var suffix [12]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := fmt.Sprintf(".%s-%x.tmp", name, suffix)
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	info, statErr := file.Stat()
	if err := errors.Join(statErr, file.Close()); err != nil {
		return err
	}

	// A deferred read on the pinned connection fixes the WAL snapshot for
	// all online backup page steps. This happens before BEGIN IMMEDIATE.
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := g.validate(ctx, tx); err != nil {
		return err
	}
	if err := copyTrialBackup(ctx, conn, filepath.Join(root.Name(), tmp)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := g.checkSource(); err != nil {
		return err
	}
	if err := validateTrialBackup(ctx, root, tmp, g.source, g.validate); err != nil {
		return err
	}
	file, err = root.Open(tmp)
	if err != nil {
		return err
	}
	actual, err := file.Stat()
	if err == nil && !os.SameFile(info, actual) {
		err = errors.New("temporary trial backup was replaced")
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	// Link is atomic and refuses an existing destination.
	if err := root.Link(tmp, name); err != nil {
		return err
	}
	return syncTrialBackupDirectory(root)
}

func copyTrialBackup(ctx context.Context, conn *sql.Conn, path string) error {
	return onlineBackup(ctx, conn, path, standaloneTrialBackup)
}

// onlineBackup copies conn's database into the new file at path through
// SQLite's online backup API, then lets finish set the copy's journal mode.
func onlineBackup(ctx context.Context, conn *sql.Conn, path string, finish func(context.Context, driver.Conn) error) error {
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=synchronous(FULL)"}
	dst, err := sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return err
	}
	return conn.Raw(func(driverConn any) error {
		backuper, ok := driverConn.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("SQLite driver has no online backup API")
		}
		backup, err := backuper.NewBackup(dst)
		if err != nil {
			return err
		}
		for {
			if err := ctx.Err(); err != nil {
				return errors.Join(err, backup.Finish())
			}
			more, err := backup.Step(128)
			if err != nil {
				return errors.Join(err, backup.Finish())
			}
			if !more {
				target, err := backup.Commit()
				if err != nil {
					return err
				}
				return errors.Join(finish(ctx, target), target.Close())
			}
		}
	})
}

// SQLite may copy a WAL-mode header into the destination. Normalize the
// private snapshot's own journal mode so a stock read-only restore can open
// it without creating or consulting any sidecar.
func standaloneTrialBackup(ctx context.Context, target driver.Conn) error {
	query, ok := target.(driver.QueryerContext)
	if !ok {
		return errors.New("SQLite backup connection has no query API")
	}
	rows, err := query.QueryContext(ctx, "PRAGMA journal_mode=DELETE", nil)
	if err != nil {
		return err
	}
	var values [1]driver.Value
	err = rows.Next(values[:])
	if err == nil && values[0] != "delete" {
		err = errors.New("SQLite trial backup could not leave WAL mode")
	}
	return errors.Join(err, rows.Close())
}

func validateTrialBackup(ctx context.Context, root *os.Root, name string, source os.FileInfo,
	validate func(context.Context, *sql.Tx) error) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 ||
		!sys.FileOwnedByEffectiveUser(info) || os.SameFile(source, info) {
		return errors.New("trial backup must be a distinct private regular file")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := root.Lstat(name + suffix); !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(errors.New("trial backup must be a standalone SQLite snapshot"), err)
		}
	}
	dsn := url.URL{Scheme: "file", Path: filepath.Join(root.Name(), name), RawQuery: "mode=ro&immutable=1"}
	path, err := sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return err
	}
	return readOnlySQLiteSnapshot(ctx, path, func(tx *sql.Tx) error {
		var check string
		if err := tx.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); err != nil {
			return err
		}
		if check != "ok" {
			return errors.New("trial backup failed SQLite quick_check")
		}
		return validate(ctx, tx)
	})
}

func syncTrialBackupDirectory(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
