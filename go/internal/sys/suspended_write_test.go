//go:build darwin || linux

package sys_test

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"

	"modernc.org/sqlite"
)

const (
	suspendedWriteRoot = "TMT_TEST_SUSPENDED_WRITE_ROOT"
	suspendedWrites    = 3
	suspendedStep      = "TMT_TEST_SUSPENDED_STEP"
)

// A Ctrl-Z in a write may not leave the store locked for every other command
// until the person types fg.
func TestAWriteEndsBeforeItsProcessIsSuspended(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSuspendedWriteChild$")
	child.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), suspendedWriteRoot+"="+dir, "HOME="+t.TempDir(), home.EnvHome+"="+dir)
	child.Stderr = os.Stderr
	// As a job of a shell, or the terminal's stop is dropped.
	sys.OwnProcessGroup(child)
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(child); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sys.KillChildGroup(child.Process.Pid) }()
	reader := bufio.NewReader(output)
	// Every Ctrl-Z stops it again, not only the first.
	for range suspendedWrites {
		line, err := reader.ReadString('\n')
		if err != nil || line != "in the write\n" {
			t.Fatalf("child = %q, %v", line, err)
		}
		if err := store.Write(t.Context(), func(ports.StoreTx) error { return nil }); err != nil {
			t.Fatalf("a write beside a suspended process: %v", err)
		}
		var status syscall.WaitStatus
		if _, err := syscall.Wait4(child.Process.Pid, &status, syscall.WUNTRACED, nil); err != nil || !status.Stopped() {
			t.Fatalf("the process did not stop after its write: %v, %v", status, err)
		}
		// macOS can lose a continue that comes in the same instant as the stop,
		// for a plain C program too. A person's fg comes later.
		for try := 0; ; try++ {
			if err := child.Process.Signal(sys.ContinueSignal); err != nil {
				t.Fatal(err)
			}
			if err := output.(*os.File).SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			line, err := reader.ReadString('\n')
			if line == "continued\n" {
				break
			}
			if !errors.Is(err, os.ErrDeadlineExceeded) || try == 5 {
				t.Fatalf("the process did not go on: %q, %v", line, err)
			}
		}
		if err := output.(*os.File).SetReadDeadline(time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestSuspendedWriteChild(t *testing.T) {
	dir := os.Getenv(suspendedWriteRoot)
	if dir == "" {
		return
	}
	store, err := storage.Open(t.Context(), home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	process.SuspendBetweenWrites()
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for range suspendedWrites {
		if err := store.Write(t.Context(), func(ports.StoreTx) error {
			if _, err := os.Stdout.WriteString("in the write\n"); err != nil {
				return err
			}
			return self.Signal(sys.TerminalSuspendSignal())
		}); err != nil {
			t.Fatal(err)
		}
		// The stop comes after the write; nothing else runs before it.
		time.Sleep(200 * time.Millisecond)
		if _, err := os.Stdout.WriteString("continued\n"); err != nil {
			t.Fatal(err)
		}
	}
}

// storeSteps are the ways to open and close a store. The first one to open it
// writes its WAL index anew, under the write lock, even when it only reads.
var storeSteps = map[string]func(context.Context, home.Root) error{
	"a command": func(ctx context.Context, root home.Root) error {
		store, err := storage.Open(ctx, root)
		if err != nil {
			return err
		}
		return store.Close()
	},
	"a hook": func(ctx context.Context, root home.Root) error {
		store, err := storage.OpenExistingCapture(ctx, root, time.Second)
		if err != nil {
			return err
		}
		return store.Close()
	},
	"the flusher": func(ctx context.Context, root home.Root) error {
		store, err := storage.OpenHookFlusher(ctx, root)
		if err != nil {
			return err
		}
		return store.Close()
	},
	"a read": func(ctx context.Context, root home.Root) error {
		_, err := storage.ObservesProviderSession(ctx, root, "claude", "none")
		return err
	},
	"the hook queue": func(ctx context.Context, root home.Root) error {
		queue, err := storage.OpenHookQueue(ctx, root, time.Second)
		if err != nil {
			return err
		}
		return queue.Close()
	},
	"a look at the hook queue": func(ctx context.Context, root home.Root) error {
		_, err := storage.HookQueueHasPending(ctx, root)
		return err
	},
	"the digest history": func(ctx context.Context, root home.Root) error {
		history, err := digesthistory.Open(ctx, root.Dir, true)
		if err != nil {
			return err
		}
		return history.Close()
	},
}

// A Ctrl-Z reaches the hooks of an agent together with the agent. Wherever it
// meets one, every store stays open for the other commands (#9426).
func TestNoStoreStaysLockedBesideASuspendedProcess(t *testing.T) {
	for name, step := range storeSteps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
			for _, first := range []func(context.Context, home.Root) error{storeSteps["a command"], step} {
				if err := first(t.Context(), root); err != nil {
					t.Fatal(err)
				}
			}
			file := map[string]string{"the hook queue": "hook-writes.db", "a look at the hook queue": "hook-writes.db",
				"the digest history": "digest/history/history.sqlite"}[name]
			if file == "" {
				file = home.DatabaseName
			}
			child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSuspendedStepChild$")
			child.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), suspendedWriteRoot+"="+dir, suspendedStep+"="+name,
				"HOME="+t.TempDir(), home.EnvHome+"="+dir)
			child.Stderr = os.Stderr
			sys.OwnProcessGroup(child)
			output, err := child.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := clitest.Start(child); err != nil {
				t.Fatal(err)
			}
			// A process that does not stop ends the wait below. The limit is for one
			// stop, not for all of them.
			const stopWithin = 20 * time.Second
			late := time.AfterFunc(stopWithin, func() { _ = sys.KillChildGroup(child.Process.Pid) })
			defer func() {
				late.Stop()
				_ = sys.KillChildGroup(child.Process.Pid)
				_ = child.Wait()
			}()
			if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "ready\n" {
				t.Fatalf("child = %q, %v", line, err)
			}
			for stop := range 80 {
				time.Sleep(rand.N(5 * time.Millisecond))
				late.Reset(stopWithin)
				if err := child.Process.Signal(sys.TerminalSuspendSignal()); err != nil {
					t.Fatal(err)
				}
				var status syscall.WaitStatus
				if _, err := syscall.Wait4(child.Process.Pid, &status, syscall.WUNTRACED, nil); err != nil || !status.Stopped() {
					t.Fatalf("stop %d: the process did not stop: %v, %v", stop, status, err)
				}
				if err := writeBeside(t.Context(), root, file); err != nil {
					t.Fatalf("stop %d: a write beside the suspended process: %v", stop, err)
				}
				// macOS can lose a continue that comes in the same instant as the stop.
				for range 2 {
					if err := child.Process.Signal(sys.ContinueSignal); err != nil {
						t.Fatal(err)
					}
					time.Sleep(3 * time.Millisecond)
				}
			}
		})
	}
}

// writeBeside takes the write lock as another process does and gives it back. It
// opens the file anew each time and does no more: a whole store reads its schema
// first, which is a quarter of a second under the race detector, 80 times (#9509).
// Like every command it leaves the WAL file where it is.
func writeBeside(ctx context.Context, root home.Root, file string) (err error) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(root.Dir, file)+"?_pragma=busy_timeout(100)")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if err := conn.Raw(func(driver any) error {
		kept, err := driver.(sqlite.FileControl).FileControlPersistWAL("main", 1)
		if err == nil && kept != 1 {
			err = errors.New("the WAL file would go away")
		}
		return err
	}); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE; COMMIT")
	return err
}

func TestSuspendedStepChild(t *testing.T) {
	step, dir := storeSteps[os.Getenv(suspendedStep)], os.Getenv(suspendedWriteRoot)
	if step == nil {
		return
	}
	process.SuspendBetweenWrites()
	if _, err := os.Stdout.WriteString("ready\n"); err != nil {
		t.Fatal(err)
	}
	for {
		if err := step(t.Context(), home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", os.Getenv(suspendedStep), err)
			t.FailNow()
		}
	}
}
