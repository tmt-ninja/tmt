package storage

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

var updateBaseline = flag.Bool("update-baseline", false, "rewrite baseline/core.sql from the full migration chain")

// A brand-new store pays its whole first open: schema creation and the hook
// queue. Each iteration opens and closes a fresh root.
func BenchmarkOpenFreshStorage(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		root := testRoot(b)
		b.StartTimer()
		store, err := Open(b.Context(), root)
		if err != nil {
			b.Fatal(err)
		}
		if err := store.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

// The baseline is the full migration chain's result: a brand-new store opened
// through it has the same schema objects in the same order, the same rows in
// every table and the same ledger as one migrated version by version (#7907).
func TestStoreBaselineMatchesMigrations(t *testing.T) {
	ctx := t.Context()
	migrated := testRoot(t)
	reference := openBaselineFixture(t, migrated)
	if err := migrateVersions(ctx, reference, SchemaVersion); err != nil {
		t.Fatal(err)
	}
	dump, err := dumpBaseline(ctx, reference)
	if err != nil {
		t.Fatal(err)
	}
	if *updateBaseline {
		if err := os.WriteFile("baseline/core.sql", []byte(dump), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Skip("rewrote baseline/core.sql; run again without -update-baseline")
	}
	if dump != coreBaseline {
		t.Fatalf("baseline/core.sql is not the result of migrations 1-%d; regenerate it with go test ./internal/adapters/storage -run TestStoreBaselineMatchesMigrations -update-baseline", SchemaVersion)
	}
	if through, _, err := baseline(); err != nil || through != SchemaVersion {
		t.Fatalf("baseline through %d, %v; want %d", through, err, SchemaVersion)
	}

	root := testRoot(t)
	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	created := openBaselineFixture(t, root)
	want, got := storeImage(t, reference), storeImage(t, created)
	if !slices.Equal(want, got) {
		for i := range max(len(want), len(got)) {
			var w, g string
			if i < len(want) {
				w = want[i]
			}
			if i < len(got) {
				g = got[i]
			}
			if w != g {
				t.Fatalf("baseline store differs from the migrated store at line %d:\nmigrated: %s\nbaseline: %s", i, w, g)
			}
		}
	}
	for _, dir := range []string{migrated.Dir, root.Dir} {
		if _, err := os.Lstat(filepath.Join(dir, hookQueueFilename)); err != nil {
			t.Fatalf("hook queue in %s: %v", dir, err)
		}
	}
}

// A store that already holds history or objects never takes the baseline: it
// keeps the per-version path from what it records.
func TestStoreBaselineOnlyForBrandNewStores(t *testing.T) {
	ctx := t.Context()
	partial := openBaselineFixture(t, testRoot(t))
	if err := migrateVersions(ctx, partial, 40); err != nil {
		t.Fatal(err)
	}
	if applied, err := applyBaseline(ctx, partial, SchemaVersion); err != nil || applied {
		t.Fatalf("baseline over recorded history: applied %t, %v", applied, err)
	}
	objects := openBaselineFixture(t, testRoot(t))
	if _, err := objects.ExecContext(ctx, "CREATE TABLE unrelated (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if applied, err := applyBaseline(ctx, objects, SchemaVersion); err != nil || applied {
		t.Fatalf("baseline over existing objects: applied %t, %v", applied, err)
	}
	short := openBaselineFixture(t, testRoot(t))
	if applied, err := applyBaseline(ctx, short, 40); err != nil || applied {
		t.Fatalf("baseline past the requested version: applied %t, %v", applied, err)
	}
	if err := migrateThrough(ctx, partial, SchemaVersion); err != nil {
		t.Fatal(err)
	}
	if through, err := recordedThrough(ctx, partial); err != nil || through != SchemaVersion {
		t.Fatalf("partial store recorded %d, %v", through, err)
	}
}

// A baseline that fails inside its transaction reports a migration failure,
// as the chain does, and leaves the file empty for the next open.
func TestStoreBaselineFailureIsAMigrationError(t *testing.T) {
	ctx := t.Context()
	db, err := openSQLite(filepath.Join(t.TempDir(), "outside-a-root.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The hook queue refuses a database outside a tmt-go root.
	_, err = applyBaseline(ctx, conn, SchemaVersion)
	var migration *MigrationError
	if !errors.As(err, &migration) || migration.Version != SchemaVersion {
		t.Fatalf("baseline failure = %v, want MigrationError for %d", err, SchemaVersion)
	}
	var objects int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil || objects != 0 {
		t.Fatalf("failed baseline left %d objects, %v", objects, err)
	}
}

func openBaselineFixture(t *testing.T, root home.Root) *sql.Conn {
	t.Helper()
	if err := secureDirectory(root.Dir); err != nil {
		t.Fatal(err)
	}
	if err := createDatabase(root.Database); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := configureWAL(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

// storeImage lists what a store holds: its schema objects in creation order,
// its ledger without timestamps, the header values migrations may set, and
// every row of every table, internal and shadow tables included.
func storeImage(t *testing.T, conn *sql.Conn) []string {
	t.Helper()
	ctx := t.Context()
	var image []string
	read := func(query string, sorted bool) {
		rows, err := conn.QueryContext(ctx, query)
		if err != nil {
			t.Fatal(query, err)
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, fmt.Sprintf("%s %q", query, values))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if sorted {
			slices.Sort(lines)
		}
		image = append(image, lines...)
	}
	read("SELECT type, name, tbl_name, sql FROM sqlite_schema ORDER BY rowid", false)
	read("SELECT version, name, length(applied_at) FROM _migrations ORDER BY version", false)
	for _, pragma := range []string{"user_version", "application_id", "foreign_key_check", "integrity_check"} {
		read("PRAGMA "+pragma, false)
	}
	rows, err := conn.QueryContext(ctx, `SELECT name FROM pragma_table_list
		WHERE schema = 'main' AND type IN ('table', 'shadow') AND name NOT IN ('_migrations', 'sqlite_schema')
		ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		read("SELECT * FROM "+quoteIdentifier(table), true)
	}
	return image
}

// dumpBaseline writes the SQL that recreates conn's schema objects and rows,
// without the ledger rows the opener records itself.
func dumpBaseline(ctx context.Context, conn *sql.Conn) (string, error) {
	through, err := recordedThrough(ctx, conn)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "-- tmt Core store baseline through migration %d.\n", through)
	out.WriteString("-- Generated by TestStoreBaselineMatchesMigrations -update-baseline from a fully\n")
	out.WriteString("-- migrated empty store. Do not edit: the test requires this exact text.\n")
	shadow := map[string]bool{}
	rows, err := conn.QueryContext(ctx, "SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'shadow'")
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return "", err
		}
		shadow[name] = true
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	objects, err := conn.QueryContext(ctx, "SELECT name, sql FROM sqlite_schema WHERE sql IS NOT NULL ORDER BY rowid")
	if err != nil {
		return "", err
	}
	for objects.Next() {
		var name, body string
		if err := objects.Scan(&name, &body); err != nil {
			objects.Close()
			return "", err
		}
		if shadow[name] || strings.HasPrefix(name, "sqlite_") {
			continue
		}
		fmt.Fprintf(&out, "%s;\n", body)
	}
	if err := objects.Close(); err != nil {
		return "", err
	}
	tables, err := baselineTables(ctx, conn)
	if err != nil {
		return "", err
	}
	for _, table := range tables {
		quoted := make([]string, len(table.columns))
		values := make([]string, len(table.columns))
		for i, column := range table.columns {
			quoted[i] = quoteIdentifier(column)
			values[i] = "quote(" + quoteIdentifier(column) + ")"
		}
		insert, err := conn.QueryContext(ctx, fmt.Sprintf("SELECT %s FROM %s",
			strings.Join(values, " || ', ' || "), quoteIdentifier(table.name)))
		if err != nil {
			return "", err
		}
		var lines []string
		for insert.Next() {
			var row string
			if err := insert.Scan(&row); err != nil {
				insert.Close()
				return "", err
			}
			lines = append(lines, fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s);\n", quoteIdentifier(table.name), strings.Join(quoted, ", "), row))
		}
		if err := insert.Close(); err != nil {
			return "", err
		}
		slices.Sort(lines)
		for _, line := range lines {
			out.WriteString(line)
		}
	}
	// Rebuilt AUTOINCREMENT tables leave their counters behind.
	var sequences bool
	if err := conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = 'sqlite_sequence')").Scan(&sequences); err != nil || !sequences {
		return out.String(), err
	}
	counters, err := conn.QueryContext(ctx, "SELECT quote(name) || ', ' || quote(seq) FROM sqlite_sequence ORDER BY name")
	if err != nil {
		return "", err
	}
	for counters.Next() {
		var row string
		if err := counters.Scan(&row); err != nil {
			counters.Close()
			return "", err
		}
		fmt.Fprintf(&out, "INSERT INTO sqlite_sequence (name, seq) VALUES (%s);\n", row)
	}
	return out.String(), counters.Close()
}

type baselineTable struct {
	name    string
	columns []string
}

// baselineTables lists ordinary and virtual tables other than the ledger, with
// their writable columns, in creation order. Shadow and internal tables follow
// their owners.
func baselineTables(ctx context.Context, conn *sql.Conn) ([]baselineTable, error) {
	rows, err := conn.QueryContext(ctx, `SELECT s.name FROM sqlite_schema s
		JOIN pragma_table_list l ON l.name = s.name AND l.schema = 'main'
		WHERE s.type = 'table' AND l.type IN ('table', 'virtual') AND s.name <> '_migrations'
			AND s.name NOT LIKE 'sqlite\_%' ESCAPE '\'
		ORDER BY s.rowid`)
	if err != nil {
		return nil, err
	}
	var tables []baselineTable
	for rows.Next() {
		var table baselineTable
		if err := rows.Scan(&table.name); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, table)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range tables {
		columns, err := conn.QueryContext(ctx, "SELECT name FROM pragma_table_xinfo(?) WHERE hidden = 0 ORDER BY cid", tables[i].name)
		if err != nil {
			return nil, err
		}
		for columns.Next() {
			var name string
			if err := columns.Scan(&name); err != nil {
				columns.Close()
				return nil, err
			}
			tables[i].columns = append(tables[i].columns, name)
		}
		if err := columns.Close(); err != nil {
			return nil, err
		}
	}
	return tables, nil
}

func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
