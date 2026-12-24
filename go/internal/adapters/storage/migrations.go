package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

const migrationWriterSlice = 100 * time.Millisecond

const createMigrationHistory = `CREATE TABLE IF NOT EXISTS _migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`

func migrateThrough(ctx context.Context, conn *sql.Conn, last int) error {
	return migrateCopied(ctx, conn, last, nil)
}

// migrateCopied migrates a store and calls before, when there is one, in the
// transaction of the first step that changes an existing store.
func migrateCopied(ctx context.Context, conn *sql.Conn, last int, before func(version int) error) error {
	current, err := recordedThrough(ctx, conn)
	if err != nil || current >= last {
		return err
	}
	if current == 0 {
		if _, err := applyBaseline(ctx, conn, last); err != nil {
			return err
		}
		before = nil // Nothing was there before.
	}
	return migrateSteps(ctx, conn, last, before)
}

// migrateVersions applies each unrecorded migration through last in order.
func migrateVersions(ctx context.Context, conn *sql.Conn, last int) error {
	return migrateSteps(ctx, conn, last, nil)
}

func migrateSteps(ctx context.Context, conn *sql.Conn, last int, before func(version int) error) error {
	current, err := recordedThrough(ctx, conn)
	if err != nil || current >= last {
		return err
	}
	if err := migrationWrite(ctx, conn, last, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, createMigrationHistory); err != nil {
			return err
		}
		if err := validateHistoryTable(ctx, tx); err != nil {
			return err
		}
		// A pre-108 store can already have Digest v1. Refuse a broken
		// installation before committing any intervening ledger entries.
		// Migration 108 rechecks under its own writer before adoption.
		if current < digestMigration-1 && last >= digestMigration {
			if _, err := digestTables(records{ctx: ctx, tx: tx}, false); err != nil {
				return &MigrationError{Version: digestMigration, cause: err}
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("initialize migration history: %w", err)
	}
	current, err = recordedThrough(ctx, conn)
	if err != nil {
		return err
	}
	for version := current + 1; version <= last; version++ {
		if err := applyMigration(ctx, conn, version, before); err != nil {
			return err
		}
		before = nil
	}
	return nil
}

// MigrationError identifies a failure while applying one numbered migration.
type MigrationError struct {
	Version int
	cause   error
}

func (e *MigrationError) Error() string {
	return fmt.Sprintf("migration %d: %v", e.Version, e.cause)
}

func (e *MigrationError) Unwrap() error { return e.cause }

func (e *MigrationError) Retryable() bool { return IsBusy(e.cause) }

func applyMigration(ctx context.Context, conn *sql.Conn, version int, before func(version int) error) (err error) {
	var hostReference []schemaObject
	if version == 41 {
		current, err := recordedThrough(ctx, conn)
		if err != nil || current >= version {
			return err
		}
		hostReference, err = hostSourceReference(ctx)
		if err != nil {
			return fmt.Errorf("build schema-40 reference: %w", err)
		}
	}
	switch version {
	case 9, 41, 65, 66:
		// Rebuilds must suspend cascading deletions outside the transaction.
		defer func() {
			err = errors.Join(err, setForeignKeys(context.WithoutCancel(ctx), conn, true))
		}()
		if err := setForeignKeys(ctx, conn, false); err != nil {
			return err
		}
	}
	return migrationWrite(ctx, conn, version, func(tx *sql.Tx) (err error) {
		// Writer acquisition and commit have their own outcomes. Only a failure
		// inside the admitted migration body carries its version.
		defer func() {
			if err != nil {
				err = &MigrationError{Version: version, cause: err}
			}
		}()
		current, err := validateHistory(ctx, tx)
		if err != nil || current >= version {
			return err
		}
		if current != version-1 {
			return fmt.Errorf("migration %d requires recorded version %d", version, version-1)
		}
		if before != nil {
			if err := before(current); err != nil {
				return err
			}
		}
		body, err := migrationSQL(version)
		if err != nil {
			return err
		}
		switch version {
		case 9:
			if err := validateIdentitySource(ctx, tx); err != nil {
				return err
			}
			if err := checkForeignKeys(ctx, tx); err != nil {
				return err
			}
		case 39:
			if err := validateBindingSource(ctx, tx, body); err != nil {
				return err
			}
		case 41:
			if err := validateHostSource(ctx, tx, hostReference); err != nil {
				return err
			}
			if err := checkForeignKeys(ctx, tx); err != nil {
				return err
			}
		case 112:
			if err := validateRebuildSource(ctx, tx, 89, "orchestration_job_runs", 6); err != nil {
				return err
			}
		case 114:
			if err := validateRebuildSource(ctx, tx, 112, "orchestration_check_budget", 4); err != nil {
				return err
			}
		}
		adopt := false
		if version == digestMigration {
			adopt, err = digestTables(records{ctx: ctx, tx: tx}, false)
			if err != nil {
				return err
			}
		}
		if !adopt {
			if _, err := tx.ExecContext(ctx, body); err != nil {
				return fmt.Errorf("apply migration SQL: %w", err)
			}
		}
		switch version {
		case 6:
			if err := backfillRetention(ctx, tx); err != nil {
				return err
			}
		case 41:
			if err := rebuildHostTables(ctx, tx); err != nil {
				return err
			}
		case 84:
			if err := provisionMigrationHookQueue(ctx, tx); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO _migrations (version, name, applied_at)
			VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`, version, migrationNames[version-1]); err != nil {
			return fmt.Errorf("record migration: %w", err)
		}
		switch version {
		case 9, 39, 41, 65, 66:
			return checkForeignKeys(ctx, tx)
		default:
			return nil
		}
	})
}

func migrationSQL(version int) (string, error) {
	name := fmt.Sprintf("schema/%03d.sql", version)
	if version == 6 {
		name = "schema/006_columns.sql"
	}
	body, err := Schema.ReadFile(name)
	return string(body), err
}

func migrationWrite(ctx context.Context, conn *sql.Conn, needed int, write func(*sql.Tx) error) error {
	tx, err := migrationWriter(ctx, conn, needed)
	if tx == nil || err != nil {
		return err
	}
	defer tx.Rollback()
	if err := write(tx); err != nil {
		return err
	}
	storagePhase("migration-commit")
	return tx.Commit()
}

// A healthy competing opener can progress through an arbitrarily slow chain.
// Recheck the WAL snapshot between short waits and bound only a stalled writer.
func migrationWriter(ctx context.Context, conn *sql.Conn, needed int) (tx *sql.Tx, err error) {
	seen, err := recordedThrough(ctx, conn)
	if err != nil || seen >= needed {
		return nil, err
	}
	// Sent from inside the wait: a test that reads it finds this frame in the stack.
	if emit := debugStorage(); emit != nil {
		emit(fmt.Sprintf("migrate %d/%d", needed, SchemaVersion))
	}
	defer func() {
		if restoreErr := setBusyTimeout(context.WithoutCancel(ctx), conn, busyTimeout); restoreErr != nil {
			if tx != nil {
				_ = tx.Rollback()
				tx = nil
			}
			err = errors.Join(err, restoreErr)
		}
	}()
	advanced := time.Now()
	for {
		if err := setBusyTimeout(ctx, conn, migrationWriterSlice); err != nil {
			return nil, err
		}
		tx, err := conn.BeginTx(ctx, nil)
		if !isBusy(err) {
			return tx, err
		}
		recorded, readErr := recordedThrough(ctx, conn)
		if readErr != nil || recorded >= needed {
			return nil, readErr
		}
		if recorded > seen {
			seen, advanced = recorded, time.Now()
		} else if time.Since(advanced) >= busyTimeout {
			return nil, err
		}
	}
}

func recordedThrough(ctx context.Context, conn *sql.Conn) (int, error) {
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, fmt.Errorf("read migration snapshot: %w", err)
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema
		WHERE type = 'table' AND name = '_migrations')`).Scan(&exists); err != nil || !exists {
		return 0, err
	}
	if err := validateHistoryTable(ctx, tx); err != nil {
		return 0, err
	}
	return validateHistory(ctx, tx)
}

func validateHistoryTable(ctx context.Context, tx *sql.Tx) error {
	type column struct {
		name, kind   string
		notNull, key int
	}
	expected := [...]column{{"version", "INTEGER", 0, 1}, {"name", "TEXT", 1, 0}, {"applied_at", "TEXT", 1, 0}}
	columns, err := tx.QueryContext(ctx, "PRAGMA table_info(_migrations)")
	if err != nil {
		return err
	}
	defer columns.Close()
	count := 0
	for columns.Next() {
		var actual column
		var id int
		var defaultValue sql.NullString
		if err := columns.Scan(&id, &actual.name, &actual.kind, &actual.notNull, &defaultValue, &actual.key); err != nil {
			return err
		}
		actual.kind = strings.ToUpper(actual.kind)
		if count >= len(expected) || actual != expected[count] {
			return incompatibleSchemaError{errors.New("The _migrations table does not match the supported schema")}
		}
		count++
	}
	if err := columns.Err(); err != nil {
		return err
	}
	if count != len(expected) {
		return incompatibleSchemaError{errors.New("The _migrations table does not match the supported schema")}
	}
	return nil
}

func validateHistory(ctx context.Context, tx *sql.Tx) (int, error) {
	rows, err := tx.QueryContext(ctx, "SELECT version, name FROM _migrations ORDER BY version")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	var version int
	var name string
	for rows.Next() {
		if err := rows.Scan(&version, &name); err != nil {
			return 0, incompatibleSchemaError{fmt.Errorf("Migration history contains invalid values: %w", err)}
		}
		if version != count+1 {
			return 0, incompatibleSchemaError{fmt.Errorf("Migration history is not contiguous at version %d", version)}
		}
		if version > SchemaVersion {
			return 0, newerSchemaError{version}
		}
		if err := validateMigrationName(version, name); err != nil {
			return 0, err
		}
		count++
	}
	return count, rows.Err()
}

type incompatibleSchemaError struct{ cause error }

func (e incompatibleSchemaError) Error() string { return e.cause.Error() }

func (e incompatibleSchemaError) Unwrap() error { return e.cause }

// IsIncompatibleSchema distinguishes unsupported schema from operational SQLite failures.
func IsIncompatibleSchema(err error) bool {
	var incompatible incompatibleSchemaError
	return errors.As(err, &incompatible) || IsNewerSchema(err)
}

type newerSchemaError struct{ version int }

func (e newerSchemaError) Error() string {
	return fmt.Sprintf("database schema version %d is newer than supported version %d", e.version, SchemaVersion)
}

// IsNewerSchema reports a contiguous migration beyond the supported schema.
func IsNewerSchema(err error) bool {
	var newer newerSchemaError
	return errors.As(err, &newer)
}

func validateMigrationName(version int, name string) error {
	if expected := migrationNames[version-1]; name != expected {
		return incompatibleSchemaError{fmt.Errorf("Migration %d has changed from %s to %s", version, name, expected)}
	}
	return nil
}

var errUnknownApplicationSchema = errors.New("application schema history is missing or incomplete")

// ReadApplicationSchema observes the migration lineage in an existing database
// without provisioning or migrating it. Future schema versions are evidence
// for installer admission, never an authorization to open them for runtime use.
func ReadApplicationSchema(ctx context.Context, root home.Root) (uint32, error) {
	var version uint32
	err := withReadOnlyDatabase(ctx, root, "application schema", 100, func(r records) error {
		var err error
		version, err = observedApplicationSchema(ctx, r.tx)
		return err
	})
	if err != nil {
		return 0, err
	}
	if version == 0 {
		return 0, errUnknownApplicationSchema
	}
	return version, nil
}

func observedApplicationSchema(ctx context.Context, tx *sql.Tx) (uint32, error) {
	if err := validateHistoryTable(ctx, tx); err != nil {
		return 0, err
	}
	var count int64
	var minimum, maximum sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*), MIN(version), MAX(version) FROM _migrations").
		Scan(&count, &minimum, &maximum); err != nil {
		return 0, err
	}
	if !minimum.Valid || minimum.Int64 != 1 || !maximum.Valid || maximum.Int64 > math.MaxUint32 || count != maximum.Int64 {
		return 0, errUnknownApplicationSchema
	}
	rows, err := tx.QueryContext(ctx, "SELECT version, name FROM _migrations WHERE version <= ? ORDER BY version", SchemaVersion)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var version int
		var name string
		if err := rows.Scan(&version, &name); err != nil {
			return 0, err
		}
		if err := validateMigrationName(version, name); err != nil {
			return 0, err
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return uint32(maximum.Int64), nil
}

func setForeignKeys(ctx context.Context, conn *sql.Conn, enable bool) error {
	expected := 0
	if enable {
		expected = 1
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA foreign_keys = %d", expected)); err != nil {
		return err
	}
	var actual int
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&actual); err != nil {
		return err
	}
	if actual != expected {
		return errors.New("migration foreign-key policy did not take effect")
	}
	return nil
}

func checkForeignKeys(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("migration requires consistent foreign keys")
	}
	return rows.Err()
}
