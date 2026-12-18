package sqliteopen

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	peerPath  = "TMT_GO_SQLITE_PEER_PATH"
	peerPhase = "TMT_GO_SQLITE_PEER_PHASE"
)

// Locks, WAL visibility and the opted-in last close across two processes.
func TestSQLiteAcrossProcesses(t *testing.T) {
	// The NOFOLLOW flag checks ancestors too. Resolve the private temporary
	// directory, including macOS's /var alias, before opening it.
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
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

	runPeer := func(phase, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, self, "-test.run=^TestSQLitePeer$")
		cmd.Dir = directory
		cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+directory, "TMPDIR="+os.TempDir(),
			"TMT_HOME="+filepath.Join(directory, "native"), "TMT_GO_HOME="+filepath.Join(directory, "go"), peerPath+"="+path, peerPhase+"="+phase)
		if output, err := clitest.CombinedOutput(cmd); err != nil {
			t.Fatalf("peer %s: %v\n%s", phase, err, output)
		}
		if got := fixtureBytes(t, filepath.Join(directory, phase)); got != want {
			t.Fatalf("peer %s completion = %q, want %q", phase, got, want)
		}
	}
	runPeer("before-commit", "snapshot=37 writer=busy")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	runPeer("after-commit", "snapshot=42 inserted=1")
	checkSum(t, strict, 51)
	if err := strict.Close(); err != nil {
		t.Fatal(err)
	}
	checkSum(t, db, 51)
	mainBefore, walBefore := fixtureBytes(t, path), fixtureBytes(t, path+"-wal")
	if len(walBefore) == 0 {
		t.Fatal("fixture has no WAL frames after writes from both processes")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if fixtureBytes(t, path) != mainBefore || fixtureBytes(t, path+"-wal") != walBefore {
		t.Fatal("opted-in last close changed database or WAL bytes")
	}
	runPeer("after-close", "snapshot=51")
}

// TestSQLitePeer runs in the separate process TestSQLiteAcrossProcesses starts.
func TestSQLitePeer(t *testing.T) {
	phase := os.Getenv(peerPhase)
	if phase == "" {
		t.Skip("only used as a subprocess of TestSQLiteAcrossProcesses")
	}
	path := os.Getenv(peerPath)
	dsn := configuredFixture(t, fixtureDSN(path), Options{NoFollow: true, NoCheckpointOnClose: true})
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var sum int
	if err := db.QueryRowContext(t.Context(), "SELECT SUM(value) FROM proof").Scan(&sum); err != nil {
		t.Fatal(err)
	}
	report := fmt.Sprintf("snapshot=%d", sum)
	switch phase {
	case "before-commit":
		if _, err := db.ExecContext(t.Context(), "BEGIN IMMEDIATE"); !sqliteCode(err, sqlite3.SQLITE_BUSY) {
			t.Fatalf("writer during the parent's transaction = %v, want SQLITE_BUSY", err)
		}
		report += " writer=busy"
	case "after-commit":
		result, err := db.ExecContext(t.Context(), "INSERT INTO proof VALUES(9)")
		if err != nil {
			t.Fatal(err)
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			t.Fatal(err)
		}
		report += fmt.Sprintf(" inserted=%d", inserted)
	case "after-close":
	default:
		t.Fatalf("unexpected phase %q", phase)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), phase), []byte(report), 0600); err != nil {
		t.Fatal(err)
	}
}
