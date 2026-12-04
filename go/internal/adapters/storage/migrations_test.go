package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func testRoot(t testing.TB) home.Root {
	t.Helper()
	parent := t.TempDir()
	root, err := home.Resolve(func(key string) (string, bool) {
		if key == home.EnvHome {
			return filepath.Join(parent, "go ? # storage"), true
		}
		return "", false
	}, parent)
	if err != nil {
		t.Fatal(err)
	}
	// Most storage fixtures exercise the ordinary replacement opener.
	// Trial tests opt their private roots in explicitly.
	root.TrialNative = false
	return root
}

func TestOpenCurrentSchema(t *testing.T) {
	root := testRoot(t)
	store, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertHookQueueReady(t, filepath.Join(root.Dir, hookQueueFilename))

	for _, tc := range []struct{ query, want string }{
		{"PRAGMA journal_mode", "wal"},
		{"PRAGMA foreign_keys", "1"},
		{"PRAGMA synchronous", "1"},
		{"PRAGMA busy_timeout", "5000"},
		{"PRAGMA journal_size_limit", "4194304"},
		{"SELECT COUNT(*) FROM _migrations", "101"},
		{"SELECT name FROM _migrations WHERE version = 101", "mark confirmation-only replies quiet"},
		{"SELECT COUNT(*) FROM pragma_foreign_key_check", "0"},
	} {
		var got string
		if err := store.db.QueryRowContext(t.Context(), tc.query).Scan(&got); err != nil || got != tc.want {
			t.Errorf("%s = %q, %v, want %q", tc.query, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		path string
		want os.FileMode
	}{{root.Dir, 0o700}, {root.Database, 0o600}, {root.Database + "-wal", 0o600}, {root.Database + "-shm", 0o600}} {
		info, err := os.Stat(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != tc.want {
			t.Errorf("mode of %s = %o, want %o", tc.path, info.Mode().Perm(), tc.want)
		}
	}

	writer, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	reopened, err := Open(ctx, root)
	if err != nil {
		t.Fatalf("current database must open while a writer holds it: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestHookFlusherRequiresSchema101(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := testRoot(t)
	seedCurrentStorage(t, root)

	flusher, err := OpenHookFlusher(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := flusher.Close(); err != nil {
		t.Fatal(err)
	}

	// Reconstruct schema 100 in this empty private fixture by reversing the
	// single additive migration. The native strict hook opener also refuses it.
	// The stock fixture checkpoints the reversal before we snapshot bytes.
	db := openFootprintFixture(t, root.Database)
	_, err = db.ExecContext(ctx, `DROP TABLE quiet_responses;
		DELETE FROM _migrations WHERE version=101`)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	if flusher, err := OpenHookFlusher(ctx, root); flusher != nil || err == nil || !strings.Contains(err.Error(), "requires schema version 101, found 100") {
		if flusher != nil {
			_ = flusher.Close()
		}
		t.Fatalf("legacy flusher = %v, %v", flusher, err)
	}
	assertFootprintFile(t, root.Database, before)
}

func TestConcurrentFreshOpen(t *testing.T) {
	root := testRoot(t)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			store, err := Open(t.Context(), root)
			if err == nil {
				err = store.Close()
			}
			results <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	store, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var count int
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM _migrations").Scan(&count); err != nil || count != SchemaVersion {
		t.Fatalf("migration count = %d, %v", count, err)
	}
}

// Native storage/errors.rs maps both SQLite BUSY and LOCKED to Busy.
func TestIsBusyRecognizesRawSQLiteAndWrappedErrors(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "contention.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "CREATE TABLE sample(n); INSERT INTO sample VALUES (1), (2)"); err != nil {
		t.Fatal(err)
	}
	holder, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer holder.ExecContext(ctx, "ROLLBACK")
	_, busy := db.ExecContext(ctx, "INSERT INTO sample VALUES (3)")
	rows, err := holder.QueryContext(ctx, "SELECT n FROM sample")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatalf("active SQLite statement has no row: %v", rows.Err())
	}
	_, locked := holder.ExecContext(ctx, "DROP TABLE sample")
	_, unrelated := holder.ExecContext(ctx, "SELECT * FROM missing_table")

	for _, tc := range []struct {
		err  error
		code int
		want bool
	}{
		{err: busy, code: sqlite3.SQLITE_BUSY, want: true},
		{err: locked, code: sqlite3.SQLITE_LOCKED, want: true},
		{err: unrelated, code: sqlite3.SQLITE_ERROR},
	} {
		var raw *sqlite.Error
		if !errors.As(tc.err, &raw) || raw.Code()&0xff != tc.code {
			t.Fatalf("raw SQLite result = %v, want code %d", tc.err, tc.code)
		}
		if got := IsBusy(tc.err); got != tc.want {
			t.Errorf("IsBusy(SQLite code %d) = %t, want %t", tc.code, got, tc.want)
		}
	}
	if !IsBusy(fmt.Errorf("open: %w", &BusyError{cause: context.DeadlineExceeded})) ||
		IsBusy(context.DeadlineExceeded) || IsBusy(errors.New("database is locked")) || IsBusy(nil) {
		t.Fatal("IsBusy did not distinguish a wrapped BusyError from unrelated errors")
	}
}

func TestOpenStalledMigrationReturnsTypedBusy(t *testing.T) {
	root := testRoot(t)
	ctx := t.Context()
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := configureWAL(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if err := migrateThrough(ctx, conn, 1); err != nil {
		t.Fatal(err)
	}
	holder, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()

	wait, cancel := context.WithTimeout(ctx, 2*busyTimeout)
	defer cancel()
	started := time.Now()
	store, err := Open(wait, root)
	var busy *BusyError
	if store != nil {
		_ = store.Close()
		t.Fatal("open passed a stalled migration writer")
	}
	if !errors.As(err, &busy) || !busy.Retryable() || !isBusy(busy.Unwrap()) ||
		!strings.Contains(busy.Unwrap().Error(), "initialize migration history") {
		t.Fatalf("stalled migration error = %T %v", err, err)
	}
	if elapsed := time.Since(started); elapsed < busyTimeout || elapsed >= 2*busyTimeout {
		t.Fatalf("migration wait = %v, want at least %v and below %v", elapsed, busyTimeout, 2*busyTimeout)
	}
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	if version, err := recordedThrough(ctx, conn); err != nil || version != 1 {
		t.Fatalf("stalled opener changed the history: %d, %v", version, err)
	}
}

func TestRetentionMigrationBackfillsHistoricalRows(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 5)
	execMigrationTest(t, conn, `INSERT INTO request_attempts (
		attempt_id, request_id, server_id, socket_path, server_pid, server_start_time,
		pane_id, pane_pid, wait_active, status, inject_preamble, cadence_reserved,
		prepared_at_ms, settled_at_ms, expires_at_ms
	) VALUES ('attempt', 'request', 'server', '/tmp/fixture', 1, 'start', '%1', 2,
		0, 'sent', 0, 0, 10, 20, 30)`)
	execMigrationTest(t, conn, `INSERT INTO request_responses (
		request_id, attempt_id, server_id, socket_path, server_pid, server_start_time, pane_id,
		pane_pid, body, body_bytes, submitted_at_ms
	) VALUES ('request', 'attempt', 'server', '/tmp/fixture', 1, 'start', '%1', 2, 'body', 4, ?)`, core.MaxJSSafeInteger-1)

	if err := migrateThrough(t.Context(), conn, 6); err != nil {
		t.Fatal(err)
	}
	var attempt, response uint64
	err := conn.QueryRowContext(t.Context(), `SELECT retention_expires_at_ms, response_expires_at_ms
		FROM request_attempts JOIN request_responses USING (request_id)`).Scan(&attempt, &response)
	if err != nil || attempt != core.MaxJSSafeInteger || response != core.MaxJSSafeInteger {
		t.Fatalf("backfilled horizons = %d and %d, %v", attempt, response, err)
	}
}

func TestMigrationRefusesCustomRebuildSource(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 40)
	execMigrationTest(t, conn, "CREATE INDEX custom_binding_index ON bindings (pane_id)")
	if err := migrateThrough(t.Context(), conn, 41); err == nil || !strings.Contains(err.Error(), "schema-40 definitions") {
		t.Fatalf("custom source was not refused: %v", err)
	}
	if got, err := recordedThrough(t.Context(), conn); err != nil || got != 40 {
		t.Fatalf("history advanced on failure: %d, %v", got, err)
	}
	var index, foreignKeys int
	if err := conn.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sqlite_schema WHERE name = 'custom_binding_index'").Scan(&index); err != nil || index != 1 {
		t.Fatalf("custom index was lost: %d, %v", index, err)
	}
	if err := conn.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("foreign keys were not restored: %d, %v", foreignKeys, err)
	}
}

