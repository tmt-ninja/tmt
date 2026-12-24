package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func shell(script string) ports.ProcessSpec {
	return ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", script}, Timeout: 30 * time.Second, MaxOut: 64,
	}
}

func TestRecordedGroupAfterLeaderExit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		helper string
		wait   time.Duration
		stays  bool
	}{
		{"helper finishes", "sleep 0.2 && echo done > finished", 5 * time.Second, false},
		{"helper stays", "i=0; while [ ! -f release ] && [ $i -lt 200 ]; do sleep 0.05; i=$((i+1)); done", 100 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The helper inherits the group but none of the leader's streams.
			spec := shell("( " + tc.helper + " ) </dev/null >/dev/null 2>&1 & printf ok; exit 7")
			spec.Dir = t.TempDir()
			var group int
			runner := Runner{ReapWait: tc.wait, RecordGroup: func(_ context.Context, id int) error {
				group = id
				return nil
			}}
			defer func() {
				if err := os.WriteFile(filepath.Join(spec.Dir, "release"), nil, 0600); err != nil {
					t.Error(err)
				}
				if group > 0 && !waitGroupGone(group, 5*time.Second) {
					t.Errorf("group %d survived test cleanup", group)
				}
			}()
			got, err := runner.Run(t.Context(), spec)
			if group <= 0 {
				t.Fatalf("no group recorded: %v", err)
			}
			if tc.stays {
				if !errors.Is(err, ErrChildCleanupUnconfirmed) || GroupGone(group) {
					t.Fatalf("surviving helper: %+v, %v", got, err)
				}
				return
			}
			mark, readErr := os.ReadFile(filepath.Join(spec.Dir, "finished"))
			if err != nil || got.ExitCode != 7 || string(got.Stdout) != "ok" || !GroupGone(group) || readErr != nil || string(mark) != "done\n" {
				t.Fatalf("finished helper: %+v, %v, marker %q, %v", got, err, mark, readErr)
			}
		})
	}
}

func TestRecordingFailureStopsTheGroup(t *testing.T) {
	failure := errors.New("record failed")
	var groups []int
	runner := Runner{RecordGroup: func(_ context.Context, group int) error {
		groups = append(groups, group)
		if group != 0 {
			return failure
		}
		return nil
	}}
	_, err := runner.Run(t.Context(), shell("exec sleep 60"))
	if !errors.Is(err, failure) || errors.Is(err, ErrChildCleanupUnconfirmed) ||
		len(groups) != 2 || groups[0] != 0 || !GroupGone(groups[1]) {
		t.Fatalf("recorded groups %v, cleanup: %v", groups, err)
	}
}

func TestChildInputBeforeStart(t *testing.T) {
	for _, size := range []int{0, 65, 512, 513} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			want := bytes.Repeat([]byte("x"), size)
			reader, writer, err := childInput(want)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			if writer != nil {
				defer writer.Close()
			}
			if (writer != nil) != (size > 512) {
				t.Fatalf("unexpected streaming mode for %d bytes", size)
			}
			if writer != nil {
				return
			}
			if err := reader.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(reader)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("stdin before start = %q, %v", got, err)
			}
		})
	}
}

func TestForegroundExitPreservesCodeAndSignal(t *testing.T) {
	for _, test := range []struct {
		command string
		want    int
	}{
		{"exit 0", 0},
		{"exit 7", 7},
		{"exit 130", 130},
		{`kill -INT "$$"`, 130},
		{`kill -TERM "$$"`, 143},
	} {
		t.Run(test.command, func(t *testing.T) {
			err := exec.CommandContext(t.Context(), "/bin/sh", "-c", test.command).Run()
			if err != nil {
				err = fmt.Errorf("foreground: %w", err)
			}
			if got := ForegroundExit(err); got != test.want {
				t.Fatalf("ForegroundExit(%v) = %d, want %d", err, got, test.want)
			}
		})
	}
	if got := ForegroundExit(errors.New("wait failed")); got != 1 {
		t.Fatalf("failed wait = %d, want 1", got)
	}
}

