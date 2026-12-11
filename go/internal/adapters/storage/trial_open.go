package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func openTrialStorage(ctx context.Context, root home.Root) (*Storage, error) {
	gate, err := newTrialBackupGate(root.Database, requireCaptureSchema)
	if err != nil {
		return nil, err
	}
	name, err := trialCoreDSN(root.Database)
	if err != nil {
		return nil, err
	}
	db, err := openSQLitePool(name)
	if err != nil {
		return nil, err
	}
	store := &Storage{db: db, path: root.Database, trial: gate}
	err = store.transact(ctx, true, func(r records) error {
		if err := requireCaptureSchema(ctx, r.tx); err != nil {
			return err
		}
		if err := requireTrialWAL(ctx, r.tx); err != nil {
			return err
		}
		var fts bool
		if err := r.one("SELECT sqlite_compileoption_used('ENABLE_FTS5')").Scan(&fts); err != nil {
			return err
		}
		if !fts {
			return errors.New("trial SQLite runtime does not provide FTS5")
		}
		return gate.checkSource()
	})
	if err != nil {
		cause := errors.Join(err, db.Close())
		if isBusy(err) {
			return nil, &BusyError{cause: cause}
		}
		return nil, cause
	}
	return store, nil
}

func trialCoreDSN(path string) (string, error) {
	dsn := coreSQLiteDSN(path)
	params := dsn.Query()
	params.Set("mode", "rw")
	dsn.RawQuery = params.Encode()
	return sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoFollow: true, NoCheckpointOnClose: true})
}

func configureTrialQueueDSN(dsn url.URL) (string, error) {
	return sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoFollow: true, NoCheckpointOnClose: true})
}

func requireTrialWAL(ctx context.Context, tx *sql.Tx) error {
	var mode string
	if err := tx.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return fmt.Errorf("trial storage requires existing WAL mode, found %q", mode)
	}
	return nil
}
