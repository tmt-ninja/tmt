package colabstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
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
	for _, prior := range []uint32{3, 7, 40, 41} {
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

func writeExisting(ctx context.Context, root string) (*Store, error) {
	return openExisting(ctx, root, true)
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
	for _, opener := range []func(context.Context, string) (*Store, error){Read, writeExisting, func(ctx context.Context, root string) (*Store, error) {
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

func openAndClose(t *testing.T, root string) {
	t.Helper()
	s, err := Open(t.Context(), root, func(err error) { t.Errorf("store preparation: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func editDatabase(t *testing.T, path, query string) {
	t.Helper()
	db, err := openColabSQLite(path, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), query)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyConversionReclaimsSpaceWithoutSchemaBackup(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "colab", databaseName)
	openAndClose(t, root)
	editDatabase(t, path, `PRAGMA auto_vacuum=NONE; VACUUM;
	CREATE TABLE marker(value BLOB); INSERT INTO marker VALUES(zeroblob(1048576));
	DELETE FROM marker; INSERT INTO marker VALUES(X'0102');`)
	before := storeBytes(t, path)
	openAndClose(t, root)
	after := storeBytes(t, path)
	if len(after) >= len(before) {
		t.Fatalf("size %d -> %d", len(before), len(after))
	}
	s, err := Read(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	assertCount(t, s, "PRAGMA auto_vacuum", 2)
	assertCount(t, s, "PRAGMA user_version", SchemaVersion)
	assertCount(t, s, "SELECT count(*) FROM marker WHERE value=X'0102'", 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	openAndClose(t, root)
	// Turning the log on and off again counts in SQLite's header of 100 bytes.
	if !bytes.Equal(after[100:], storeBytes(t, path)[100:]) || len(schemaBackups(path)) != 0 {
		t.Fatal("reopening current store changed bytes or created backup")
	}
}

func TestBusyConversionKeepsStoreUsableAndRetriesOnOpen(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "colab", databaseName)
	openAndClose(t, root)
	editDatabase(t, path, `PRAGMA auto_vacuum=NONE; VACUUM; CREATE TABLE marker(value TEXT); INSERT INTO marker VALUES('saved');`)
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
	var value string
	if err := reader.QueryRowContext(ctx, "SELECT value FROM marker").Scan(&value); err != nil || value != "saved" {
		t.Fatalf("reader %q: %v", value, err)
	}
	var warning error
	s, err := Open(ctx, root, func(err error) { warning = err })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var busy *sqlite.Error
	if !errors.As(warning, &busy) || busy.Code()&0xff != 5 {
		t.Fatalf("expected busy warning, got %v", warning)
	}
	assertCount(t, s, "SELECT count(*) FROM marker WHERE value='saved'", 1)
	var mode int
	if err := reader.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil || mode != 0 {
		t.Fatalf("reader mode %d: %v", mode, err)
	}
	if err := errors.Join(s.Close(), reader.Rollback()); err != nil {
		t.Fatal(err)
	}
	openAndClose(t, root)
	current, err := Read(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	assertCount(t, current, "PRAGMA auto_vacuum", 2)
	assertCount(t, current, "SELECT count(*) FROM marker WHERE value='saved'", 1)
	if len(schemaBackups(path)) != 0 {
		t.Fatal("physical conversion created a backup")
	}
}

func TestBlockedSnapshotPreservesPriorDatabase(t *testing.T) {
	root, path := previousStore(t)
	dir := filepath.Dir(path)
	blocker := filepath.Join(dir, backupName(path, 29)+".partial")
	if err := os.Mkdir(blocker, 0700); err != nil {
		t.Fatal(err)
	}
	before := storeBytes(t, path)
	s, err := Open(t.Context(), root, nil)
	if s != nil {
		_ = s.Close()
		t.Fatal("upgraded without a backup")
	}
	var failure *BackupError
	if !errors.As(err, &failure) || failure.Code() != "COLAB_STORE_BACKUP_FAILED" || failure.Error() != "Colab could not save a backup of this space before updating it. Nothing was changed." {
		t.Fatalf("wrong backup error: %v", err)
	}
	if !bytes.Equal(storeBytes(t, path), before) || len(schemaBackups(path)) != 0 {
		t.Fatal("failed snapshot changed store or published backup")
	}
	readStoreShape(t, path, 29, 0, 0)
}

func TestSameSchemaReplacesCopyAndLeavesUnrelatedNames(t *testing.T) {
	root, path := previousStore(t)
	dir := filepath.Dir(path)
	others := []string{"space.db.pre-v09.bak", "space.db.pre-v+5.bak", "space.db.pre-v1.bak.partial", "other.db.pre-v2.bak"}
	for _, name := range others {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("untouched"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	makePriorBackup(t, path, 3)
	makePriorBackup(t, path, 7)
	openAndClose(t, root)
	check := func() {
		t.Helper()
		backups := schemaBackups(path)
		if len(backups) != 2 || backups[0].version != 29 || backups[1].version != 7 {
			t.Fatalf("unexpected backups %+v", backups)
		}
		for _, name := range others {
			if string(storeBytes(t, filepath.Join(dir, name))) != "untouched" {
				t.Errorf("modified %s", name)
			}
		}
	}
	check()
	editDatabase(t, path, `DROP TABLE recovery_operations; ALTER TABLE pages DROP COLUMN history_reclaimed_at_ms;
	PRAGMA user_version=29; CREATE TABLE marker(x); INSERT INTO marker VALUES(42);`)
	openAndClose(t, root)
	check()
	snapshot := filepath.Join(dir, backupName(path, 29))
	readStoreShape(t, snapshot, 29, 0, 0)
	db, err := openColabSQLite(snapshot, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var marker int
	if err := db.QueryRowContext(t.Context(), "SELECT x FROM marker").Scan(&marker); err != nil || marker != 42 {
		t.Fatalf("replacement snapshot marker %d: %v", marker, err)
	}
}

func TestMidMigrationFailureRetainsSnapshotAndOlderCopies(t *testing.T) {
	root, path := previousStore(t)
	editDatabase(t, path, `DROP TABLE project_pins; PRAGMA user_version=17;`)
	// Step 18 creates project_pins and then collides with project_pin_choice.
	for _, version := range []uint32{3, 7} {
		makePriorBackup(t, path, version)
	}
	s, err := Open(t.Context(), root, nil)
	if s != nil {
		_ = s.Close()
		t.Fatal("unexpected migration success")
	}
	if err == nil || !strings.Contains(err.Error(), "Colab schema 18") || !strings.Contains(err.Error(), "project_pin_choice") {
		t.Fatalf("wrong failure: %v", err)
	}
	for _, version := range []uint32{3, 7} {
		if string(storeBytes(t, filepath.Join(filepath.Dir(path), backupName(path, version)))) != "retained backup" {
			t.Fatal("pruned older copy")
		}
	}
	for _, file := range []string{path, filepath.Join(filepath.Dir(path), backupName(path, 17))} {
		readStoreShape(t, file, 17, 0, 0)
		db, err := openColabSQLite(file, false)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var count int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE name='project_pins'").Scan(&count); err != nil || count != 0 {
			t.Fatalf("partial migration in %s: %v", file, err)
		}
	}
}

// Only a wait that SQLite gave up is a busy space. A conflict in what was read
// stays one.
func TestBusyIsNoConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), databaseName)
	writer, err := sql.Open("sqlite", "file:"+path+"?_txlock=exclusive")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Exec("CREATE TABLE proof(value INTEGER)"); err != nil {
		t.Fatal(err)
	}
	db, err := sqliteopen.OpenStill("file:" + path + "?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{db: db}
	defer s.Close()
	if err := s.AtOneMoment(t.Context(), func() error { return ErrConflict }); err != ErrConflict || Busy(err) {
		t.Fatal(err)
	}
	tx, err := writer.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := s.AtOneMoment(t.Context(), func() error { t.Error("read a locked space"); return nil }); !Busy(err) {
		t.Fatal(err)
	}
}
