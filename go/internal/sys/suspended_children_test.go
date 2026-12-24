//go:build darwin || linux

package sys_test

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// A Ctrl-Z reaches a child that is still in the starter's group and holds it
// before its program runs. On macOS the child then leaves the group, so the
// shell's fg does not reach it, and its parent has to continue it. On Linux the
// parent could not stop while it waits for the child, so the child must not stop.
func TestContinueSuspendedChildren(t *testing.T) {
	const helper, lanes = "TMT_GO_SUSPENDED_CHILDREN_HELPER", 4
	if os.Getenv(helper) == "1" {
		process.ContinueSuspendedChildren()
		process.SuspendBetweenWrites()
		// On Linux a held child once blocked the garbage collector, and with it
		// every goroutine that could have continued the child.
		go func() {
			for ; ; time.Sleep(time.Millisecond) {
				runtime.GC()
			}
		}()
		// Several at once, so that most stops meet a start.
		for lane := range lanes {
			go func() {
				for {
					cmd := exec.Command("/bin/sleep", "0")
					process.OwnProcessGroup(cmd)
					if err := cmd.Start(); err != nil {
						fmt.Fprintln(os.Stderr, err)
						os.Exit(1)
					}
					_ = cmd.Wait()
					fmt.Println(lane)
				}
			}()
		}
		select {}
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	starter := exec.CommandContext(t.Context(), path, "-test.run=^TestContinueSuspendedChildren$")
	world := t.TempDir()
	starter.Env = append(clitest.HostGuardEnv(), helper+"=1", "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		flavor.EnvHome+"="+filepath.Join(world, "state"), "PATH=/usr/bin:/bin")
	starter.Stderr = os.Stderr
	process.OwnProcessGroup(starter)
	output, err := starter.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(starter); err != nil {
		t.Fatal(err)
	}
	pid := starter.Process.Pid
	started := make(chan string)
	go func() {
		defer close(started)
		for lines := bufio.NewScanner(output); lines.Scan(); {
			started <- lines.Text()
		}
	}()
	defer func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		// After a failure, a child that is still held has the other end open.
		_ = output.Close()
		for range started {
		}
		_ = starter.Wait()
	}()
	progress := func(when string) {
		t.Helper()
		// Two starts of each lane: the first may be from before the stop.
		seen, late := map[string]int{}, time.After(10*time.Second)
		for done := 0; done < lanes; {
			select {
			case lane, open := <-started:
				if !open {
					t.Fatalf("%s: the starter ended", when)
				}
				if seen[lane]++; seen[lane] == 2 {
					done++
				}
			case <-late:
				t.Fatalf("%s: a start did not end in 10 seconds; starts by lane: %v", when, seen)
			}
		}
	}
	progress("before the first stop")
	for n := range 120 {
		when := fmt.Sprintf("stop %d", n+1)
		// Moves the stop through the whole of a start.
		time.Sleep(time.Duration(n%20) * 250 * time.Microsecond)
		if err := syscall.Kill(-pid, syscall.SIGTSTP); err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			var status syscall.WaitStatus
			if got, err := syscall.Wait4(pid, &status, syscall.WNOHANG|syscall.WUNTRACED, nil); err != nil {
				t.Fatal(err)
			} else if got == pid && status.Stopped() {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("%s: the starter did not stop", when)
			}
		}
		// macOS can lose a continue that comes in the same instant as the stop,
		// for a plain C program too. The child can stop some time after its
		// parent. A person's fg comes later than both.
		time.Sleep(50 * time.Millisecond)
		if err := syscall.Kill(-pid, syscall.SIGCONT); err != nil {
			t.Fatal(err)
		}
		progress(when)
	}
}
