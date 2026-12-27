package colabdecoder

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestMain doubles as the decoder child: a fixture runs this binary with
// `__decoder`, exactly as the Colab executable is run. The tests themselves
// run under the provider and tmux guards.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__decoder" {
		os.Exit(RunChild(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(clitest.RunGuarded(m, false))
}

// childFixture is a wrapper program that records its PID and then becomes
// the behavior, so every outcome can prove the exact child was reaped. The
// record appears by a rename: it is complete or not there (#9075).
type childFixture struct {
	dir, program string
}

func newChildFixture(t *testing.T, behavior string) childFixture {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	f := childFixture{dir: dir, program: filepath.Join(dir, "child")}
	if behavior == "" {
		behavior = "exec " + shellQuote(executable) + ` "$@"`
	}
	record := filepath.Join(dir, "pid")
	// Two children may run at once, so each has its own first name.
	script := "#!/bin/sh\nprintf '%s\\n' \"$$\" > " + shellQuote(record) + ".$$ && /bin/mv " +
		shellQuote(record) + ".$$ " + shellQuote(record) + " || exit 99\n" + behavior + "\n"
	if err := os.WriteFile(f.program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return f
}

func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// recordedPID is the child's PID, or 0 when a deadline ended its group
// before the wrapper wrote it; confirmed cleanup then proves termination.
func (f childFixture) recordedPID(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, "pid"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func (f childFixture) forget(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(f.dir, "pid")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func assertGone(t *testing.T, pid int) {
	t.Helper()
	if !sys.ProcessGone(pid) {
		t.Fatalf("decoder child %d was not reaped", pid)
	}
}

// openDescriptors counts this process's open file descriptors.
func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func runChild(program string, input []byte, deadline time.Duration) (*invoke.Output, *invoke.Error) {
	return invoke.Run(invoke.Request{
		Program: program, Args: []string{"__decoder"}, Input: input,
		Deadline: time.Now().Add(deadline), MaxStreamBytes: MaxFrameBytes,
		Launch: invoke.LaunchOptions{Environment: invoke.Environment{Kind: invoke.ClearAllowlist}},
	}, nil)
}
