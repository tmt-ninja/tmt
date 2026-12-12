package colabstore

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modernc.org/sqlite"
)

func previousStore(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "colab")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, databaseName)
	if err := prepareDatabase(dir, true); err != nil {
		t.Fatal(err)
	}
	db, err := openColabSQLite(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	steps, err := schemaSteps()
	if err != nil {
		t.Fatal(err)
	}
	for i, step := range steps[:29] {
		if _, err := db.ExecContext(t.Context(), step); err != nil {
			t.Fatalf("schema %d: %v", i+1, err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `PRAGMA user_version=29;
		INSERT INTO project_meta(name,prefix) VALUES ('','W');
		INSERT INTO work_counters(prefix,next) VALUES ('W',1);
		INSERT INTO pages(page,epoch) VALUES ('page','1');`); err != nil {
		t.Fatal(err)
	}
	return root, path
}

func readStoreShape(t *testing.T, path string, version, ledger, audit int) {
	t.Helper()
	db, err := openColabSQLite(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows := []struct {
		sql  string
		want int
	}{
		{"PRAGMA user_version", version},
		{"SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='recovery_operations'", ledger},
		{"SELECT count(*) FROM pragma_table_info('pages') WHERE name='history_reclaimed_at_ms'", audit},
		{"SELECT count(*) FROM pages WHERE page='page' AND epoch='1'", 1},
	}
	for _, row := range rows {
		var got int
		if err := db.QueryRowContext(t.Context(), row.sql).Scan(&got); err != nil || got != row.want {
			t.Fatalf("%q = %d, %v; want %d", row.sql, got, err, row.want)
		}
	}
}

func TestColabUpgradeSnapshotsOnceOwnerOnlyAndKeepsNewestOtherCopy(t *testing.T) {
	root, path := previousStore(t)
	for _, prior := range []uint32{3, 7, 41} {
		makePriorBackup(t, path, prior)
	}
	s, err := Open(t.Context(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	copy := filepath.Join(filepath.Dir(path), backupName(path, 29))
	info, err := os.Lstat(copy)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("backup file info = %v, %v", info, err)
	}
	readStoreShape(t, copy, 29, 0, 0)
	readStoreShape(t, path, 30, 1, 1)
	backups := schemaBackups(path)
	if len(backups) != 2 || backups[0].version != 41 || backups[1].version != 29 {
		t.Fatalf("kept backups = %+v; want 41 and 29", backups)
	}
}

func TestColabSchema30CommitFailureRollsBackLedgerAuditAndVersion(t *testing.T) {
	root, path := previousStore(t)
	ctx := t.Context()
	db, err := openColabSQLite(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reader, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	var count int
	if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&count); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, root, nil)
	if s != nil {
		_ = s.Close()
		t.Fatal("writer committed while the reader held a shared lock")
	}
	var failure *sqlite.Error
	if !errors.As(err, &failure) || failure.Code()&0xff != 5 {
		t.Fatalf("upgrade error = %v; want SQLite busy", err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	readStoreShape(t, path, 29, 0, 0)
	readStoreShape(t, filepath.Join(filepath.Dir(path), backupName(path, 29)), 29, 0, 0)
	s, err = Open(ctx, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	readStoreShape(t, path, 30, 1, 1)
}

func TestColabNewerStoreNamesNewestOpenableCopy(t *testing.T) {
	root, path := previousStore(t)
	db, err := openColabSQLite(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version=31"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, prior := range []uint32{3, 30, 31} {
		makePriorBackup(t, path, prior)
	}
	for _, opener := range []func(context.Context, string) (*Store, error){Read, WriteExisting, func(ctx context.Context, root string) (*Store, error) {
		return Open(ctx, root, nil)
	}} {
		s, err := opener(t.Context(), root)
		if s != nil {
			_ = s.Close()
			t.Fatal("opened a newer schema")
		}
		var failure *SchemaError
		want := filepath.Join(filepath.Dir(path), backupName(path, 30))
		// The store names the backup under the resolved directory; compare
		// both sides resolved (macOS's temp dir is /var -> /private/var).
		if !errors.As(err, &failure) || failure.Version != 31 || realPath(t, failure.Backup) != realPath(t, want) ||
			failure.Code() != "COLAB_STORE_NEWER" {
			t.Fatalf("newer schema = %v; want backup %s", err, want)
		}
	}
	readStoreShape(t, path, 31, 0, 0)
}

func makePriorBackup(t *testing.T, path string, version uint32) {
	t.Helper()
	fixture := filepath.Join(filepath.Dir(path), backupName(path, version))
	if err := os.WriteFile(fixture, []byte("retained backup"), 0600); err != nil {
		t.Fatal(err)
	}
}

func storeBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// realPath resolves path's symlinks, so a test compares the file rather than
// one spelling of its directory.
func realPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return resolved
}
