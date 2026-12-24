//go:build darwin || linux

package sys

import (
	"os/exec"
	"testing"
	"time"
)

func TestChildExitedUnreapedReapsNothing(t *testing.T) {
	// Throwaway proof (#8939): this line makes the test a changed one.
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if ChildExitedUnreaped(pid) {
		t.Fatal("a running child was reported as exited")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); !ChildExitedUnreaped(pid); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the exited child was never reported")
		}
	}
	if !ChildExitedUnreaped(pid) {
		t.Fatal("the first report reaped the child")
	}
	err := cmd.Wait()
	if value, signaled, ok := ProcessExitStatus(cmd.ProcessState); !ok || !signaled || value != 9 {
		t.Fatalf("the child was not left for its own wait: %d, %t, %v", value, signaled, err)
	}
	if ChildExitedUnreaped(pid) || ChildExitedUnreaped(0) || ChildExitedUnreaped(1) {
		t.Fatal("a reaped or foreign process was reported as this process's exited child")
	}
}