func TestIncompatibleMigrationHistoryIsRefused(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name      string
		statement string
		want      string
		from      int
	}{
		{"missing version", "DELETE FROM _migrations WHERE version = 1", "not contiguous", 2},
		{"renamed version", "UPDATE _migrations SET name = 'different' WHERE version = 1", "has changed", 1},
		{"unknown version", "INSERT INTO _migrations SELECT MAX(version)+1, 'future', 'now' FROM _migrations", "newer than supported", SchemaVersion},
		{"extra history column", "ALTER TABLE _migrations ADD COLUMN custom TEXT", "does not match", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := predecessor(t, tc.from)
			execMigrationTest(t, conn, tc.statement)
			if err := migrateThrough(t.Context(), conn, SchemaVersion); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("migrateThrough error = %v, want %q", err, tc.want)
			}
		})
	}
}

func predecessor(t *testing.T, version int) *sql.Conn {
	t.Helper()
	if version == SchemaVersion {
		// Validation cases that start at the current version do not need
		// to exercise the preceding migrations again.
		return seededCurrentMigrationConnection(t)
	}
	db, err := sql.Open("sqlite", "file::memory:?_txlock=immediate&_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := migrateThrough(t.Context(), conn, version); err != nil {
		t.Fatal(err)
	}
	return conn
}

