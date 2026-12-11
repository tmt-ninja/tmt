//go:build darwin || linux

package sys

import (
	"os"
	"testing"
)

func TestProcessCwdReadsOnlyAnAbsoluteExistingProcessPath(t *testing.T) {
	cwd, ok := ProcessCwd(os.Getpid())
	if !ok {
		t.Fatal("current process has no kernel working directory")
	}
	want, err := os.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.Stat(cwd)
	if err != nil || !os.SameFile(want, got) {
		t.Fatalf("kernel working directory = %q, %v", cwd, err)
	}
	for _, pid := range []int{-1, 0, 1<<31 - 1} {
		if path, ok := ProcessCwd(pid); ok || path != "" {
			t.Fatalf("invalid pid %d returned %q", pid, path)
		}
	}
}
