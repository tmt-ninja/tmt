package sys_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	goruntime "runtime"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const exitingParentVariable = "TMT_TEST_EXITING_PARENT"

// As the helper of TestProcessStartsShowARealExitingParent, this process
// starts a child on another thread and then ends its main thread alone. The
// kernel shows it as a zombie that is still the child's parent.
func init() {
	if os.Getenv(exitingParentVariable) == "" {
		return
	}
	goruntime.LockOSThread() // init runs on the main thread
	started := make(chan int)
	go func() {
		child := exec.Command("/bin/sleep", "30")
		child.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool { return entry == exitingParentVariable+"=1" })
		if err := clitest.Start(child); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		started <- child.Process.Pid
		_ = child.Wait()
		os.Exit(0)
	}()
	fmt.Println(<-started)
	_, _, _ = unix.Syscall(unix.SYS_EXIT, 0, 0, 0)
}

// A process with several threads can be seen in this state while it exits. Its
// child still names it, so an ancestry walk must not take it for gone (#8694).
func TestProcessStartsShowARealExitingParent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	parent := exec.CommandContext(ctx, executable)
	parent.Env = []string{"HOME=" + home, "PATH=" + clitest.ToolPath, "XDG_CONFIG_HOME=" + home + "/config",
		"TMT_HOME=" + home + "/tmt", "TMT_GO_HOME=" + home + "/go", exitingParentVariable + "=1"}
	parent.Stderr = os.Stderr
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(parent); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = parent.Process.Kill()
		_ = parent.Wait()
	}()
	var child int
	if _, err := fmt.Fscan(out, &child); err != nil || child <= 1 {
		t.Fatalf("child pid %d: %v", child, err)
	}
	orphan, err := os.FindProcess(child)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = orphan.Kill() }()
	for tick := time.NewTicker(time.Millisecond); ; {
		starts, ok := sys.ReadProcessStarts(ctx, []int{parent.Process.Pid})
		if ok && starts[0].Exiting {
			tick.Stop()
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the parent never showed an ended main thread: %+v, %t", starts, ok)
		case <-tick.C:
		}
	}

	starts, ok := sys.ReadProcessStarts(ctx, []int{child})
	if !ok || starts[0].Parent != parent.Process.Pid || starts[0].Exiting {
		t.Fatalf("child of the exiting parent %d = %+v, %t", parent.Process.Pid, starts, ok)
	}
	// Its last thread ends: the process is an ordinary zombie, or already gone.
	if err := parent.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = parent.Wait()
	starts, ok = sys.ReadProcessStarts(ctx, []int{parent.Process.Pid, child})
	if !ok || starts[0].Exiting || starts[0].State != 'X' || starts[1].Parent == parent.Process.Pid {
		t.Fatalf("after the exit = %+v, %t", starts, ok)
	}
}