func seededCurrentMigrationConnection(t *testing.T) *sql.Conn {
	t.Helper()
	root := testRoot(t)
	seedCurrentStorage(t, root)
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func execMigrationTest(t *testing.T, conn *sql.Conn, statement string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

// Maps native application_schema_observation_does_not_create_or_guess_missing_history.
func TestReadApplicationSchemaDoesNotProvisionOrGuess(t *testing.T) {
	root := testRoot(t)
	if version, err := ReadApplicationSchema(t.Context(), root); version != 0 || !errors.Is(err, errUnknownApplicationSchema) {
		t.Fatalf("missing database schema = %d, %v", version, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("schema observation provisioned the home: %v", err)
	}
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version=99; CREATE TABLE sentinel(value); INSERT INTO sentinel VALUES ('retained')"); err != nil {
		t.Fatal(err)
	}
	if version, err := ReadApplicationSchema(t.Context(), root); version != 0 || err == nil {
		t.Fatalf("unrecorded user_version became schema = %d, %v", version, err)
	}
	var value string
	if err := db.QueryRowContext(t.Context(), "SELECT value FROM sentinel").Scan(&value); err != nil || value != "retained" {
		t.Fatalf("schema observation changed sentinel: %q, %v", value, err)
	}
	var migrations int
	if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sqlite_schema WHERE name='_migrations'").Scan(&migrations); err != nil || migrations != 0 {
		t.Fatalf("schema observation created migration history: %d, %v", migrations, err)
	}
}

// Maps native WAL/future lineage and malformed-history observations.
func TestReadApplicationSchemaObservesFutureWALWithoutMigration(t *testing.T) {
	root := testRoot(t)
	seedCurrentStorage(t, root)
	read := func(on home.Root, want uint32) {
		t.Helper()
		if got, err := ReadApplicationSchema(t.Context(), on); got != want || err != nil {
			t.Fatalf("application schema = %d, %v (want %d)", got, err, want)
		}
	}
	read(root, uint32(SchemaVersion))
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(root.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("schema observation created a sidecar %s: %v", suffix, err)
		}
	}
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	execMigrationTest(t, conn, "PRAGMA wal_autocheckpoint=0; PRAGMA user_version=1")
	future := uint32(SchemaVersion + 1)
	execMigrationTest(t, conn, "INSERT INTO _migrations VALUES (?, 'future', 'now')", future)
	disk, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	wal, err := os.ReadFile(root.Database + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	read(root, future)
	assertFootprintFile(t, root.Database, disk)
	assertFootprintFile(t, root.Database+"-wal", wal)

	unindexed := testRoot(t)
	writeFootprintFixture(t, unindexed.Dir, filepath.Base(unindexed.Database), string(disk))
	writeFootprintFixture(t, unindexed.Dir, filepath.Base(unindexed.Database)+"-wal", string(wal))
	read(unindexed, future)
	assertFootprintFile(t, unindexed.Database, disk)
	assertFootprintFile(t, unindexed.Database+"-wal", wal)
	if _, err := os.Lstat(unindexed.Database + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("schema observation created SHM: %v", err)
	}

	execMigrationTest(t, conn, "DELETE FROM _migrations WHERE version=?", future)
	execMigrationTest(t, conn, "INSERT INTO _migrations VALUES (?, 'gap', 'now')", future+1)
	if got, err := ReadApplicationSchema(t.Context(), root); got != 0 || !errors.Is(err, errUnknownApplicationSchema) {
		t.Fatalf("gapped history = %d, %v", got, err)
	}
	execMigrationTest(t, conn, "DELETE FROM _migrations WHERE version=?", future+1)
	execMigrationTest(t, conn, "UPDATE _migrations SET name='unverified' WHERE version=1")
	if got, err := ReadApplicationSchema(t.Context(), root); got != 0 || err == nil || !strings.Contains(err.Error(), "has changed") {
		t.Fatalf("renamed migration = %d, %v", got, err)
	}
}

func TestApplicationSchemaObserversDuringWALAdvance(t *testing.T) {
	for _, test := range []struct {
		name     string
		snapshot readOnlySQLiteObserver
		want     error
	}{
		{name: "indexed preview keeps the transaction snapshot", snapshot: withExistingSQLiteReadOnly},
		{name: "handoff refuses the changed WAL", snapshot: observeApplicationSQLite, want: errInspectionWALChanged},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := testRoot(t)
			seedCurrentStorage(t, root)
			db, err := openSQLite(root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			writer, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			execMigrationTest(t, writer, "PRAGMA wal_autocheckpoint=0; PRAGMA user_version=1")
			for _, suffix := range []string{"-wal", "-shm"} {
				if _, err := os.Stat(root.Database + suffix); err != nil {
					t.Fatal(err)
				}
			}

			err = withReadOnlyDatabaseUsing(t.Context(), root, "application schema", 100, test.snapshot, func(r records) error {
				for i := range 2 {
					got, err := observedApplicationSchema(t.Context(), r.tx)
					if got != uint32(SchemaVersion) || err != nil {
						t.Fatalf("read %d: snapshot = %d, %v, want %d", i, got, err, SchemaVersion)
					}
					if i == 0 {
						execMigrationTest(t, writer, "INSERT INTO _migrations VALUES (?, 'future', 'now')", SchemaVersion+1)
					}
				}
				return nil
			})
			if !errors.Is(err, test.want) {
				t.Fatalf("observer error = %v, want %v", err, test.want)
			}
			if got, err := ReadApplicationSchema(t.Context(), root); got != uint32(SchemaVersion+1) || err != nil {
				t.Fatalf("new preview snapshot = %d, %v", got, err)
			}
		})
	}
}

