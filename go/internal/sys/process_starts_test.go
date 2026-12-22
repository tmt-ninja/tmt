//go:build darwin || linux

package sys

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestNativeProcessStartsForLiveStoppedAndGone(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	current := os.Getpid()
	child := exec.CommandContext(ctx, "/bin/sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	}()
	pid := child.Process.Pid
	if err := child.Process.Signal(unix.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	var status unix.WaitStatus
	if stopped, err := unix.Wait4(pid, &status, unix.WUNTRACED, nil); err != nil || stopped != pid || status.Exited() || status.Signaled() {
		t.Fatalf("owned child did not stop: %d, %v, %v", stopped, status, err)
	}
	items, ok := ReadProcessStarts(ctx, []int{current, pid})
	if !ok || len(items) != 2 || items[0].Seconds == 0 || items[1].Seconds == 0 ||
		items[1].Parent != current || items[0].Parent != os.Getppid() ||
		items[1].State != 'T' && items[1].State != 't' {
		t.Fatalf("native current/stopped = %+v, %v", items, ok)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	items, ok = ReadProcessStarts(ctx, []int{current, pid})
	if !ok || len(items) != 2 || items[0].Seconds == 0 || items[1].State != 'X' {
		t.Fatalf("native current/gone = %+v, %v", items, ok)
	}
	cancel()
	if items, ok = ReadProcessStarts(ctx, []int{current}); ok || items != nil {
		t.Fatalf("expired observation = %+v, %v", items, ok)
	}
}

// Native process_info a_root_owned_process_and_pid_one_have_native_links (#7372):
// a root-owned ancestor (such as /usr/bin/login under Terminal.app without tmux)
// and PID 1 have native links for a caller that is not root, as ps reads them.
func TestNativeProcessStartsReadRootOwnedProcessesAndPIDOne(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Geteuid() == 0 {
		t.Skip("macOS non-root only: kinfo_proc answers another user's process there")
	}
	out, err := exec.Command("/bin/ps", "-A", "-o", "pid=,uid=,ppid=").Output()
	if err != nil {
		t.Fatal(err)
	}
	root, parent := 0, 0
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[1] != "0" {
			continue
		}
		pid, _ := strconv.Atoi(fields[0])
		if pid > 1 {
			root = pid
			parent, _ = strconv.Atoi(fields[2])
			break
		}
	}
	if root == 0 {
		t.Fatal("no root-owned process")
	}
	starts, ok := ReadProcessStarts(t.Context(), []int{root, 1})
	if !ok || len(starts) != 2 || starts[0].Parent != parent || starts[1].Parent != 0 || !starts[0].Precise {
		t.Fatalf("root %d (parent %d) and PID 1 starts = %+v, %v", root, parent, starts, ok)
	}
}

func TestProcessStartSameStartAndStartedAfter(t *testing.T) {
	tickA := ProcessStart{Seconds: 1_700_000_100, Micros: 500_000, Precise: true, Ticks: 10_050, HasTicks: true}
	tickStepped := ProcessStart{Seconds: 1_700_003_700, Micros: 500_000, Precise: true, Ticks: 10_050, HasTicks: true}
	tickBack := ProcessStart{Seconds: 1_699_996_500, Micros: 500_000, Precise: true, Ticks: 10_050, HasTicks: true}
	tickReusedSameWall := ProcessStart{Seconds: 1_700_000_100, Micros: 500_000, Precise: true, Ticks: 10_051, HasTicks: true}
	tickZero := ProcessStart{Seconds: 1_700_000_000, Precise: true, Ticks: 0, HasTicks: true}
	tickOne := ProcessStart{Seconds: 1_699_990_000, Precise: true, Ticks: 1, HasTicks: true}

	if !tickA.SameStart(tickStepped) || !tickA.SameStart(tickBack) {
		t.Fatal("same kernel ticks must compare equal across wall-clock steps")
	}
	if tickA.SameStart(tickReusedSameWall) {
		t.Fatal("different kernel ticks must not compare equal even when wall-clock matches")
	}
	if !tickZero.SameStart(ProcessStart{Seconds: 1_700_009_000, Precise: true, Ticks: 0, HasTicks: true}) {
		t.Fatal("zero kernel ticks must still compare equal when HasTicks is set")
	}
	if tickZero.SameStart(tickOne) || !tickOne.StartedAfter(tickZero) || tickZero.StartedAfter(tickOne) {
		t.Fatal("tick ordering must ignore inverted wall-clock seconds")
	}
	if tickA.StartedAfter(tickStepped) || tickStepped.StartedAfter(tickA) {
		t.Fatal("equal kernel ticks must not report StartedAfter")
	}

	macA := ProcessStart{Seconds: 1_700_000_100, Micros: 400, Precise: true}
	macB := ProcessStart{Seconds: 1_700_000_100, Micros: 500, Precise: true}
	psA := ProcessStart{Seconds: 1_700_000_100}
	if macA.SameStart(macB) || !macB.StartedAfter(macA) || macA.StartedAfter(macB) {
		t.Fatal("macOS precise start comparison changed")
	}
	if macA.SameStart(tickA) || macA.SameStart(psA) {
		t.Fatal("mismatched start domains must not compare equal")
	}
	if macB.StartedAfter(psA) || psA.StartedAfter(macB) {
		t.Fatal("mixed native and ps ordering must compare whole seconds")
	}
}
