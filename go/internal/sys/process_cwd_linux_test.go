package sys

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestProcessCwdOmitsDeletedDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "working")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "printf 'ready\\n'; read line")
	cmd.Dir = dir
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = input.Close()
		_ = cmd.Wait()
	}()
	ready, err := bufio.NewReader(output).ReadString('\n')
	if err != nil || ready != "ready\n" {
		t.Fatalf("child readiness = %q, %v", ready, err)
	}
	if path, ok := ProcessCwd(cmd.Process.Pid); !ok || path != dir {
		t.Fatalf("live cwd = %q, %t", path, ok)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if path, ok := ProcessCwd(cmd.Process.Pid); ok || path != "" {
		t.Fatalf("deleted cwd = %q, %t", path, ok)
	}
}
