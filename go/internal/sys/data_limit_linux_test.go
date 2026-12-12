//go:build linux

package sys_test

import (
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"golang.org/x/sys/unix"
)

func TestLimitDataLowersBothBoundsAndCannotRaiseThem(t *testing.T) {
	const child = "TMT_TEST_DATA_LIMIT_CHILD"
	const bytes = 512 * 1024 * 1024
	if os.Getenv(child) == "1" {
		if err := sys.LimitData(bytes); err != nil {
			t.Fatal(err)
		}
		var actual unix.Rlimit
		want := unix.Rlimit{Cur: bytes, Max: bytes}
		if err := unix.Getrlimit(unix.RLIMIT_DATA, &actual); err != nil || actual != want {
			t.Fatalf("RLIMIT_DATA = %+v, %v; want %+v", actual, err, want)
		}
		if err := sys.LimitData(bytes + 4096); err == nil {
			t.Fatal("raised the data limit after lowering the hard bound")
		}
		return
	}

	t.Setenv(child, "1")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, fault := invoke.Run(invoke.Request{
		Program: executable, Args: []string{"-test.run=^TestLimitDataLowersBothBoundsAndCannotRaiseThem$"},
		Deadline: time.Now().Add(5 * time.Second), MaxStreamBytes: 64 * 1024,
		Launch: invoke.LaunchOptions{
			Dir: t.TempDir(), Group: invoke.NewGroup,
			Environment: invoke.Environment{Kind: invoke.ClearAllowlist, Names: []string{child}},
		},
	}, nil)
	if fault != nil {
		t.Fatal(fault)
	}
	if !out.Status.Success() {
		t.Fatalf("data limit child = %+v, %q, %q", out.Status, out.Stdout, out.Stderr)
	}
}
