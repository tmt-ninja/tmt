package invoke_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestRequestPipeDoesNotLeakIntoNextChild(t *testing.T) {
	first, _ := startChannel(t, "cat; echo eof >&2", 64)
	defer first.Terminate(time.Now().Add(startBudget))
	second, _ := startChannel(t, "exec cat", 64)
	deadline := time.Now().Add(startBudget)
	defer second.Terminate(deadline)
	if got, err := second.Exchange([]byte("ready"), deadline, nil); err != nil || string(got) != "ready" {
		t.Fatal(string(got), err)
	}
	// If the second exec inherited the first writer, EOF cannot arrive.
	if out, err := first.Close(deadline, nil); err != nil || !out.Status.Success() || string(out.Stderr) != "eof\n" {
		t.Fatal(out, err)
	}
	if got, err := second.Exchange([]byte("still live"), deadline, nil); err != nil || string(got) != "still live" {
		t.Fatal(string(got), err)
	}
}

func TestInheritedGroupCaptureLeavesReapingToPrivateCaller(t *testing.T) {
	// The outer invocation owns a private process group. Never exercise
	// inherited-group cleanup against the test runner's own group.
	if os.Getenv("TMT_TEST_PRIVATE_INVOKE_CHILD") != "yes" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		out, failure := invoke.Run(invoke.Request{Program: exe, Args: []string{"-test.run=^TestInheritedGroupCaptureLeavesReapingToPrivateCaller$"}, Deadline: time.Now().Add(2 * startBudget), MaxStreamBytes: 8192,
			Launch: invoke.LaunchOptions{Group: invoke.NewGroup, Environment: invoke.Environment{Kind: invoke.InheritWith, Values: [][2]string{{"TMT_TEST_PRIVATE_INVOKE_CHILD", "yes"}}}}}, nil)
		if failure != nil || !out.Status.Success() || string(out.Stdout) != "PASS\n" {
			t.Fatalf("private caller: %+v %v", out, failure)
		}
		return
	}
	if !sys.OwnsProcessGroup() {
		t.Fatal("missing private process group")
	}
	f := newFixture(t, "read -r request; printf 'too-long\\n'; exit 0")
	deadline := time.Now().Add(startBudget)
	c, failure := invoke.StartLineChannel(invoke.LineChannelOptions{Program: filepath.Join(f.dir, "child"), Deadline: deadline, MaxFrameBytes: 3, Launch: invoke.LaunchOptions{Group: invoke.InheritCallerGroup}}, nil)
	if failure != nil {
		t.Fatal(failure)
	}
	pid, _ := c.Pid()
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	_, failure = c.Exchange([]byte("go"), deadline, nil)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	code, signaled, err := sys.WaitChildResult(ctx, process)
	if err != nil || signaled || code != 0 || failure == nil || failure.Kind != invoke.FailureOutputLimit || failure.Cleanup != invoke.CleanupCallerOwned {
		t.Fatal(code, signaled, err, failure)
	}
}

func TestLocalRejectionKeepsSameChildAndRequestOrder(t *testing.T) {
	c, _ := startChannel(t, `i=0; while read -r x; do i=$((i+1)); echo "$i$x"; done`, 4)
	deadline := time.Now().Add(startBudget)
	defer c.Terminate(deadline)
	pid, ok := c.Pid()
	for _, bad := range []string{"ab\nc", "12345"} {
		if _, err := c.Exchange([]byte(bad), deadline, nil); err == nil || err.Kind != invoke.FailureIO {
			t.Fatal(err)
		}
	}
	if got, err := c.Exchange([]byte("abc"), deadline, nil); err != nil || string(got) != "1abc" {
		t.Fatal(string(got), err)
	}
	if id, live := c.Pid(); !ok || !live || id != pid {
		t.Fatal(pid, id)
	}
	if out, err := c.Close(deadline, nil); err != nil || !out.Status.Success() {
		t.Fatal(out, err)
	}
}

