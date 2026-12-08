package cli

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
	"runtime"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func seedTalkInterruptStore(t *testing.T, ctx context.Context, world string) home.Root {
	t.Helper()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	_, recipient, sender := requestIdentitiesFixture()
	now := uint64(wallClock{}.NowMs())
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(*recipient, now); err != nil {
			return err
		}
		return tx.Identities().Insert(*sender, now)
	})
	if err := errors.Join(err, store.Close()); err != nil {
		t.Fatal(err)
	}
	return root
}

func assertTalkInterruptRows(t *testing.T, root home.Root, attempts int) {
	t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(root.Database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for table, want := range map[string]int{"request_attempts": attempts, "request_responses": 0} {
		var got int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&got); err != nil || got != want {
			t.Fatalf("%s count = %d, want %d: %v", table, got, want, err)
		}
	}
}

func TestTalkInterruptDuringStorageOpen(t *testing.T) {
	for _, tc := range []struct {
		name, target      string
		detach, openFails bool
		want              *output.Failure
	}{
		// Native preparation.rs:189–208 checks the latched signal before sending.
		{name: "prepared foreground", target: "worker", want: &output.Failure{
			Code: "INTERRUPTED", Status: 1, Message: "Interrupted before sending; no message was sent.",
			Suggestion: "It is safe to run the command again when ready.",
		}},
		// Native preparation.rs:38–97 returns the target failure before the signal check.
		{name: "missing recipient", target: "missing", want: identityMissing("missing")},
		// Native talk_command.rs:665–673 returns a genuine open failure first.
		{name: "genuine open failure", target: "worker", openFails: true, want: &output.Failure{
			Code: "REQUEST_STATE_ERROR", Status: 1, Message: "Could not complete the request operation.",
		}},
		// Native talk_command.rs:797–814 does not install a latch for --detach.
		{name: "detached", target: "worker", detach: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			root := seedTalkInterruptStore(t, parent, t.TempDir())
			deadline, _ := parent.Deadline()
			var interrupt context.CancelFunc
			notify := func(ctx context.Context) (context.Context, context.CancelFunc) {
				child, cancel := context.WithCancel(ctx)
				interrupt = cancel
				return child, cancel
			}
			open := func(ctx context.Context, root home.Root) (*storage.Storage, error) {
				if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
					t.Fatalf("Open lost the caller deadline: %v", got)
				}
				if interrupt != nil {
					// A SIGINT arrives inside Open before the result is known.
					interrupt()
				}
				if tc.openFails {
					return nil, errors.New("fixture storage error")
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return storage.Open(ctx, root)
			}
			args := []string{"talk", tc.target, "startup fixture", "--identity", "lead", "--json"}
			if tc.detach {
				args = append(args, "--detach")
			}
			inv, failure := parse(args)
			if failure != nil {
				t.Fatalf("parse: %#v", failure)
			}
			report := (application{}).runRequestWithOpen(parent, resolvedRoot(root), inv, io.Discard, open, notify)
			if (interrupt == nil) != tc.detach {
				t.Errorf("latch installed = %t, detach = %t", interrupt != nil, tc.detach)
			}
			if tc.detach {
				got, ok := report.(talkReport)
				if !ok || got.ExitStatus() != 0 || got.Status != "queued" {
					t.Fatalf("detached result = %#v, want queued", report)
				}
				assertTalkInterruptRows(t, root, 1)
				return
			}
			if got, ok := report.(*output.Failure); !ok || got.Code != tc.want.Code || got.Message != tc.want.Message ||
				got.Suggestion != tc.want.Suggestion || got.ExitStatus() != tc.want.ExitStatus() || got.Request != nil {
				t.Fatalf("result = %#v, want %#v", report, tc.want)
			}
			assertTalkInterruptRows(t, root, 0)
		})
	}
}

