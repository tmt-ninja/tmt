//go:build nativecompat

package sqliteopen

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestMixedNativeSQLiteProcess(t *testing.T) {
	const peerEnv = "TMT_GO_SQLITE_RUST_PEER"
	peer := os.Getenv(peerEnv)
	if peer == "" {
		t.Skipf("mixed Go/Rust SQLite check not run: %s is unset", peerEnv)
	}
	if !filepath.IsAbs(peer) {
		t.Fatalf("%s must be an absolute executable path", peerEnv)
	}
	// The native NOFOLLOW flag checks ancestors too. Resolve the private
	// temporary directory, including macOS's /var alias, before opening it.
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "tmt-go.db")
	dsn := fixtureDSN(path)
	db := openFixture(t, configuredFixture(t, dsn, Options{NoCheckpointOnClose: true}))
	fixtureExec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE proof(value INTEGER); INSERT INTO proof VALUES(37)")
	strict := openFixture(t, configuredFixture(t, dsn, Options{NoFollow: true}))
	tx, err := strict.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), "INSERT INTO proof VALUES(5)"); err != nil {
		t.Fatal(err)
	}

	runRust := func(phase string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, peer, path, phase)
		cmd.Dir = directory
		cmd.Env = tmuxtest.Env()
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Rust peer %s: %v\n%s", phase, err, output)
		}
	}
	runRust("before-commit")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	runRust("after-commit")
	checkSum(t, strict, 51)
	if err := strict.Close(); err != nil {
		t.Fatal(err)
	}
	checkSum(t, db, 51)
	mainBefore, walBefore := fixtureBytes(t, path), fixtureBytes(t, path+"-wal")
	if len(walBefore) == 0 {
		t.Fatal("fixture has no WAL frames after writes from Go and Rust")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if fixtureBytes(t, path) != mainBefore || fixtureBytes(t, path+"-wal") != walBefore {
		t.Fatal("opted-in last Go close changed database or WAL bytes")
	}
	runRust("after-close")
}
