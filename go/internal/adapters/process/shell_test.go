//go:build darwin || linux

package process

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestRunShellPreservesDirectorySeparateOutputAndSignal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("TMUX", "/tmp/unused,1,0")
	t.Setenv("TMUX_PANE", "%7")
	dir := t.TempDir()
	command := `test -z "${TMUX+x}${TMUX_PANE+x}" || exit 98; pwd -P; printf 'err' >&2; exit 7`
	result, err := RunShell(t.Context(), command, dir, nil, 3*time.Second, 65536, nil)
	current, cwdErr := filepath.EvalSymlinks(dir)
	if cwdErr != nil {
		t.Fatal(cwdErr)
	}
	if err != nil || strings.TrimSpace(string(result.Stdout)) != current || string(result.Stderr) != "err" ||
		result.ExitCode == nil || *result.ExitCode != 7 || result.Signal != nil {
		t.Fatalf("shell output = %+v, %v", result, err)
	}
	signaled, err := RunShell(t.Context(), "kill -TERM $$", dir, nil, 3*time.Second, 65536, nil)
	if err != nil || signaled.Signal == nil || *signaled.Signal != 15 || signaled.ExitCode != nil {
		t.Fatalf("shell signal = %+v, %v", signaled, err)
	}
}

func TestRunShellTruncatesCombinedOutputAndReportsTimeout(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	dir := t.TempDir()
	result, err := RunShell(t.Context(), "printf 123; printf 456789 >&2", dir, nil, 3*time.Second, 5, nil)
	if err != nil || !result.Truncated || result.TimedOut || result.Cancelled || result.ExitCode != nil ||
		len(result.Stdout)+len(result.Stderr) != 5 {
		t.Fatalf("combined cap = %+v, %v", result, err)
	}
	group := make(chan shellFixtureGroup, 1)
	result, err = RunShell(t.Context(), shellFixtureCommand, dir, nil, 500*time.Millisecond, 65536, captureShellFixtureGroup(group))
	if err != nil || !result.TimedOut || result.Cancelled || result.Truncated || result.Signal != nil {
		t.Fatalf("timeout = %+v, %v", result, err)
	}
	select {
	case observed := <-group:
		assertShellFixtureGroupStopped(t, observed)
	default:
		t.Fatal("the test did not observe both members before cleanup")
	}
}

func TestRunShellDisconnectCancelsOwnedChildAndKeepsPendingInput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	dir := t.TempDir()
	input, peer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer peer.Close()
	if _, err := peer.WriteString("next\n"); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		result ShellResult
		err    error
	}
	done := make(chan outcome, 1)
	observed := make(chan shellFixtureGroup, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go func() {
		result, err := RunShell(ctx, shellFixtureCommand, dir, input, 3*time.Second, 65536, captureShellFixtureGroup(observed))
		done <- outcome{result, err}
	}()
	var group shellFixtureGroup
	select {
	case group = <-observed:
	case failed := <-done:
		t.Fatalf("shell ended before ready: %+v", failed)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := input.SetReadDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var pending [5]byte
	if n, err := input.Read(pending[:]); err != nil || n != len(pending) || string(pending[:]) != "next\n" {
		t.Fatalf("lifeline consumed input: %q, %v", pending, err)
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case completed := <-done:
		if completed.err != nil || !completed.result.Cancelled || completed.result.TimedOut || completed.result.ExitCode != nil {
			t.Fatalf("disconnect = %+v", completed)
		}
		assertShellFixtureGroupStopped(t, group)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

// Preserve the owning shell while a second exact process remains in its group.
const shellFixtureCommand = `/bin/sleep 30 & child=$!; printf '%s %s\n' "$$" "$child"; wait`

type shellFixtureGroup struct {
	pids    []int
	initial []sys.ProcessStart
}

func captureShellFixtureGroup(seen chan<- shellFixtureGroup) ShellObserver {
	return func(ctx context.Context, stream ShellStream, body []byte, _ time.Time) error {
		fields := strings.Fields(string(body))
		if stream != ShellStdout || len(fields) != 2 {
			return errors.New("unexpected shell group output")
		}
		pids := make([]int, len(fields))
		for i, field := range fields {
			pid, err := strconv.Atoi(field)
			if err != nil || pid <= 0 {
				return errors.New("invalid shell process ID")
			}
			pids[i] = pid
		}
		starts, ok := sys.ReadProcessStarts(ctx, pids)
		if !ok || starts[0].Seconds == 0 || starts[1].Seconds == 0 {
			return errors.New("exact shell group could not be observed")
		}
		seen <- shellFixtureGroup{pids, starts}
		return nil
	}
}

func assertShellFixtureGroupStopped(t *testing.T, group shellFixtureGroup) {
	t.Helper()
	if !sys.ProcessGone(group.pids[0]) {
		t.Fatal("the owning shell was not reaped")
	}
	// An orphaned descendant can briefly remain a zombie on some hosts.
	// Require that its exact start no longer names a live process.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, ok := sys.ReadProcessStarts(ctx, group.pids[1:])
		if ok && (state[0].Seconds != group.initial[1].Seconds || state[0].State == 'X' || state[0].State == 'Z') {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("the exact descendant survived group cleanup")
		case <-ticker.C:
		}
	}
}

func TestRunShellUsesAbsoluteShellWithExactArgvAndPrivateHome(t *testing.T) {
	home := t.TempDir()
	working := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", filepath.Join(home, "fixture-shell"))
	t.Setenv("TMUX", "/tmp/unused,999,0")
	t.Setenv("TMUX_PANE", "%9")
	script := `#!/bin/sh
printf '%s\n' "$1" "$2" "$HOME" "${TMUX-unset}" "${TMUX_PANE-unset}"
pwd -P
`
	if err := os.WriteFile(os.Getenv("SHELL"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	current, err := filepath.EvalSymlinks(working)
	if err != nil {
		t.Fatal(err)
	}
	out, err := RunShell(t.Context(), "exact ; argument", working, nil, 3*time.Second, 65536, nil)
	want := "-c\nexact ; argument\n" + home + "\nunset\nunset\n" + current + "\n"
	if err != nil || string(out.Stdout) != want || out.ExitCode == nil || *out.ExitCode != 0 {
		t.Fatalf("explicit shell = %+v, %v", out, err)
	}
	t.Setenv("SHELL", "not-an-absolute-shell")
	out, err = RunShell(t.Context(), "printf fallback", working, nil, 3*time.Second, 65536, nil)
	if err != nil || string(out.Stdout) != "fallback" {
		t.Fatalf("default shell = %+v, %v", out, err)
	}
}
