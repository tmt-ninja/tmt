package colabstore

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const databaseName = "space.db"

var errUnsafeFile = errors.New("Colab files must be owned regular 0600 files.")

var stateFiles = []string{
	"owner.key", "serve.lock", "keyring.lock", databaseName, "settings.json",
	"work-index.json", "work-index.lock", "template-index.json", "template-index.lock", templateLockName, "serve-error.json", "page-store.json",
}

// Open admits the extension's private root and migrates its store. The caller
// owns the native serve lifecycle lock before invoking this path. warn, if
// supplied, reports best-effort incremental vacuum preparation failures.
func Open(ctx context.Context, root string, warn func(error)) (*Store, error) {
	layout, err := extstate.OpenLayout(root, "colab", stateFiles)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(layout.Directory, databaseName)
	exists, err := existingDatabase(path)
	if err != nil {
		return nil, err
	}
	if err := prepareDatabase(layout.Directory, !exists); err != nil {
		return nil, err
	}
	return openStore(ctx, path, true, true, warn)
}

// Read opens an existing store without creating files or upgrading its schema.
func Read(ctx context.Context, root string) (*Store, error) {
	return openExisting(ctx, root, false)
}

// AtOneMoment runs read while everything it asks this store, opened with Read,
// is as it was when this call began, whatever others write meanwhile.
func (s *Store) AtOneMoment(ctx context.Context, read func() error) error {
	return sqliteopen.During(ctx, s.db, read)
}

// ErrBusy reports a read that found no moment within the wait of busyMillis.
var ErrBusy = errors.New("Others kept changing this Colab space, so it could not be read. Nothing was changed. It is safe to run the command again.")

// Busy reports whether SQLite gave up waiting for another connection.
func Busy(err error) bool {
	var failure *sqlite.Error
	return errors.As(err, &failure) && failure.Code()&0xff == sqlite3.SQLITE_BUSY
}

func openExisting(ctx context.Context, root string, writable bool) (*Store, error) {
	layout, err := extstate.ExistingLayout(root, "colab", stateFiles)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, os.ErrNotExist
	}
	path := filepath.Join(layout.Directory, databaseName)
	exists, err := existingDatabase(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, os.ErrNotExist
	}
	return openStore(ctx, path, writable, false, nil)
}

func openStore(ctx context.Context, path string, write, upgrade bool, warn func(error)) (*Store, error) {
	db, err := openColabSQLite(path, write)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			_ = db.Close()
		}
	}()
	version, err := checkVersion(ctx, db, path)
	if err != nil {
		return nil, err
	}
	if upgrade {
		if err := migrate(ctx, db, path); err != nil {
			return nil, err
		}
		// All are optional: without them the space works, only slower or larger.
		if err := addPageViews(ctx, db); err != nil && warn != nil {
			warn(err)
		}
		if err := addOptional(ctx, db, pageUsageSQL); err != nil && warn != nil {
			warn(err)
		}
		if err := enableIncremental(ctx, db); err != nil && warn != nil {
			warn(err)
		}
	} else if write && version < SchemaVersion {
		return nil, &SchemaError{Version: version}
	}
	success = true
	return &Store{db: db, path: path, writes: write, now: time.Now}, nil
}

// existingDatabase only inspects the path. Opening an extra raw descriptor
// and closing it would release POSIX locks that SQLite holds in this process.
func existingDatabase(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !privateFile(info) {
		return false, errUnsafeFile
	}
	return true, nil
}

func privateFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm() == 0600 && sys.FileOwnedByEffectiveUser(info)
}

func prepareDatabase(directory string, create bool) error {
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	if create {
		file, err := sys.OpenEntryNoFollow(dir, databaseName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			// A concurrent creator won. Validate its leaf without a raw open.
			exists, verifyErr := existingDatabase(filepath.Join(directory, databaseName))
			if verifyErr != nil {
				return verifyErr
			}
			if !exists {
				return err
			}
		} else if err != nil {
			return err
		} else if err := errors.Join(file.Sync(), file.Close()); err != nil {
			return err
		}
	}
	return dir.Sync()
}

func (s *Store) RequireCurrentSchema(ctx context.Context) error {
	version, err := checkVersion(ctx, s.db, s.path)
	if err != nil {
		return err
	}
	if version < SchemaVersion {
		return &SchemaError{Version: version}
	}
	return nil
}

func enableIncremental(ctx context.Context, db *sql.DB) error {
	var mode int
	if err := db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return err
	}
	if mode == 2 {
		return nil
	}
	_, err := db.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL; VACUUM")
	return err
}

// DatabaseBytes distinguishes the database file from free pages within it.
// Lstat avoids closing a second descriptor while SQLite holds POSIX locks.
func (s *Store) DatabaseBytes(ctx context.Context) (size, free int64, err error) {
	info, err := os.Lstat(s.path)
	if err != nil {
		return 0, 0, err
	}
	if !privateFile(info) {
		return 0, 0, errUnsafeFile
	}
	err = s.db.QueryRowContext(ctx, "SELECT page_size*freelist_count FROM pragma_page_size(), pragma_freelist_count()").Scan(&free)
	return info.Size(), free, err
}