func TestCompiledSchemaCoversGoMigrationSources(t *testing.T) {
	const storagePath = "go/internal/adapters/storage/"
	repo, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	sources, err := CompiledSchemaSources()
	if err != nil {
		t.Fatal(err)
	}
	included := make(map[string]string, len(sources))
	var previous string
	for _, source := range sources {
		if source.Path <= previous {
			t.Fatalf("duplicate or unordered schema source %s", source.Path)
		}
		previous = source.Path
		included[source.Path] = source.SHA256
		body, err := os.ReadFile(filepath.Join(repo, source.Path))
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("%x", sha256.Sum256(body)); source.SHA256 != want {
			t.Errorf("%s digest = %s, want %s", source.Path, source.SHA256, want)
		}
	}

	want := make(map[string]bool)
	for _, owner := range []string{
		"schema.go", "migration_names.go", "migrations.go", "migration_rebuilds.go",
		"hook_queue_schema.go", "hook_queue_bootstrap.go",
	} {
		want[storagePath+owner] = true
	}

	// Lifecycle TEMP objects and the storage opener's transient FTS5 probe
	// are local to a connection. Neither defines persisted database schema.
	ddl := regexp.MustCompile("(?im)(?:^|[;\n])[\t ]*(?:CREATE[\t ]+(?:(?:UNIQUE|VIRTUAL)[\t ]+)?|(?:ALTER|DROP)[\t ]+)(?:TABLE|INDEX|TRIGGER|VIEW)\\b")
	embedSQL := regexp.MustCompile("\\b(?:schema[/\\s]|[^\\s]+\\.sql(?:\\s|$))")
	err = filepath.WalkDir(filepath.Join(repo, "go"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(repo, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		switch {
		case strings.HasSuffix(path, ".sql"):
			want[relative] = true
		case strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, group := range file.Comments {
				for _, comment := range group.List {
					if directive, ok := strings.CutPrefix(comment.Text, "//go:embed "); ok && embedSQL.MatchString(directive) {
						want[relative] = true
					}
				}
			}
			ast.Inspect(file, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				body, _ := strconv.Unquote(literal.Value)
				if relative == storagePath+"store.go" && body == "CREATE VIRTUAL TABLE temp._tmt_fts5_check USING fts5(content); DROP TABLE temp._tmt_fts5_check;" {
					return true
				}
				if ddl.MatchString(body) {
					want[relative] = true
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for path := range want {
		if _, ok := included[path]; !ok {
			t.Errorf("schema source missing from the compiled export: %s", path)
		}
	}
	for path := range included {
		if !want[path] || !(strings.HasPrefix(path, storagePath+"schema/") || filepath.Ext(path) == ".go") {
			t.Errorf("unexpected compiled schema source: %s", path)
		}
	}
}
