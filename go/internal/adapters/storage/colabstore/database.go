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
)

const busyMillis = 5000

// openColabSQLite opens a leaf already admitted by the extension state owner.
// Existing opens keep the stored journal mode.
func openColabSQLite(path string, writable bool) (*sql.DB, error) {
	mode := "ro"
	if writable {
		mode = "rw"
	}
	query := url.Values{"mode": {mode}, "_pragma": {"busy_timeout(" + strconv.Itoa(busyMillis) + ")"}, "_txlock": {"immediate"}}
	dsn, err := sqliteopen.ConfigureDSN(url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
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
	return fmt.Sprintf("This space was saved by a newer Colab. Run tmt upgrade to open it. To stay on this version instead, stop Colab and replace space.db with the backup from before that update (%s); changes made since then are lost.", e.Backup)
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
		var pages int
		if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM unwritten_pages").Scan(&pages); err == nil && pages > 0 {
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

func forceDeleteJournal(ctx context.Context, db *sql.DB) error {
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&journal); err != nil {
		return err
	}
	if journal != "delete" {
		return errors.New("Colab SQLite could not enter DELETE journal mode")
	}
	return nil
}
