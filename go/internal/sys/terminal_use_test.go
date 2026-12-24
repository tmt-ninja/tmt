//go:build darwin || linux

package sys

import (
	"os/exec"
	"testing"
	"time"
)

// TestTerminalUnused types only after the seconds that a shell has for itself.
func TestTerminalUnused(t *testing.T) {
	master, slave, err := OpenPTY(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	command := exec.CommandContext(t.Context(), "/bin/cat")
	CommandOnPTY(command, slave)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	}()
	_ = slave.Close()
	pid := command.Process.Pid
	until := time.Now().Add(shellReadyWithin + 9*time.Second)
	unused := func() bool { return TerminalUnused(t.Context(), pid) }
	for !unused() {
		if time.Now().After(until) {
			t.Fatal("a new terminal counts as used")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for time.Now().Before(until) {
		time.Sleep(until.Sub(time.Now()))
	}
	if !unused() {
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
