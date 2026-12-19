package extstate

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testMigrations = []Migration{
	{"documents", "CREATE TABLE documents(kind TEXT NOT NULL, key TEXT NOT NULL, body BLOB NOT NULL, PRIMARY KEY(kind, key)) WITHOUT ROWID;"},
	{"notes", "CREATE TABLE notes(id INTEGER PRIMARY KEY, text TEXT NOT NULL);"},
}

func openTestStore(t *testing.T, root string, migrations []Migration) (*Store, error) {
	t.Helper()
	layout, err := OpenLayout(root, "ops", []string{"ops.db"})
	if err != nil {
		t.Fatal(err)
	}
	return OpenStore(t.Context(), layout, "ops.db", migrations, "Run the same command again.")
}

func TestStoreMigratesWritesAndReadsLikeTheNativeStore(t *testing.T) {
	root := t.TempDir()
	store, err := openTestStore(t, root, testMigrations[:1])
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), func(tx *Tx) error {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO documents VALUES('checklist','k',x'7b7d')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("refused")
	if err := store.Write(t.Context(), func(tx *Tx) error {
		tx.ExecContext(t.Context(), "INSERT INTO documents VALUES('checklist','gone',x'00')")
		return refused
	}); err != refused {
		t.Fatal(err)
	}
	store.Close()
	// A later binary adds a migration; history stays the declared prefix.
	store, err = openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var count int
	var names string
	if err := store.Read(t.Context(), func(tx *Tx) error {
		if err := tx.QueryRowContext(t.Context(), "SELECT count(*) FROM documents").Scan(&count); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), "SELECT group_concat(name, ',') FROM _tmt_state_migrations ORDER BY version").Scan(&names)
	}); err != nil {
		t.Fatal(err)
	}
	if count != 1 || names != "documents,notes" {
		t.Fatal(count, names)
	}
	err = store.Read(t.Context(), func(tx *Tx) error {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO notes(text) VALUES('x')")
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatal("a read snapshot wrote:", err)
	}
	var mode string
	store.conn.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode)
	info, _ := os.Stat(filepath.Join(root, "ops", "ops.db"))
	dir, _ := os.Stat(filepath.Join(root, "ops"))
	if mode != "wal" || info.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
		t.Fatal(mode, info.Mode(), dir.Mode())
	}
}

func TestStoreRefusesNewerForeignAndUnsafeState(t *testing.T) {
	root := t.TempDir()
	store, err := openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	var state *Error
	if _, err := openTestStore(t, root, testMigrations[:1]); !errors.As(err, &state) || !state.Newer() {
		t.Fatal(err)
	}
	if _, err := openTestStore(t, root, []Migration{testMigrations[0], {"other", "CREATE TABLE x(a);"}}); err == nil || !strings.HasSuffix(err.Error(), "store migration history is not the declared prefix; it was not changed") {
		t.Fatal(err)
	}
	foreign := t.TempDir()
	os.Mkdir(filepath.Join(foreign, "ops"), 0o700)
	db, _ := sql.Open("sqlite", filepath.Join(foreign, "ops", "ops.db"))
	db.ExecContext(context.Background(), "CREATE TABLE mine(a)")
	db.Close()
	os.Chmod(filepath.Join(foreign, "ops", "ops.db"), 0o600)
	if _, err := openTestStore(t, foreign, testMigrations); err == nil || !strings.HasSuffix(err.Error(), "store has no recognized migration history; it was not changed") {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(root, "ops", "ops.db"), 0o644)
	if _, err := openTestStore(t, root, testMigrations); err == nil || !strings.HasSuffix(err.Error(), "state must have the required owner, mode and regular-file type") {
		t.Fatal(err)
	}
}

// A sidecar that another SQLite writer deletes while it is being admitted is
// absent, not a refusal: a rollback journal lives only for one commit.
func TestSidecarVanishingDuringAdmissionIsAbsent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ops.db-journal")
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				file.Close()
			}
			os.Remove(path)
		}
	}()
	defer func() { close(stop); <-done }()
	for i := 0; i < 200000; i++ {
		if _, err := admitExistingFile(path, "admit SQLite sidecar"); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
}
