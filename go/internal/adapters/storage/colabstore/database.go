package colabstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"modernc.org/sqlite"
)

const busyMillis = 5000

// maxLogBytes is what the write-ahead log keeps of its size after a large
// commit. SQLite takes it over into the database every 1,000 pages.
const maxLogBytes = 4 << 20

// openColabSQLite opens a leaf already admitted by the extension state owner.
// A writer's commit returns once the disk has it: with a rollback journal that
// takes EXTRA, which is FULL for the write-ahead log, and on a Mac fullfsync.
func openColabSQLite(path string, writable bool) (*sql.DB, error) {
	mode, pragmas := "ro", []string{"busy_timeout(" + strconv.Itoa(busyMillis) + ")"}
	if writable {
		mode = "rw"
		pragmas = append(pragmas, "foreign_keys(ON)", "synchronous(EXTRA)", "fullfsync(ON)", "checkpoint_fullfsync(ON)", "journal_size_limit("+strconv.Itoa(maxLogBytes)+")")
	}
	query := url.Values{"mode": {mode}, "_pragma": pragmas, "_txlock": {"immediate"}}
	dsn, err := sqliteopen.ConfigureDSN(url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return nil, err
	}
	connector, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	if !writable {
		connector = &readConnector{Connector: connector}
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

type SchemaError struct {
	Version uint32
	Backup  string
}

func (e *SchemaError) Error() string {
	if e.Version < SchemaVersion {
		return "This space was saved by an older Colab service."
	}
	if e.Backup == "" {
		return "This space was saved by a newer Colab."
	}
	return fmt.Sprintf("This space was saved by a newer Colab. Run tmt upgrade to open it. To stay on this version instead, stop Colab, delete space.db-wal and space.db-shm if they exist, and replace space.db with the backup from before that update (%s); changes made since then are lost.", e.Backup)
}

func (e *SchemaError) Code() string {
	if e.Version < SchemaVersion {
		return "COLAB_STORE_OUTDATED"
	}
	return "COLAB_STORE_NEWER"
}

type BackupError struct{ Err error }

func (e *BackupError) Error() string {
	return "Colab could not save a backup of this space before updating it. Nothing was changed."
}

func (e *BackupError) Unwrap() error { return e.Err }

func (e *BackupError) Code() string { return "COLAB_STORE_BACKUP_FAILED" }

type schemaReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func checkVersion(ctx context.Context, reader schemaReader, path string) (uint32, error) {
	var version uint32
	if err := reader.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, err
	}
	if version <= SchemaVersion {
		return version, nil
	}
	if version == unwrittenVersion {
		// In one statement: a serve can write the last page back between two.
		var pages int
		err := reader.QueryRowContext(ctx, "SELECT user_version, (SELECT count(*) FROM unwritten_pages) FROM pragma_user_version").Scan(&version, &pages)
		if err == nil && version <= SchemaVersion {
			return version, nil
		}
		if err == nil && version == unwrittenVersion && pages > 0 {
			return SchemaVersion, nil
		}
	}
	fault := &SchemaError{Version: version}
	for _, backup := range schemaBackups(path) {
		if backup.version <= SchemaVersion {
			fault.Backup = filepath.Join(filepath.Dir(path), backup.name)
			break
		}
	}
	return 0, fault
}

// UseLog turns the write-ahead log on, with which a commit waits for the disk
// once instead of four times. Turning it on and off takes longer than a single
// commit, so only a serve uses it. The file keeps it until Close, or until an
// older release sets a rollback journal. Without it commits are just slower.
func (s *Store) UseLog(ctx context.Context) error {
	var journal string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journal); err != nil {
		return err
	}
	if journal != "wal" {
		return errors.New("Colab SQLite could not turn on its write-ahead log")
	}
	return nil
}