func TestRunReturnsLiteralBytesAndCompletedStatus(t *testing.T) {
	spec := shell("umask 077; /bin/cat; printf diagnostic >&2; exit 7")
	spec.Stdin = []byte{0, 'a', 255}
	got, err := (Runner{}).Run(t.Context(), spec)
	if err != nil || got.ExitCode != 7 || !bytes.Equal(got.Stdout, spec.Stdin) || string(got.Stderr) != "diagnostic" {
		t.Fatalf("Run = %+v, %v", got, err)
	}
}

func TestRunChildEnvironment(t *testing.T) {
	t.Setenv("TMT_GO_PROCESS_TEST", "parent")
	spec := shell(`printf '%s|%s' "$TMT_GO_PROCESS_TEST" "$1"`)
	spec.Args = append(spec.Args, "label", "literal ' quote")
	spec.Env = []string{"TMT_GO_PROCESS_TEST=child"}
	got, err := (Runner{}).Run(t.Context(), spec)
	if err != nil || string(got.Stdout) != "child|literal ' quote" || os.Getenv("TMT_GO_PROCESS_TEST") != "parent" {
		t.Fatalf("Run = %+v, %v", got, err)
	}
	spec.Env = nil
	got, err = (Runner{}).Run(t.Context(), spec)
	if err != nil || string(got.Stdout) != "|literal ' quote" {
		t.Fatalf("Run with empty environment = %+v, %v", got, err)
	}
}

func TestRunCapsEachStream(t *testing.T) {
	spec := shell("printf 1234; printf 5678 >&2")
	spec.MaxOut = 4
	got, err := (Runner{}).Run(t.Context(), spec)
	if err != nil || string(got.Stdout) != "1234" || string(got.Stderr) != "5678" {
		t.Fatalf("exact caps: Run = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		name   string
		script string
		stream string
	}{
		{"stdout", "printf note >&2; printf 12345", "stdout"},
		{"stderr", "printf note; printf 12345 >&2", "stderr"},
		{"unbounded stderr", "exec /usr/bin/yes >&2", "stderr"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec.Args[1] = tc.script
			got, err := (Runner{}).Run(t.Context(), spec)
			// Rust's OutputLimit returns the failed stream and no completed
			// output on either stream, even when the other stayed in bounds.
			want := tc.stream + ": " + ErrOutputLimit.Error()
			if !errors.Is(err, ErrOutputLimit) || err.Error() != want {
				t.Fatalf("Run error = %v, want %s", err, want)
			}
			if !got.Truncated || got.Stdout != nil || got.Stderr != nil {
				t.Fatalf("Run returned a partial capture: %+v", got)
			}
		})
	}
	spec.MaxOut = 0
	spec.Args[1] = ":"
	if got, err := (Runner{}).Run(t.Context(), spec); err != nil || got.ExitCode != 0 {
		t.Fatalf("zero cap on empty streams: Run = %+v, %v", got, err)
	}
}

func TestRunMovesInputAndBothOutputsConcurrently(t *testing.T) {
	const size = 256 * 1024
	spec := shell("/usr/bin/head -c 262144 /dev/zero; /usr/bin/head -c 262144 /dev/zero >&2; /bin/cat")
	spec.Stdin = bytes.Repeat([]byte{'i'}, size)
	spec.MaxOut = 2 * size
	got, err := (Runner{}).Run(t.Context(), spec)
	if err != nil || got.ExitCode != 0 || len(got.Stdout) != 2*size || len(got.Stderr) != size ||
		!bytes.Equal(got.Stdout[size:], spec.Stdin) {
		t.Fatalf("Run returned %d stdout bytes, %d stderr bytes, exit %d, %v", len(got.Stdout), len(got.Stderr), got.ExitCode, err)
	}
}

