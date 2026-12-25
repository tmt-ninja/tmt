package clitest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// PaneProgram stands in for the program of a pane whose host is a fixture: it
// runs in front on a terminal of its own, where Core looks before it types.
// script(1) opens that terminal.
func PaneProgram(t *testing.T) (pid int) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "pid")
	program := "echo $$ > '" + file + ".new'; mv '" + file + ".new' '" + file + "'; exec cat"
	args := []string{"-q", "/dev/null", "/bin/sh", "-c", program}
	if runtime.GOOS != "darwin" {
		args = []string{"-q", "-c", program, "/dev/null"}
	}
	cmd := exec.Command("script", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "SHELL=/bin/sh", "TERM=xterm"}
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = input.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if pid == 0 {
			raw, _ := os.ReadFile(file)
			pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			continue
		}
		name, _ := exec.Command("/bin/ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
		if strings.HasSuffix(strings.TrimSpace(string(name)), "cat") {
			return pid
		}
	}
	t.Fatal("the pane program did not start")
	return 0
}
