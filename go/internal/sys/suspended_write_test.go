//go:build darwin || linux

package sys_test

import (
	"bufio"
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
	// A shell offers fg once this wait has reported the stop.
	stopped := func() bool {
		var status syscall.WaitStatus
		pid, err := syscall.Wait4(child.Process.Pid, &status, syscall.WNOHANG|syscall.WUNTRACED, nil)
		if err != nil || pid != 0 && !status.Stopped() {
			t.Fatalf("the process ended: %v, %v", status, err)
		}
		return pid != 0
	}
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
		for until := time.Now().Add(10 * time.Second); !stopped(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatal("the process did not stop after its write")
			}
		}
		if err := child.Process.Signal(sys.ContinueSignal); err != nil {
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
	}
}