func TestTalkStartupSIGINTMatchesNative(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux process descriptor observation")
	}
	goCLI := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if goCLI.err != nil {
		t.Fatal(goCLI.err)
	}
	run := func(t *testing.T, binary string) {
		t.Run("foreground", func(t *testing.T) {
			checkTalkStartupSIGINT(t, binary, false)
		})
		t.Run("detached", func(t *testing.T) {
			checkTalkStartupSIGINT(t, binary, true)
		})
	}
	t.Run("go", func(t *testing.T) { run(t, goCLI.path) })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
		t.Run("native", func(t *testing.T) { run(t, native) })
	}
}

func checkTalkStartupSIGINT(t *testing.T, binary string, detach bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	world := t.TempDir()
	root := seedTalkInterruptStore(t, ctx, world)
	args := []string{"talk", "worker", "private startup fixture", "--identity", "lead", "--json"}
	if detach {
		args = append(args, "--detach")
	} else {
		args = append(args, "--delay", "30s")
	}
	exit, stdout, stderr := interruptDuringRequestOpen(t, ctx, world, root, binary, args, !detach)
	if detach {
		assertDefaultStartupSIGINT(t, exit, stdout, stderr)
	} else {
		const interrupted = `{"error":{"code":"INTERRUPTED","message":"Interrupted before sending; no message was sent.","suggestion":"It is safe to run the command again when ready."}}` + "\n"
		if exit.ExitCode() != 1 || stdout != interrupted || stderr != "" {
			t.Fatalf("foreground child = %v, stdout %q, stderr %q, want INTERRUPTED", exit, stdout, stderr)
		}
	}
	assertTalkInterruptRows(t, root, 0)
}

func assertDefaultStartupSIGINT(t *testing.T, exit *exec.ExitError, stdout, stderr string) {
	t.Helper()
	if exit.ProcessState.String() != "signal: interrupt" || stdout != "" || stderr != "" {
		t.Fatalf("child = %v, stdout %q, stderr %q, want default SIGINT termination", exit, stdout, stderr)
	}
}

func interruptDuringRequestOpen(t *testing.T, ctx context.Context, world string, root home.Root,
	binary string, args []string, releaseBeforeExit bool,
) (*exec.ExitError, string, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lock, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	// Both storage Open implementations must enable WAL. An exclusive
	// rollback-journal lock prevents that before the storage handle is usable.
	var mode string
	if err := lock.QueryRowContext(ctx, "PRAGMA journal_mode = DELETE").Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("fixture rollback journal mode = %q: %v", mode, err)
	}
	if _, err := lock.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			if _, err := lock.ExecContext(t.Context(), "ROLLBACK"); err != nil {
				t.Error(err)
			}
		}
	}()
	release := func() {
		t.Helper()
		if _, err := lock.ExecContext(ctx, "ROLLBACK"); err != nil {
			t.Fatal(err)
		}
		released = true
	}

	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = world
	nativeHome := root.Dir
	if !flavor.NativeCompatible {
		nativeHome = filepath.Join(world, "native")
	}
	cmd.Env = []string{"HOME=" + world, "PATH=" + world, "TMT_HOME=" + nativeHome, "TMT_GO_HOME=" + root.Dir}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	// The exact child has opened the private database while the WAL change
	// is still fenced. Send SIGINT before releasing the fence.
	if err := waitForRequestOpenDescriptor(ctx, cmd.Process.Pid, root.Database, done); err != nil {
		cancel()
		<-done
		t.Fatalf("could not establish storage-open barrier: %v (stdout %q, stderr %q)", err, &stdout, &stderr)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if releaseBeforeExit {
		release()
	}
	<-done
	var exit *exec.ExitError
	if !errors.As(waitErr, &exit) || ctx.Err() != nil {
		t.Fatalf("expected child exit before the fixture deadline: %v (stdout %q, stderr %q)", waitErr, &stdout, &stderr)
	}
	if !released {
		release()
	}
	return exit, stdout.String(), stderr.String()
}

func waitForRequestOpenDescriptor(ctx context.Context, pid int, database string, done <-chan struct{}) error {
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			target, err := os.Readlink(filepath.Join(dir, entry.Name()))
			if err == nil && target == database {
				return nil
			}
		}
		select {
		case <-done:
			return errors.New("child exited before observing its database descriptor")
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
