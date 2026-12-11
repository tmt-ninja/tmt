//go:build darwin || linux

package sys

import (
	"bufio"
	"os/exec"
	"strings"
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
