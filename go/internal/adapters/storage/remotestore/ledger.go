package remotestore

import (
	"context"
	"database/sql"
	"errors"
)

var (
	errNewerLedger = errors.New("Remote state was written by a newer build.")
	errLedgerOrder = errors.New("unexpected migration history")
)

// migrate applies one ledger entry per transaction. The serving opener takes
// the serve lease and sets _txlock=immediate before calling this function.
func migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, migrationLedgerDDL); err != nil {
		return err
	}
	count, err := migrationCount(ctx, db)
	if err != nil {
		return err
	}
	for index := count; index < len(remoteMigrations); index++ {
		if err := applyMigration(ctx, db, index); err != nil {
			return err
		}
	}
	_, err = db.ExecContext(ctx, networkSchema)
	return err
}

func migrationCount(ctx context.Context, db *sql.DB) (int, error) {
	rows, err := db.QueryContext(ctx, "SELECT version, name FROM _migrations ORDER BY version")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count, ordered := 0, true
	for rows.Next() {
		var version int64
		var name string
		if err := rows.Scan(&version, &name); err != nil {
			return 0, err
		}
		if count < len(remoteMigrations) {
			ordered = ordered && version == int64(count+1) && name == remoteMigrations[count].name
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if count > len(remoteMigrations) {
		return 0, errNewerLedger
	}
	if !ordered {
		return 0, errLedgerOrder
	}
	return count, nil
}

func applyMigration(ctx context.Context, db *sql.DB, index int) error {
	migration := remoteMigrations[index]
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if migration.sql != "" {
		if _, err := tx.ExecContext(ctx, migration.sql); err != nil {
			return err
		}
	}
	switch migration.name {
	case "short_route_prefix":
		err = shortenRoutePrefix(ctx, tx)
	case "members":
		if _, err = tx.ExecContext(ctx, networkSchema); err == nil {
			err = migrateMembers(ctx, tx)
		}
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO _migrations (version, name, applied_at)
		VALUES (?1, ?2, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`, index+1, migration.name); err != nil {
		return err
	}
	return tx.Commit()
}
