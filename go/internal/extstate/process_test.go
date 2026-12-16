package extstate

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, os.Getenv("TMT_TEST_STATE_WRITER") != "")) }

// Re-exec this test binary only. A closed stdin releases all the writers
// together. The crash paths deliberately bypass Store.Close and rollback.
func TestStateWriterProcess(t *testing.T) {
	root := os.Getenv("TMT_TEST_STATE_DIRECTORY")
	if root == "" {
		return
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
	id := os.Getenv("TMT_TEST_STATE_WRITER")
	if id == "probe" {
		// An independent process sees only committed rows and cannot
		// take the WAL write lock while the parent owns it.
		db, err := sql.Open("sqlite", filepath.Join(root, "ops", "ops.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRow("SELECT count(*) FROM notes").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if _, err := db.Exec("BEGIN IMMEDIATE"); !busy(err) {
			t.Fatalf("concurrent writer got %v, want busy", err)
		}
		return
	}
	s, err := openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatalf("%v cause=%v", err, errors.Unwrap(err))
	}
	defer s.Close()
	err = s.Write(t.Context(), func(tx *Tx) error {
		if _, err := tx.ExecContext(t.Context(), "INSERT INTO notes(text) VALUES(?)", id); err != nil {
			return err
		}
		if id == "before" {
			os.Exit(31)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if id == "after" {
		os.Exit(32)
	}
	d, err := New(root, filepath.Join(root, "doc"), 64, "retry")
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Update(t.Context(), func(current []byte) ([]byte, error) { return append(current, id...), nil }); err != nil {
		t.Fatal(err)
	}
}

func stateWriterContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func writerEnv(t *testing.T, root, id string) []string {
	return append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), "HOME="+t.TempDir(), "TMT_HOME="+root, "TMT_TEST_STATE_DIRECTORY="+root, "TMT_TEST_STATE_WRITER="+id)
}

func TestEightProcessesMigrateAndUpdateBothStoresOnce(t *testing.T) {
	root := t.TempDir()
	gate, release, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	var writers []*exec.Cmd
	var output [8]bytes.Buffer
	defer func() {
		release.Close()
		for _, cmd := range writers {
			if cmd.ProcessState == nil {
				cmd.Wait()
			}
		}
	}()
	for i := range output {
		cmd := exec.CommandContext(stateWriterContext(t), os.Args[0], "-test.run=^TestStateWriterProcess$")
		cmd.Env = writerEnv(t, root, fmt.Sprint(i))
		cmd.Stdout, cmd.Stderr, cmd.Stdin = &output[i], &output[i], gate
		if err = clitest.Start(cmd); err != nil {
			t.Fatal(err)
		}
		writers = append(writers, cmd)
	}
	if err = release.Close(); err != nil {
		t.Fatal(err)
	}
	for i, cmd := range writers {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("writer %d: %v %s", i, err, output[i].String())
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "doc"))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(data)
	if string(data) != "01234567" {
		t.Fatalf("document mutations %q", data)
	}
	s, err := openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var ids, migrations string
	if err = s.conn.QueryRowContext(t.Context(), "SELECT group_concat(text,'') FROM (SELECT text FROM notes ORDER BY text)").Scan(&ids); err != nil || ids != "01234567" {
		t.Fatal(ids, err)
	}
	if err = s.conn.QueryRowContext(t.Context(), "SELECT group_concat(name,',') FROM (SELECT name FROM _tmt_state_migrations ORDER BY version)").Scan(&migrations); err != nil || migrations != "documents,notes" {
		t.Fatal(migrations, err)
	}
}

func TestAbruptExitRollsBackOnlyUncommittedWrites(t *testing.T) {
	root := t.TempDir()
	for i, id := range []string{"before", "after"} {
		cmd := exec.CommandContext(stateWriterContext(t), os.Args[0], "-test.run=^TestStateWriterProcess$")
		cmd.Env = writerEnv(t, root, id)
		out, err := clitest.CombinedOutput(cmd)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 31+i {
			t.Fatalf("%s: %v %s", id, err, out)
		}
		s, err := openTestStore(t, root, testMigrations)
		if err != nil {
			t.Fatal(err)
		}
		var rows string
		err = s.conn.QueryRowContext(t.Context(), "SELECT coalesce(group_concat(text,','),'') FROM notes").Scan(&rows)
		if closeErr := s.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || rows != []string{"", "after"}[i] {
			t.Fatal(id, rows, err)
		}
	}
}

func TestClosingSecondStorePreservesLiveWriteLock(t *testing.T) {
	root := t.TempDir()
	first, err := openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	ctx := t.Context()
	err = first.Write(ctx, func(tx *Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO notes VALUES (1,'pending')"); err != nil {
			return err
		}
		if err := second.Close(); err != nil {
			return err
		}
		cmd := exec.CommandContext(stateWriterContext(t), os.Args[0], "-test.run=^TestStateWriterProcess$")
		cmd.Env = writerEnv(t, root, "probe")
		if out, err := clitest.CombinedOutput(cmd); err != nil {
			return fmt.Errorf("independent lock check: %w %s", err, out)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if err := first.conn.QueryRowContext(ctx, "SELECT text FROM notes WHERE id=1").Scan(&got); err != nil || got != "pending" {
		t.Fatal(got, err)
	}
}
