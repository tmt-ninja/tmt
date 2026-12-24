//go:build darwin || linux

package sys

import (
	"bufio"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPTYChildUsesControllingTerminalAndNewSize(t *testing.T) {
	master, slave, err := OpenPTY(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	if err := ResizePTY(master, 91, 31); err != nil {
		t.Fatal(err)
	}
	if err := master.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "/bin/sh", "-c",
		"test -t 0 && test -t 1 && test -t 2 && /bin/stty size </dev/tty")
	CommandOnPTY(command, slave)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if command.ProcessState == nil {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	}()
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(master).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "31 91" {
		t.Fatalf("child terminal size = %q, %v", line, err)
	}
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
}

// A member started from a background job, where the shell ignores Ctrl-C.
func TestATerminalsKeysWorkWhateverItsStarterIgnores(t *testing.T) {
	for name, key := range map[string]syscall.Signal{"INT": syscall.SIGINT, "QUIT": syscall.SIGQUIT, "HUP": syscall.SIGHUP} {
		signal.Ignore(key)
		t.Cleanup(func() { signal.Reset(key) })
		master, slave, err := OpenPTY(80, 24)
		if err != nil {
			t.Fatal(err)
		}
		command := exec.CommandContext(t.Context(), "/bin/sh", "-c", "ulimit -c 0; kill -"+name+" $$; exit 7")
		if err := StartOnPTY(command, slave); err != nil {
			t.Fatal(err)
		}
		_ = command.Wait()
		_, _ = slave.Close(), master.Close()
		if status, ok := command.ProcessState.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != key {
			t.Errorf("%s in the terminal: %v", name, command.ProcessState)
		}
		if err := syscall.Kill(os.Getpid(), key); err != nil {
			t.Fatal(err) // the starter still ignores it
		}
	}
}

func TestProcessStartNamesTheControllingTerminal(t *testing.T) {
	master, slave, err := OpenPTY(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	terminal := func(pid int) uint64 {
		t.Helper()
		starts, ok := ReadProcessStarts(t.Context(), []int{pid})
		if !ok || len(starts) != 1 {
			t.Fatalf("process start = %+v, %t", starts, ok)
		}
		return starts[0].Terminal
	}
	run := func(command *exec.Cmd) int {
		t.Helper()
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = command.Process.Kill()
			_ = command.Wait()
		})
		return command.Process.Pid
	}
	shell := exec.CommandContext(t.Context(), "/bin/sh", "-c", "/bin/sleep 30 & echo $!; wait")
	CommandOnPTY(shell, slave)
	parent := run(shell)
	if err := master.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(master).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	if own, inherited := terminal(parent), terminal(child); own == 0 || own != inherited {
		t.Fatalf("terminal of a shell and its child = %d, %d", own, inherited)
	}
	detached := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	detached.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if got := terminal(run(detached)); got != 0 {
		t.Fatalf("terminal of a detached child = %d", got)
	}
}

// TestTerminalUnused types only after the seconds that a shell has for itself.
func TestTerminalUnused(t *testing.T) {
	master, slave, err := OpenPTY(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "/bin/sh", "-c", `read start; stty -icanon min 1; echo prompt; read first; read second`)
	CommandOnPTY(command, slave)
	err = command.Start()
	_ = slave.Close()
	if err != nil {
		_ = master.Close()
		t.Fatal(err)
	}
	defer func() {
		_ = command.Process.Kill()
		// The echo that nobody read would hold the end of the shell.
		_ = master.Close()
		_ = command.Wait()
	}()
	pid := command.Process.Pid
	until := time.Now().Add(shellReadyWithin + 9*time.Second)
	unused := func() bool { return TerminalUnused(t.Context(), pid) }
	if unused() || !ShellStarting(t.Context(), pid) {
		t.Fatal("a shell that still reads its start files counts as one at its prompt")
	}
	if _, err := master.WriteString("go\n"); err != nil {
		t.Fatal(err)
	}
	for !unused() {
		if time.Now().After(until) {
			t.Fatal("a new terminal counts as used")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for time.Now().Before(until) {
		time.Sleep(until.Sub(time.Now()))
	}
	if !unused() || ShellStarting(t.Context(), pid) {
		t.Fatal("a terminal where nobody typed counts as used")
	}
	if _, err := master.WriteString("half a line\n"); err != nil {
		t.Fatal(err)
	}
	for limit := time.Now().Add(5 * time.Second); unused(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("a terminal where somebody typed counts as unused")
		}
	}
	if TerminalUnused(t.Context(), 1) {
		t.Fatal("a process without a terminal counts as an unused one")
	}
}
