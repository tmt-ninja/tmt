package storage

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const codexIndexThread = "019a0000-0000-7000-8000-000000000000"

func codexIndexFixture(t *testing.T, definition string, change ...string) string {
	t.Helper()
	database := filepath.Join(t.TempDir(), "state_5.sqlite")
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	statements := append([]string{"CREATE TABLE threads (" + definition + ")"}, change...)
	for _, statement := range statements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if _, err := db.ExecContext(t.Context(), "INSERT OR IGNORE INTO threads(id, rollout_path, source) VALUES(?, '/rollout.jsonl', 'cli')",
		codexIndexThread); err != nil && definition == codexIndexShapeDef && len(change) == 0 {
		t.Fatal(err)
	}
	return database
}

const codexIndexShapeDef = "id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL, source TEXT NOT NULL"

func readCodexIndex(t *testing.T, database string) (string, error) {
	t.Helper()
	before, _ := os.ReadFile(database)
	rollout, err := ReadCodexThreadRollout(t.Context(), database, codexIndexThread)
	if after, _ := os.ReadFile(database); !bytes.Equal(before, after) {
		t.Fatal("the index read changed the database")
	}
	return rollout, err
}

// Native drivers/codex/caller_session/tests.rs: the captured root is read only
// and by exact ID; additive columns, including Codex 0.165's parent link, are
// accepted; a linked thread or another source is not root.
func TestCodexThreadIndexReadsAnExactRootThreadOnly(t *testing.T) {
	database := codexIndexFixture(t, codexIndexShapeDef)
	if rollout, err := readCodexIndex(t, database); err != nil || rollout != "/rollout.jsonl" {
		t.Fatalf("root thread = %q, %v", rollout, err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(database + suffix); !os.IsNotExist(err) {
			t.Fatalf("read created %s", suffix)
		}
	}
	if _, err := ReadCodexThreadRollout(t.Context(), database, "unrelated"); !errors.Is(err, core.CallerSessionIndexUnavailable) {
		t.Fatalf("unrelated thread = %v", err)
	}
	for _, change := range []string{
		"ALTER TABLE threads ADD COLUMN attached_thread_parent_id TEXT",
		"ALTER TABLE threads ADD COLUMN unknown TEXT",
	} {
		if _, err := readCodexIndex(t, codexIndexFixture(t, codexIndexShapeDef, change)); err != nil {
			t.Fatalf("%s: %v", change, err)
		}
	}
	linked := codexIndexFixture(t, codexIndexShapeDef+", attached_thread_parent_id TEXT")
	db, err := sql.Open("sqlite", linked)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, update := range []string{
		"UPDATE threads SET attached_thread_parent_id = '019a0000-0000-7000-8000-000000000001'",
		"UPDATE threads SET attached_thread_parent_id = NULL, source = 'subagent'",
	} {
		if _, err := db.ExecContext(t.Context(), update); err != nil {
			t.Fatal(err)
		}
		if _, err := readCodexIndex(t, linked); !errors.Is(err, core.CallerSessionNotRoot) {
			t.Fatalf("%s: %v", update, err)
		}
	}
}

// Native changed_index_columns_table_and_missing_database_refuse_without_repair,
// a_read_column_with_another_shape_refuses and
// held_index_refuses_immediately_and_missing_wal_shm_is_not_created.
func TestCodexThreadIndexRefusesChangedShapeAndUnavailableState(t *testing.T) {
	for _, definition := range []string{
		"id TEXT PRIMARY KEY, rollout_path TEXT, source TEXT NOT NULL",
		"id TEXT, rollout_path TEXT NOT NULL, source TEXT NOT NULL",
		"id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL, source BLOB NOT NULL",
		"id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL",
		codexIndexShapeDef + ", attached_thread_parent_id INTEGER",
	} {
		if _, err := readCodexIndex(t, codexIndexFixture(t, definition)); !errors.Is(err, core.CallerSessionIndexShape) {
			t.Fatalf("%s: %v", definition, err)
		}
	}
	dropped := codexIndexFixture(t, codexIndexShapeDef, "DROP TABLE threads")
	if _, err := readCodexIndex(t, dropped); !errors.Is(err, core.CallerSessionIndexShape) {
		t.Fatalf("dropped table: %v", err)
	}

	missing := filepath.Join(t.TempDir(), "state_5.sqlite")
	if _, err := ReadCodexThreadRollout(t.Context(), missing, codexIndexThread); !errors.Is(err, core.CallerSessionIndexUnavailable) {
		t.Fatalf("missing database: %v", err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatal("a missing database was created")
	}
	database := codexIndexFixture(t, codexIndexShapeDef)
	link := filepath.Join(filepath.Dir(database), "linked.sqlite")
	if err := os.Symlink(database, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCodexThreadRollout(t.Context(), link, codexIndexThread); !errors.Is(err, core.CallerSessionIndexUnavailable) {
		t.Fatalf("linked database: %v", err)
	}

	holder, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	conn, err := holder.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCodexThreadRollout(t.Context(), database, codexIndexThread); !errors.Is(err, core.CallerSessionIndexUnavailable) {
		t.Fatalf("held index: %v", err)
	}
	if _, err := conn.ExecContext(t.Context(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	wal := database + "-wal"
	if err := os.WriteFile(wal, []byte("held WAL without shared memory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCodexThreadRollout(t.Context(), database, codexIndexThread); !errors.Is(err, core.CallerSessionIndexUnavailable) {
		t.Fatalf("WAL without shared memory: %v", err)
	}
	if _, err := os.Lstat(database + "-shm"); !os.IsNotExist(err) {
		t.Fatal("shared memory was created")
	}
	if body, _ := os.ReadFile(wal); string(body) != "held WAL without shared memory" {
		t.Fatal("the WAL was changed")
	}
}
