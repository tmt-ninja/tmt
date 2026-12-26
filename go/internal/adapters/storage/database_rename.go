package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const formerDatabaseName = "tmux-team.db"
const trialRenameRefusal = "run native tmt upgrade first to rename tmux-team.db to tmt.db"

type DatabaseRenameStatus string

const (
	DatabaseRenameAbsent  DatabaseRenameStatus = "absent"
	DatabaseRenameCurrent DatabaseRenameStatus = "current"
	DatabaseRenamed       DatabaseRenameStatus = "renamed"
	DatabaseRenameInUse   DatabaseRenameStatus = "in-use"
	DatabaseRenameRefused DatabaseRenameStatus = "refused"
)

type DatabaseRename struct {
	Status DatabaseRenameStatus `json:"status"`
	Reason string               `json:"reason,omitempty"`
}

func refuseDatabaseRename(reason string) DatabaseRename {
	return DatabaseRename{Status: DatabaseRenameRefused, Reason: reason}
}

// RenameDatabase mirrors native storage/database_rename.rs. A trial may
// observe the names but leaves the one-time migration to native tmt.
func RenameDatabase(ctx context.Context, root home.Root) (DatabaseRename, error) {
	const current = "tmt.db"
	if !filepath.IsAbs(root.Dir) || !home.IsDatabaseOf(root.Dir, root.Database) || home.DatabaseName != current {
		return DatabaseRename{}, errors.New("invalid native database path")
	}
	if err := ctx.Err(); err != nil {
		return DatabaseRename{}, err
	}
	directory, err := os.OpenRoot(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return DatabaseRename{Status: DatabaseRenameAbsent}, nil
	}
	if err != nil {
		return DatabaseRename{}, err
	}
	defer directory.Close()
	former, err := statRenameEntry(directory, formerDatabaseName)
	if err != nil {
		return DatabaseRename{}, err
	}
	newer, err := statRenameEntry(directory, current)
	if err != nil {
		return DatabaseRename{}, err
	}

	database := formerDatabaseName
	linked := false
	switch {
	case former == nil && newer == nil:
		return DatabaseRename{Status: DatabaseRenameAbsent}, nil
	case former == nil:
		return DatabaseRename{Status: DatabaseRenameCurrent}, nil
	case newer == nil && root.TrialNative:
		return refuseDatabaseRename(trialRenameRefusal), nil
	case newer == nil && former.Mode().IsRegular():
	case newer == nil:
		return refuseDatabaseRename("the former database name is not a regular file"), nil
	case former.Mode()&os.ModeSymlink != 0:
		if newer.Mode().IsRegular() {
			target, err := directory.Readlink(formerDatabaseName)
			if err != nil {
				return DatabaseRename{}, err
			}
			if target == current {
				return DatabaseRename{Status: DatabaseRenameCurrent}, nil
			}
		}
		return refuseDatabaseRename("the former database name is a link this rename did not create"), nil
	case former.Mode().IsRegular() && newer.Mode().IsRegular() && os.SameFile(former, newer):
		database, linked = current, true
	default:
		return refuseDatabaseRename("both database names exist as separate files"), nil
	}
	if root.TrialNative {
		return refuseDatabaseRename(trialRenameRefusal), nil
	}
	return renameFencedDatabase(ctx, directory, database, current, linked, replaceFormerDatabase)
}

func statRenameEntry(directory *os.Root, name string) (fs.FileInfo, error) {
	info, err := directory.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

func renameFencedDatabase(ctx context.Context, directory *os.Root, database, current string, linked bool,
	replaceFormer func(*os.Root, string) error) (result DatabaseRename, err error) {
	defer sys.HoldSuspend()()
	dsn := url.URL{Scheme: "file", Path: filepath.Join(directory.Name(), database), RawQuery: "mode=rw&_pragma=busy_timeout(0)"}
	db, err := openSQLitePool(dsn.String())
	if err != nil {
		return DatabaseRename{}, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return DatabaseRename{}, err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()

	// EXCLUSIVE locking persists beyond the transaction, through checkpoint,
	// journal conversion and the filesystem changes below.
	mode, err := fenceDatabaseRename(ctx, conn)
	if err != nil {
		if isBusy(err) {
			return DatabaseRename{Status: DatabaseRenameInUse}, nil
		}
		var failure *sqlite.Error
		if errors.As(err, &failure) && failure.Code()&0xff == sqlite3.SQLITE_NOTADB {
			return refuseDatabaseRename("the file is not a SQLite database"), nil
		}
		return DatabaseRename{}, err
	}
	if !strings.EqualFold(mode, "delete") {
		return refuseDatabaseRename(fmt.Sprintf("the database stayed in %s journal mode", mode)), nil
	}
	dir, err := directory.Open(".")
	if err != nil {
		return DatabaseRename{}, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	for _, basename := range []string{formerDatabaseName, current} {
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			name := basename + suffix
			if name == database+"-journal" {
				continue
			}
			info, err := statRenameEntry(directory, name)
			if err != nil {
				return DatabaseRename{}, err
			}
			if info == nil {
				continue
			}
			if suffix == "-journal" {
				return refuseDatabaseRename(filepath.Join(directory.Name(), name) + " is left over"), nil
			}
			if err := sys.UnlinkEntry(dir, name, false); err != nil {
				return DatabaseRename{}, err
			}
		}
	}

	if !linked {
		if err := directory.Link(formerDatabaseName, current); err != nil {
			return DatabaseRename{}, err
		}
	}
	if err := replaceFormer(directory, current); err != nil {
		if !linked {
			err = errors.Join(err, sys.UnlinkEntry(dir, current, false))
		}
		return DatabaseRename{}, err
	}
	if err := dir.Sync(); err != nil {
		return DatabaseRename{}, err
	}
	return DatabaseRename{Status: DatabaseRenamed}, nil
}

func fenceDatabaseRename(ctx context.Context, conn *sql.Conn) (string, error) {
	if _, err := conn.ExecContext(ctx, "PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE; COMMIT"); err != nil {
		return "", err
	}
	var busy, logPages, checkpointed int
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logPages, &checkpointed); err != nil {
		return "", err
	}
	var mode string
	err := conn.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode)
	return mode, err
}

func replaceFormerDatabase(directory *os.Root, current string) error {
	staging := "." + formerDatabaseName + ".link-" + rand.Text()
	if err := directory.Symlink(current, staging); err != nil {
		return err
	}
	if err := directory.Rename(staging, formerDatabaseName); err != nil {
		return errors.Join(err, directory.Remove(staging))
	}
	return nil
}
