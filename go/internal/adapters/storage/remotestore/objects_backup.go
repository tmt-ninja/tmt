package remotestore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type ObjectBackup struct {
	Path          string `json:"path"`
	Bytes         int64  `json:"bytes"`
	Objects       int64  `json:"objects"`
	SchemaVersion int    `json:"schemaVersion"`
}

var (
	ErrBackupSource      = errors.New("The Remote object ledger is missing, unsafe or unreadable.")
	ErrBackupDestination = errors.New("Use a new file in a private 0700 directory with no existing backup or partial file.")
	ErrBackupCopy        = errors.New("Could not copy the Remote object ledger.")
	ErrBackupIntegrity   = errors.New("The object backup failed its SQLite integrity or ledger check.")
	ErrBackupPublish     = errors.New("Could not sync or publish the object backup.")
)

// BackupObjects never opens remote.db or activates the object backend. A serving
// owner keeps its exclusive lease. When stopped, pin the existing lease so a
// new owner cannot initialize or recover the ledger during this read.
func BackupObjects(ctx context.Context, root, output string) (ObjectBackup, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	dir, path, err := openRemoteDirectory(root, false)
	if err != nil || dir == nil {
		return ObjectBackup{}, ErrBackupSource
	}
	defer dir.Close()
	lease, err := takeServeLease(dir, false)
	if err == nil {
		defer lease.Close()
	} else if !errors.Is(err, errAlreadyRun) {
		return ObjectBackup{}, ErrBackupSource
	}
	if err := checkObjectFiles(dir); err != nil {
		return ObjectBackup{}, ErrBackupSource
	}
	// A backup must never become a live SQLite sidecar.
	name := strings.ToLower(filepath.Base(output))
	if strings.HasPrefix(name, "objects.db-") || strings.HasPrefix(name, storeLeaf+"-") {
		source, err := dir.Stat()
		if err != nil {
			return ObjectBackup{}, ErrBackupSource
		}
		if target, err := os.Stat(filepath.Dir(output)); err == nil && os.SameFile(source, target) {
			return ObjectBackup{}, ErrBackupDestination
		}
	}
	db, err := openRemoteSQLite(ctx, path, "objects.db", true)
	if err != nil {
		return ObjectBackup{}, ErrBackupSource
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return ObjectBackup{}, ErrBackupSource
	}
	defer conn.Close()
	return publishObjectBackup(ctx, output, func(part string) error {
		return sqliteopen.OnlineBackup(ctx, conn, part, nil)
	})
}

func publishObjectBackup(ctx context.Context, output string, copyFile func(string) error) (ObjectBackup, error) {
	path, err := filepath.Abs(output)
	if err != nil || output == "" {
		return ObjectBackup{}, ErrBackupDestination
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return ObjectBackup{}, ErrBackupDestination
	}
	dir, err := sys.OpenReadOnlyNoFollow(parent)
	if err != nil {
		return ObjectBackup{}, ErrBackupDestination
	}
	defer dir.Close()
	if checkPrivateMode(dir, 040700) != nil {
		return ObjectBackup{}, ErrBackupDestination
	}
	part := path + ".part"
	// Neither SQLite opener may consume a journal left by another database.
	for _, base := range []string{path, part} {
		for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
			if _, err := os.Lstat(base + suffix); !errors.Is(err, os.ErrNotExist) {
				return ObjectBackup{}, ErrBackupDestination
			}
		}
	}
	leaf := filepath.Base(part)
	file, err := sys.OpenEntryNoFollow(dir, leaf, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return ObjectBackup{}, ErrBackupDestination
	}
	reserved, err := file.Stat()
	if err != nil {
		file.Close()
		_ = sys.UnlinkEntry(dir, leaf, false)
		return ObjectBackup{}, ErrBackupDestination
	}
	published := false
	defer func() {
		if !published {
			if current, err := os.Lstat(part); err == nil && os.SameFile(reserved, current) {
				_ = sys.UnlinkEntry(dir, leaf, false)
			}
		}
	}()
	if err := errors.Join(checkPrivateMode(file, 0100600), file.Close()); err != nil {
		return ObjectBackup{}, ErrBackupDestination
	}
	if err := copyFile(part); err != nil {
		return ObjectBackup{}, ErrBackupCopy
	}
	current, err := os.Lstat(part)
	if err != nil || !os.SameFile(reserved, current) {
		return ObjectBackup{}, ErrBackupPublish
	}
	result, err := checkObjectBackup(ctx, parent, leaf)
	if err != nil {
		return ObjectBackup{}, ErrBackupIntegrity
	}
	f, err := openPrivateFile(dir, leaf, os.O_RDWR)
	if err != nil {
		return ObjectBackup{}, ErrBackupPublish
	}
	info, err := f.Stat()
	links, _, linkErr := sys.FileAllocation(f)
	if err := errors.Join(err, linkErr, f.Sync(), f.Close(), ctx.Err()); err != nil || links != 1 || !os.SameFile(reserved, info) {
		return ObjectBackup{}, ErrBackupPublish
	}
	if err := publishObjectFile(part, path); err != nil {
		return ObjectBackup{}, ErrBackupPublish
	}
	published = true
	if err := dir.Sync(); err != nil {
		return ObjectBackup{}, ErrBackupPublish
	}
	result.Path, result.Bytes = path, info.Size()
	return result, nil
}

func checkObjectBackup(ctx context.Context, parent, leaf string) (ObjectBackup, error) {
	var result ObjectBackup
	db, err := openRemoteSQLite(ctx, parent, leaf, true)
	if err != nil {
		return result, err
	}
	defer db.Close()
	var status string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&status); err != nil || status != "ok" {
		return result, ErrBackupIntegrity
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&result.SchemaVersion); err != nil || result.SchemaVersion != 1 {
		return result, ErrBackupIntegrity
	}
	// Count the objects visible to List, excluding tombstones and pending uploads.
	err = db.QueryRowContext(ctx, `SELECT count(*) FROM intents i JOIN namespaces n
		ON n.extension=i.extension AND n.namespace=i.namespace
		WHERE i.phase='committed' AND n.state='open'`).Scan(&result.Objects)
	return result, err
}
