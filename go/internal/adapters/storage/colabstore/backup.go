package colabstore

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type schemaBackup struct {
	version uint32
	name    string
}

func backupName(database string, version uint32) string {
	return filepath.Base(database) + ".pre-v" + strconv.FormatUint(uint64(version), 10) + ".bak"
}

func schemaBackups(path string) []schemaBackup {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return nil
	}
	prefix := filepath.Base(path) + ".pre-v"
	var backups []schemaBackup
	for _, entry := range entries {
		number, ok := strings.CutPrefix(entry.Name(), prefix)
		if !ok {
			continue
		}
		digits, ok := strings.CutSuffix(number, ".bak")
		parsed, err := strconv.ParseUint(digits, 10, 32)
		if ok && err == nil && entry.Name() == backupName(path, uint32(parsed)) {
			backups = append(backups, schemaBackup{uint32(parsed), entry.Name()})
		}
	}
	slices.SortFunc(backups, func(a, b schemaBackup) int {
		return cmp.Compare(b.version, a.version)
	})
	return backups
}

// snapshotBeforeMigration is called under BEGIN IMMEDIATE in DELETE mode.
// Read through SQLite so closing the source reader cannot discard the
// migration connection's POSIX lock. Hold the partial file's descriptor for
// the final sync, and publish only after SQLite closes the destination.
func snapshotBeforeMigration(ctx context.Context, path string, version uint32) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return &BackupError{Err: err}
	}
	defer dir.Close()
	target := backupName(path, version)
	partial := target + ".partial"
	if err := sys.UnlinkEntry(dir, partial, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return &BackupError{Err: err}
	}
	file, err := sys.OpenEntryNoFollow(dir, partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return &BackupError{Err: err}
	}
	defer file.Close()
	defer sys.UnlinkEntry(dir, partial, false)
	if err := snapshotSQLite(ctx, path, filepath.Join(filepath.Dir(path), partial)); err != nil {
		return &BackupError{Err: err}
	}
	if err := file.Sync(); err != nil {
		return &BackupError{Err: err}
	}
	if err := os.Rename(filepath.Join(filepath.Dir(path), partial), filepath.Join(filepath.Dir(path), target)); err != nil {
		return &BackupError{Err: err}
	}
	if err := dir.Sync(); err != nil {
		return &BackupError{Err: err}
	}
	return nil
}

func snapshotSQLite(ctx context.Context, source, target string) error {
	db, err := openColabSQLite(source, false)
	if err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return errors.Join(err, db.Close())
	}
	err = sqliteopen.OnlineBackup(ctx, conn, target, nil)
	return errors.Join(err, conn.Close(), db.Close())
}

// Keep the copy just taken plus the newest other copy. Backup cleanup follows
// the successful commit and cannot turn it into a failed open.
func tidySchemaBackups(path string, taken uint32) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return
	}
	defer dir.Close()
	keepOther := true
	for _, backup := range schemaBackups(path) {
		if backup.version == taken {
			continue
		}
		if keepOther {
			keepOther = false
			continue
		}
		_ = sys.UnlinkEntry(dir, backup.name, false)
	}
}

// Moment is a database as it was at one time, to copy while it is written.
type Moment = sqliteopen.Moment

// Hold keeps the store as it is now, to copy it while others go on writing.
func (s *Store) Hold(ctx context.Context) (*Moment, error) {
	return sqliteopen.Hold(ctx, s.path)
}

// HoldFile is Hold for a store that another process has open.
func HoldFile(ctx context.Context, path string) (*Moment, error) {
	return sqliteopen.Hold(ctx, path)
}