func TestChannelKeepsCumulativeStderrAndPerFrameBounds(t *testing.T) {
	t.Run("stderr", func(t *testing.T) {
		c, _ := startChannel(t, `read -r first; printf abc >&2; echo ok; read -r second; printf def >&2; exec sleep 30`, 4)
		deadline := time.Now().Add(startBudget)
		defer c.Terminate(deadline)
		if got, err := c.Exchange([]byte("1"), deadline, nil); err != nil || string(got) != "ok" {
			t.Fatal(string(got), err)
		}
		if _, err := c.Exchange([]byte("2"), deadline, nil); err == nil || err.Kind != invoke.FailureOutputLimit || err.Stream != invoke.Stderr || err.Cleanup != invoke.CleanupConfirmed {
			t.Fatal(err)
		}
	})
	t.Run("buffered", func(t *testing.T) {
		c, _ := startChannel(t, `printf '1234\n12345\n'; exec sleep 30`, 4)
		deadline := time.Now().Add(startBudget)
		defer c.Terminate(deadline)
		if got, err := c.Receive(deadline, nil); err != nil || string(got) != "1234" {
			t.Fatal(string(got), err)
		}
		if _, err := c.Receive(deadline, nil); err == nil || err.Kind != invoke.FailureOutputLimit || err.Stream != invoke.Stdout || err.Cleanup != invoke.CleanupConfirmed {
			t.Fatal(err)
		}
	})
}

func TestChannelCancellationAfterAdmissionReapsWithoutReplay(t *testing.T) {
	c, f := startChannel(t, `read -r line; echo "$line" >> requests; echo $$ > pid; exec sleep 30`, 32)
	pid := filepath.Join(f.dir, "pid")
	deadline := time.Now().Add(startBudget)
	defer c.Terminate(deadline)
	_, err := c.Exchange([]byte("once"), deadline, func() bool { data, e := os.ReadFile(pid); return e == nil && len(data) > 0 })
	if err == nil || err.Kind != invoke.FailureInterrupted || err.Cleanup != invoke.CleanupConfirmed {
		t.Fatal(err)
	}
	gone(t, pid)
	if _, err := c.Exchange([]byte("again"), deadline, nil); err == nil {
		t.Fatal("reused cancelled child")
	}
	if data, e := os.ReadFile(filepath.Join(f.dir, "requests")); e != nil || string(data) != "once\n" {
		t.Fatal(string(data), e)
	}
}

func TestProgressNeedsOneTerminalResponse(t *testing.T) {
	for _, script := range []string{`read -r x; printf 'progress\n'`, `read -r x; printf 'progress\ndone\nextra\n'`} {
		c, _ := startChannel(t, script, 64)
		deadline := time.Now().Add(startBudget)
		var seen []string
		_, err := c.ExchangeFrames([]byte("run"), deadline, nil, func(data []byte) (bool, error) {
			seen = append(seen, string(data))
			return string(data) == "done", nil
		})
		if err == nil || err.Kind != invoke.FailureIO || err.Cleanup != invoke.CleanupConfirmed || len(seen) == 0 || seen[0] != "progress" {
			t.Fatal(seen, err)
		}
	}
}

func TestLateOutputAfterFinalRefusesBeforeNextRequest(t *testing.T) {
	for _, next := range []string{"ordinary", "framed"} {
		t.Run(next, func(t *testing.T) {
			c, f := startChannel(t, `mkfifo gate || exit 1
read -r first
echo final
read -r release < gate
echo late
echo ready > emitted
cat > next`, 64)
			deadline := time.Now().Add(startBudget)
			defer c.Terminate(deadline)
			final := func(frame []byte) (bool, error) { return string(frame) == "final", nil }
			if got, err := c.ExchangeFrames([]byte("run"), deadline, nil, final); err != nil || string(got) != "final" {
				t.Fatal(string(got), err)
			}
			gate, err := os.OpenFile(filepath.Join(f.dir, "gate"), os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Close()
			if _, err = gate.WriteString("release\n"); err != nil {
				t.Fatal(err)
			}
			ready(t, filepath.Join(f.dir, "emitted"))
			var failure *invoke.Error
			if next == "ordinary" {
				_, failure = c.Exchange([]byte("keep"), deadline, nil)
			} else {
				_, failure = c.ExchangeFrames([]byte("keep"), deadline, nil, func([]byte) (bool, error) { return true, nil })
			}
			if failure == nil || failure.Kind != invoke.FailureIO || failure.Cleanup != invoke.CleanupConfirmed || failure.Cause.Error() != "unexpected output outside the response frame" {
				t.Fatalf("late output accepted: %v", failure)
			}
			if _, live := c.Pid(); live {
				t.Fatal("child still live")
			}
			if data, e := os.ReadFile(filepath.Join(f.dir, "next")); len(data) > 0 || e != nil && !os.IsNotExist(e) {
				t.Fatal(string(data), e)
			}
		})
	}
}
