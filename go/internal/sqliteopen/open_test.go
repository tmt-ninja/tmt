package sqliteopen

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
	"modernc.org/libc"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, os.Getenv(peerPhase) != "")) }

func openFixture(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func fixtureDSN(path string) url.URL {
	return url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout%280%29"}
}

func configuredFixture(t *testing.T, dsn url.URL, options Options) string {
	t.Helper()
	value, err := ConfigureDSN(dsn, options)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func fixtureExec(t *testing.T, db *sql.DB, statement string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), statement); err != nil {
		t.Fatal(err)
	}
}

func fixtureBytes(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func sqliteCode(err error, code int) bool {
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == code
}

func TestNoCheckpointOnClosePreservesWAL(t *testing.T) {
	for _, tc := range []struct {
		name  string
		optIn bool
	}{
		{"stock", false},
		{"opted-in", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "proof.db")
			dsn := fixtureDSN(path)
			db := openFixture(t, configuredFixture(t, dsn, Options{NoCheckpointOnClose: tc.optIn}))
			fixtureExec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE proof(value INTEGER); INSERT INTO proof VALUES(37)")
			mainBefore, walBefore := fixtureBytes(t, path), fixtureBytes(t, path+"-wal")
			if len(walBefore) == 0 {
				t.Fatal("fixture has no committed WAL")
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.optIn {
				if fixtureBytes(t, path) != mainBefore || fixtureBytes(t, path+"-wal") != walBefore {
					t.Fatal("opted-in close changed the database or WAL")
				}
			} else {
				if _, err := os.Stat(path + "-wal"); !os.IsNotExist(err) {
					t.Fatalf("stock close did not remove its WAL: %v", err)
				}
				if fixtureBytes(t, path) == mainBefore {
					t.Fatal("stock close did not checkpoint")
				}
			}
			stock := openFixture(t, dsn.String())
			checkSum(t, stock, 37)
		})
	}
}

func TestExplicitCheckpointDoesNotWaitForStockReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proof.db")
	dsn := fixtureDSN(path)
	writer := openFixture(t, configuredFixture(t, dsn, Options{NoCheckpointOnClose: true}))
	fixtureExec(t, writer, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE proof(value INTEGER); INSERT INTO proof VALUES(37)")
	stock := openFixture(t, dsn.String())
	reader, err := stock.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	var value int
	if err := reader.QueryRowContext(t.Context(), "SELECT value FROM proof").Scan(&value); err != nil || value != 37 {
		t.Fatalf("stock reader = %d, %v", value, err)
	}
	fixtureExec(t, writer, "INSERT INTO proof VALUES(5)")
	checkpoint := func(want int) {
		t.Helper()
		var busy, log, copied int
		err := writer.QueryRowContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &copied)
		if err != nil || busy != want {
			t.Fatalf("checkpoint = busy %d, log %d, copied %d, %v", busy, log, copied, err)
		}
	}
	checkpoint(1)
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkpoint(0)
	checkSum(t, stock, 42)
}

// Test-only VFS callback state is set before the test connection opens.
var swapLeaf, swapTarget string
var swapErr error

func swapAfterFullPath(tls *libc.TLS, vfs, path uintptr, size int32, out uintptr) int32 {
	code := noFollowFullPath(tls, vfs, path, size, out)
	if code == sqlite3.SQLITE_OK && libc.GoString(path) == swapLeaf {
		swapErr = os.Symlink(swapTarget, swapLeaf)
	}
	return code
}

func TestNoFollowVFSRefusesLeafSwapAndSharesNativeWAL(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path, alias := filepath.Join(root, "proof.db"), filepath.Join(root, "alias.db")
	dsn := fixtureDSN(path)
	writer := openFixture(t, configuredFixture(t, dsn, Options{NoFollow: true}))
	fixtureExec(t, writer, "PRAGMA journal_mode=WAL; CREATE TABLE proof(value INTEGER); INSERT INTO proof VALUES(37)")
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	aliasDSN := fixtureDSN(alias)
	refused := openFixture(t, configuredFixture(t, aliasDSN, Options{NoFollow: true}))
	if err := refused.PingContext(t.Context()); !sqliteCode(err, sqlite3.SQLITE_CANTOPEN) {
		t.Fatalf("existing symlink = %v", err)
	}
	stock := openFixture(t, aliasDSN.String())
	checkSum(t, stock, 37)

	swapLeaf, swapTarget = filepath.Join(root, "swapped.db"), path
	tls := libc.NewTLS()
	defer tls.Close()
	const swapVFS = "tmt-go-test-swap-vfs"
	handle, err := registerUnixClone(tls, parentVFS, swapVFS, callbackAddress(swapAfterFullPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		sqlite3.Xsqlite3_vfs_unregister(tls, handle)
		libc.Xfree(tls, (*sqlite3.Tsqlite3_vfs)(sqlitePointer(handle)).FzName)
		libc.Xfree(tls, handle)
	}()
	swapDSN := fixtureDSN(swapLeaf)
	swapDSN.RawQuery += "&vfs=" + swapVFS
	swapped := openFixture(t, swapDSN.String())
	err = swapped.PingContext(t.Context())
	if closeErr := swapped.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if _, statErr := os.Lstat(swapLeaf); statErr != nil || swapErr != nil || !sqliteCode(err, sqlite3.SQLITE_CANTOPEN) {
		t.Fatalf("post-resolution swap = inserted %v, stat %v, open %v", swapErr, statErr, err)
	}

	tx, err := writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), "INSERT INTO proof VALUES(5)"); err != nil {
		t.Fatal(err)
	}
	runStock := func(phase string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestStockVFSProcess$")
		cmd.Env = append(tmuxtest.Env(), "TMT_SQLITEOPEN_TEST_DB="+path, "TMT_SQLITEOPEN_TEST_PHASE="+phase)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stock SQLite process %s: %v\n%s", phase, err, out)
		}
	}
	runStock("before-commit")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	runStock("after-commit")
	checkSum(t, writer, 51)
}

func TestStockVFSProcess(t *testing.T) {
	path := os.Getenv("TMT_SQLITEOPEN_TEST_DB")
	if path == "" {
		t.Skip("subprocess helper")
	}
	dsn := fixtureDSN(path)
	db := openFixture(t, dsn.String())
	if os.Getenv("TMT_SQLITEOPEN_TEST_PHASE") == "before-commit" {
		checkSum(t, db, 37)
		_, err := db.ExecContext(t.Context(), "INSERT INTO proof VALUES(9)")
		if !sqliteCode(err, sqlite3.SQLITE_BUSY) {
			t.Fatalf("stock writer under wrapped writer = %v", err)
		}
		return
	}
	checkSum(t, db, 42)
	fixtureExec(t, db, "INSERT INTO proof VALUES(9)")
}

func checkSum(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var value int
	if err := db.QueryRowContext(t.Context(), "SELECT SUM(value) FROM proof").Scan(&value); err != nil || value != want {
		t.Fatalf("snapshot sum = %d, %v, want %d", value, err, want)
	}
}
