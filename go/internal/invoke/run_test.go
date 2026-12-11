package invoke_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Ports of tmt-invoke src/tests.rs: each fixture is a private shell script.

const startBudget = 10 * time.Second

type fixture struct{ dir string }

func newFixture(t *testing.T, script string) fixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "child"), []byte("#!/bin/sh\ncd "+dir+" || exit 99\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return fixture{dir}
}

func (f fixture) call(args []string, input []byte, budget time.Duration, limit int, stop func() bool) (*invoke.Output, *invoke.Error) {
	return invoke.Run(invoke.Request{
		Program:        filepath.Join(f.dir, "child"),
		Args:           args,
		Input:          input,
		Deadline:       time.Now().Add(budget),
		MaxStreamBytes: limit,
	}, stop)
}

// ready waits for a file a child writes once it runs.
func ready(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(startBudget); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(data), "\n") {
			return
		}
	}
	t.Fatalf("%s never appeared", path)
}

// gone asserts the process group led by the recorded pid no longer exists.
func gone(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if sys.ChildGroupGone(pid) {
			return
		}
	}
	t.Fatalf("group %d still exists", pid)
}

func TestBytesLiteralArgumentsAndCompletedStatusAreReturned(t *testing.T) {
	f := newFixture(t, `printf '%s\n' "$@" > args; cat; printf err >&2`)
	output, err := f.call([]string{"--literal", "space and 'quote'"}, []byte("\x00raw\xff"), startBudget, 64, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !output.Status.Success() || !bytes.Equal(output.Stdout, []byte("\x00raw\xff")) || string(output.Stderr) != "err" {
		t.Fatalf("output = %+v", output)
	}
	if args, _ := os.ReadFile(filepath.Join(f.dir, "args")); string(args) != "--literal\nspace and 'quote'\n" {
		t.Fatalf("args = %q", args)
	}
	output, err = newFixture(t, "printf arbitrary; printf diagnostic >&2; exit 7").call(nil, nil, startBudget, 64, nil)
	if err != nil || output.Status.Code != 7 || output.Status.Success() || string(output.Stdout) != "arbitrary" || string(output.Stderr) != "diagnostic" {
		t.Fatalf("exit 7 = %+v, %v", output, err)
	}
	output, err = newFixture(t, "kill -TERM $$").call(nil, nil, startBudget, 64, nil)
	if err != nil || !output.Status.Signaled || output.Status.Signal != 15 || output.Status.Success() {
		t.Fatalf("signal = %+v, %v", output, err)
	}
}

func TestEachStreamHasItsOwnExactBoundIncludingZero(t *testing.T) {
	output, err := newFixture(t, "printf 1234; printf 5678 >&2").call(nil, nil, startBudget, 4, nil)
	if err != nil || string(output.Stdout) != "1234" || string(output.Stderr) != "5678" {
		t.Fatalf("exact bound = %+v, %v", output, err)
	}
	for _, c := range []struct {
		script string
		stream invoke.Stream
	}{{"printf 12345", invoke.Stdout}, {"printf 12345 >&2", invoke.Stderr}, {"yes >&2", invoke.Stderr}} {
		_, err := newFixture(t, c.script).call(nil, nil, startBudget, 4, nil)
		if err == nil || err.Kind != invoke.FailureOutputLimit || err.Stream != c.stream || err.Cleanup != invoke.CleanupConfirmed {
			t.Fatalf("%s: %+v", c.script, err)
		}
	}
	if _, err := newFixture(t, ":").call(nil, nil, startBudget, 0, nil); err != nil {
		t.Fatalf("no output with zero bound: %v", err)
	}
	if _, err := newFixture(t, "printf x").call(nil, nil, startBudget, 0, nil); err == nil || err.Kind != invoke.FailureOutputLimit || err.Stream != invoke.Stdout {
		t.Fatalf("zero bound = %+v", err)
	}
}

func TestStdinAndBothOutputPipesMakeProgressUnderPressure(t *testing.T) {
	input := bytes.Repeat([]byte{'i'}, 256*1024)
	f := newFixture(t, "head -c 262144 /dev/zero; head -c 262144 /dev/zero >&2; cat")
	output, err := f.call(nil, input, startBudget, 512*1024, nil)
	if err != nil {
		t.Fatal(err)
	}
	zeros := make([]byte, 256*1024)
	if !bytes.Equal(output.Stdout[:256*1024], zeros) || !bytes.Equal(output.Stdout[256*1024:], input) || !bytes.Equal(output.Stderr, zeros) {
		t.Fatal("streams did not all make progress")
	}
}

func TestBlockedInputAndClosedOutputDoNotEscapeTheDeadline(t *testing.T) {
	for _, c := range []struct {
		script string
		input  []byte
	}{
		{"echo $$ > pid; exec sleep 30", bytes.Repeat([]byte{'x'}, 1024*1024)},
		{"echo $$ > pid; exec 1>&- 2>&-; exec sleep 30", nil},
	} {
		f := newFixture(t, c.script)
		started := time.Now()
		_, err := f.call(nil, c.input, 5*time.Second, 64, nil)
		ready(t, filepath.Join(f.dir, "pid"))
		if err == nil || err.Kind != invoke.FailureDeadline || err.Cleanup != invoke.CleanupConfirmed {
			t.Fatalf("%s: %+v", c.script, err)
		}
		if time.Since(started) >= 7*time.Second {
			t.Fatalf("%s: took %v", c.script, time.Since(started))
		}
		gone(t, filepath.Join(f.dir, "pid"))
	}
}

func TestCancellationPreventsStartOrKillsAReadyOwnedGroup(t *testing.T) {
	var stop atomic.Bool
	stop.Store(true)
	f := newFixture(t, "echo started > marker")
	_, err := f.call(nil, nil, 5*time.Second, 64, stop.Load)
	if err == nil || err.Kind != invoke.FailureInterrupted || err.Cleanup != invoke.CleanupNotStarted {
		t.Fatalf("stopped before start = %+v", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.dir, "marker")); statErr == nil {
		t.Fatal("a stopped request started its child")
	}
	stop.Store(false)
	f = newFixture(t, "echo $$ > pid; sleep 30 & echo $! > descendant; wait")
	go func() {
		ready(t, filepath.Join(f.dir, "descendant"))
		stop.Store(true)
	}()
	_, err = f.call(nil, nil, startBudget, 64, stop.Load)
	if err == nil || err.Kind != invoke.FailureInterrupted || err.Cleanup != invoke.CleanupConfirmed {
		t.Fatalf("stopped while running = %+v", err)
	}
	gone(t, filepath.Join(f.dir, "pid"))
	gone(t, filepath.Join(f.dir, "descendant"))
}

func TestADescendantHoldingPipesIsTerminatedBeforeLeaderReap(t *testing.T) {
	f := newFixture(t, "echo $$ > pid; sleep 30 & echo $! > descendant; exit 0")
	_, err := f.call(nil, nil, 5*time.Second, 64, nil)
	ready(t, filepath.Join(f.dir, "descendant"))
	if err == nil || err.Kind != invoke.FailureDeadline || err.Cleanup != invoke.CleanupConfirmed {
		t.Fatalf("held pipes = %+v", err)
	}
	gone(t, filepath.Join(f.dir, "pid"))
}

func TestFailedSpawnAndExpiredRequestNeverLeaveAChild(t *testing.T) {
	f := newFixture(t, "echo started > marker")
	_, err := invoke.Run(invoke.Request{Program: filepath.Join(f.dir, "child"), Deadline: time.Now(), MaxStreamBytes: 64}, nil)
	if err == nil || err.Kind != invoke.FailureDeadline || err.Cleanup != invoke.CleanupNotStarted {
		t.Fatalf("expired = %+v", err)
	}
	_, err = invoke.Run(invoke.Request{Program: filepath.Join(f.dir, "missing"), Deadline: time.Now().Add(startBudget), MaxStreamBytes: 64}, nil)
	if err == nil || err.Kind != invoke.FailureSpawn || err.Cleanup != invoke.CleanupNotStarted {
		t.Fatalf("missing program = %+v", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.dir, "marker")); statErr == nil {
		t.Fatal("a refused request started its child")
	}
}

func TestChildEnvironmentAndDirectoryPolicies(t *testing.T) {
	t.Setenv("TMT_INVOKE_KEPT", "kept")
	t.Setenv("TMT_INVOKE_DROPPED", "dropped")
	f := newFixture(t, `printf '%s|%s|%s|' "${TMT_INVOKE_KEPT-unset}" "${TMT_INVOKE_DROPPED-unset}" "${TMT_INVOKE_ADDED-unset}"; pwd -P`)
	run := func(launch invoke.LaunchOptions) string {
		t.Helper()
		output, err := invoke.Run(invoke.Request{Program: filepath.Join(f.dir, "child"), Deadline: time.Now().Add(startBudget), MaxStreamBytes: 4096, Launch: launch}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return string(output.Stdout)
	}
	dir, err := filepath.EvalSymlinks(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := run(invoke.LaunchOptions{}); got != "kept|dropped|unset|"+dir+"\n" {
		t.Fatalf("inherit = %q", got)
	}
	if got := run(invoke.LaunchOptions{Environment: invoke.Environment{Kind: invoke.InheritWith, Values: [][2]string{{"TMT_INVOKE_ADDED", "added"}, {"TMT_INVOKE_KEPT", "replaced"}}}}); got != "replaced|dropped|added|"+dir+"\n" {
		t.Fatalf("inherit with = %q", got)
	}
	if got := run(invoke.LaunchOptions{Environment: invoke.Environment{Kind: invoke.ClearAllowlist, Names: []string{"TMT_INVOKE_KEPT", "TMT_INVOKE_ABSENT"}}}); got != "kept|unset|unset|"+dir+"\n" {
		t.Fatalf("allowlist = %q", got)
	}
	if os.Getenv("TMT_INVOKE_ADDED") != "" {
		t.Fatal("a child-only value reached the caller")
	}
	if _, err := invoke.Run(invoke.Request{Program: filepath.Join(f.dir, "child"), Deadline: time.Now().Add(startBudget), MaxStreamBytes: 64, Launch: invoke.LaunchOptions{Dir: "relative"}}, nil); err == nil || err.Kind != invoke.FailureSpawn || err.Cleanup != invoke.CleanupNotStarted {
		t.Fatalf("relative directory = %+v", err)
	}
}