func TestRunDeadlineCoversWaitAndOpenDescendantPipes(t *testing.T) {
	for _, script := range []string{
		"echo ready > marker; exec 1>&- 2>&-; exec /bin/sleep 30",
		"echo ready > marker; /bin/sleep 30 & exit 0",
	} {
		spec := shell(script)
		spec.Dir = t.TempDir()
		spec.Timeout = time.Second
		got, err := (Runner{}).Run(t.Context(), spec)
		if err != context.DeadlineExceeded || len(got.Stdout)+len(got.Stderr) != 0 {
			t.Fatalf("%q: Run = %+v, %v", script, got, err)
		}
		if data, err := os.ReadFile(filepath.Join(spec.Dir, "marker")); err != nil || string(data) != "ready\n" {
			t.Fatalf("%q: child readiness = %q, %v", script, data, err)
		}
	}
}

func TestRunCanceledBeforeStart(t *testing.T) {
	spec := shell("echo started > marker")
	spec.Dir = t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (Runner{}).Run(ctx, spec); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(spec.Dir, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("child marker stat returned %v", err)
	}
}

func TestRunObservesOnlyOrderedInBudgetStderr(t *testing.T) {
	spec := shell("printf 1234; printf '%010000d' 0 >&2; printf end >&2")
	spec.MaxOut = 4
	spec.MaxStderr = 10003
	var observed bytes.Buffer
	var calls int
	spec.ObserveStderr = func(chunk []byte) {
		calls++
		observed.Write(chunk)
	}
	got, err := (Runner{}).Run(t.Context(), spec)
	if err != nil || got.ExitCode != 0 || string(got.Stdout) != "1234" || len(got.Stderr) != spec.MaxStderr ||
		!bytes.Equal(observed.Bytes(), got.Stderr) || !bytes.HasSuffix(got.Stderr, []byte("end")) || calls < 2 {
		t.Fatalf("independent caps: stdout %q, stderr %d, observed %d in %d reads, err %v",
			got.Stdout, len(got.Stderr), observed.Len(), calls, err)
	}
	// An extra byte trips only the stderr cap and never reaches the callback.
	observed.Reset()
	spec.MaxStderr--
	got, err = (Runner{}).Run(t.Context(), spec)
	if !errors.Is(err, ErrOutputLimit) || !got.Truncated || got.Stdout != nil || got.Stderr != nil ||
		observed.Len() != spec.MaxStderr || observed.Bytes()[observed.Len()-1] != 'n' {
		t.Fatalf("stderr excess: %+v, observed len %d, err %v", got, observed.Len(), err)
	}
	spec = shell("printf 12345")
	spec.MaxOut, spec.MaxStderr = 4, 10000
	got, err = (Runner{}).Run(t.Context(), spec)
	if !got.Truncated || err == nil || err.Error() != "stdout: "+ErrOutputLimit.Error() {
		t.Fatalf("larger stderr cap changed stdout: %+v, %v", got, err)
	}
}

func TestRunTimesOutWhileStderrObserverIsStillRunning(t *testing.T) {
	spec := shell("printf '%04096d' 0 >&2; exec /bin/sleep 30")
	spec.Timeout = time.Second
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	entered := false
	defer func() {
		close(release)
		if entered {
			select {
			case <-finished:
			case <-time.After(3 * time.Second):
				t.Error("released observer did not finish")
			}
		}
	}()
	spec.ObserveStderr = func([]byte) {
		close(started)
		<-release
		close(finished)
	}
	type result struct {
		out ports.Bounded
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := (Runner{}).Run(t.Context(), spec)
		done <- result{out: out, err: err}
	}()
	select {
	case <-started:
		entered = true
	case <-time.After(3 * time.Second):
		t.Fatal("fixture never entered the observer")
	}
	select {
	case got := <-done:
		if !errors.Is(got.err, context.DeadlineExceeded) || errors.Is(got.err, ErrChildCleanupUnconfirmed) ||
			got.out.Stderr != nil || got.out.Stdout != nil {
			t.Fatalf("paused observer: %+v, %v", got.out, got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("observer prevented the runner from timing out and reaping its child")
	}
	select {
	case <-finished:
		t.Fatal("observer finished before release")
	default:
	}
}
