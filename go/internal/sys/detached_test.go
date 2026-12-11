//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNewDetachedSessionChangesOnlyTheChild(t *testing.T) {
	const child = "TMT_GO_TEST_DETACHED_CHILD"
	if os.Getenv(child) == "1" {
		if err := NewDetachedSession(); err != nil {
			t.Fatal(err)
		}
		pid := os.Getpid()
		id, err := unix.Getsid(pid)
		if err != nil || id != pid || unix.Getpgrp() != pid {
			t.Fatalf("child PID %d, session %d, group %d: %v", pid, id, unix.Getpgrp(), err)
		}
		if err := NewDetachedSession(); !errors.Is(err, unix.EPERM) {
			t.Fatalf("second setsid = %v, want EPERM", err)
		}
		return
	}
	before, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestNewDetachedSessionChangesOnlyTheChild$")
	cmd.Env = append(os.Environ(), child+"=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("private detached child: %v\n%s", err, output)
	}
	if after, err := unix.Getsid(0); err != nil || before != after {
		t.Fatalf("parent session changed from %d to %d: %v", before, after, err)
	}
}
