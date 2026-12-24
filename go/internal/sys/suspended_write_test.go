//go:build darwin || linux

package sys_test

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const (
	suspendedWriteRoot = "TMT_TEST_SUSPENDED_WRITE_ROOT"
	suspendedWrites    = 3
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
