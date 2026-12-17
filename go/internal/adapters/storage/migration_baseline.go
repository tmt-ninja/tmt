package storage

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// coreBaseline is the full migration chain's result for an empty store: its
// schema objects and seed rows, without the ledger rows the opener records.
// A brand-new store is created from it in one transaction instead of running
// every migration (#7907); a store with any object or history keeps the
// per-version path. TestStoreBaselineMatchesMigrations pins it to the chain.
//
//go:embed baseline/core.sql
var coreBaseline string

const baselineHeader = "-- tmt Core store baseline through migration "

// baseline returns the last migration the baseline equals and its SQL.
func baseline() (int, string, error) {
	line, _, _ := strings.Cut(coreBaseline, "\n")
	number, ok := strings.CutPrefix(line, baselineHeader)
	number, dot := strings.CutSuffix(number, ".")
	through, err := strconv.Atoi(number)
	if !ok || !dot || err != nil || through < 1 || through > SchemaVersion {
		return 0, "", errors.New("store baseline header is invalid")
	}
	return through, coreBaseline, nil
}

// applyBaseline creates a brand-new store from the baseline when the caller
// migrates at least through it, and reports whether it did. Another opener
// that records the baseline first leaves this one nothing to do.
func applyBaseline(ctx context.Context, conn *sql.Conn, last int) (applied bool, err error) {
	through, body, err := baseline()
	if err != nil || through > last {
		return false, err
	}
	err = migrationWrite(ctx, conn, through, func(tx *sql.Tx) (err error) {
		// As in applyMigration, only a failure inside the admitted body carries
		// a version: the baseline stands for every migration through it.
		defer func() {
			if err != nil {
				err = &MigrationError{Version: through, cause: err}
			}
		}()
		var objects int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
			return err
		}
		if objects != 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, body); err != nil {
			return fmt.Errorf("apply store baseline: %w", err)
		}
		record, err := tx.PrepareContext(ctx, `INSERT INTO _migrations (version, name, applied_at)
			VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`)
		if err != nil {
			return err
		}
		defer record.Close()
		for version := 1; version <= through; version++ {
			if _, err := record.ExecContext(ctx, version, migrationNames[version-1]); err != nil {
				return fmt.Errorf("record baseline migration %d: %w", version, err)
			}
		}
		if through >= 84 {
			if err := provisionMigrationHookQueue(ctx, tx); err != nil {
				return err
			}
		}
		if err := checkForeignKeys(ctx, tx); err != nil {
			return err
		}
		applied = true
		return nil
	})
	return applied, err
}
