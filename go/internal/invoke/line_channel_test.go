package invoke_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Ports of tmt-invoke line_channel_tests.rs for the ordinary exchange,
// streaming receive, close and terminate.

func startChannel(t *testing.T, script string, limit int) (*invoke.LineChannel, fixture) {
	t.Helper()
	f := newFixture(t, script)
	channel, err := invoke.StartLineChannel(invoke.LineChannelOptions{
		Program: filepath.Join(f.dir, "child"), Deadline: time.Now().Add(startBudget), MaxFrameBytes: limit,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return channel, f
}

func TestExchangeDrainsStderrWhileWritingLargeRequest(t *testing.T) {
	const size = 512 * 1024
	channel, _ := startChannel(t, "head -c 524288 /dev/zero >&2; exec cat", size)
	request := strings.Repeat("x", size)
	frame, err := channel.Exchange([]byte(request), time.Now().Add(startBudget), nil)
	if err != nil {
		t.Fatal(err)
	}
	output, err := channel.Close(time.Now().Add(startBudget), nil)
	if err != nil || !output.Status.Success() || string(frame) != request || len(output.Stderr) != size || len(output.Stdout) != 0 {
		t.Fatalf("exchange returned %d bytes, close error %v", len(frame), err)
	}
}

func TestExchangeDoesNotWaitForQuietStderr(t *testing.T) {
	channel, _ := startChannel(t, "exec cat", 64)
	defer func() {
		out, err := channel.Close(time.Now().Add(startBudget), nil)
		if err != nil || !out.Status.Success() || len(out.Stderr)+len(out.Stdout) != 0 {
			t.Errorf("close = %+v, %v", out, err)
		}
	}()
	echo := func(payload string) {
		frame, err := channel.Exchange([]byte(payload), time.Now().Add(startBudget), nil)
		if err != nil || string(frame) != payload {
			t.Fatalf("%q -> %q, %v", payload, frame, err)
		}
	}
	echo("ready") // Exclude process startup from the measured exchanges.
	start := time.Now()
	for i := 1; i <= 20; i++ {
		echo(strings.Repeat("x", i))
	}
	// The old serial stderr wait alone cost at least 20 × 5 ms.
	if elapsed := time.Since(start); elapsed >= 80*time.Millisecond {
		t.Fatalf("20 ready exchanges took %s, want under 80ms", elapsed)
	}
}

func TestReceiveOnlyChildGetsEOFBeforeReadiness(t *testing.T) {
	f := newFixture(t, `if read -r line; then exit 1; fi; echo ready`)
	deadline := time.Now().Add(startBudget)
	ch, err := invoke.StartLineChannel(invoke.LineChannelOptions{
		Program: filepath.Join(f.dir, "child"), Deadline: deadline, MaxFrameBytes: 64, CloseInput: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	line, readErr := ch.Receive(deadline, nil)
	out, closeErr := ch.Close(deadline, nil)
	if readErr != nil || string(line) != "ready" || closeErr != nil || !out.Status.Success() {
		t.Fatalf("receive %q, %v, close %+v, %v", line, readErr, out, closeErr)
	}
}

func TestExchangesAnswerInOrderAndCloseReturnsStatusAndStderr(t *testing.T) {
	channel, _ := startChannel(t, `while IFS= read -r line; do printf 'got %s\n' "$line"; printf e >&2; done; exit 3`, 64)
	for _, request := range []string{"one", "two", ""} {
		frame, err := channel.Exchange([]byte(request), time.Now().Add(startBudget), nil)
		if err != nil || string(frame) != "got "+request {
			t.Fatalf("%q -> %q, %+v", request, frame, err)
		}
	}
	output, err := channel.Close(time.Now().Add(startBudget), nil)
	if err != nil || output.Status.Code != 3 || string(output.Stderr) != "eee" {
		t.Fatalf("close = %+v, %+v", output, err)
	}
	if _, err := channel.Exchange([]byte("late"), time.Now().Add(startBudget), nil); err == nil {
		t.Fatal("a closed channel exchanged")
	}
}

func TestBadFramesAndUnexpectedOutputCloseTheChannel(t *testing.T) {
	channel, _ := startChannel(t, `while IFS= read -r line; do printf 'a\nb\n'; done`, 64)
	if _, err := channel.Exchange([]byte("x\ny"), time.Now().Add(startBudget), nil); err == nil || err.Kind != invoke.FailureIO {
		t.Fatalf("newline payload = %+v", err)
	}
	_, err := channel.Exchange([]byte("x"), time.Now().Add(startBudget), nil)
	if err == nil || err.Kind != invoke.FailureIO || err.Cleanup != invoke.CleanupConfirmed || !strings.Contains(err.Cause.Error(), "unexpected output") {
		t.Fatalf("two frames = %+v", err)
	}
	if _, err := channel.Exchange([]byte("x"), time.Now().Add(startBudget), nil); err == nil {
		t.Fatal("a failed channel exchanged again")
	}
}

func TestEndOfOutputAndLimitsFailWithConfirmedCleanup(t *testing.T) {
	channel, _ := startChannel(t, `read -r line; exit 0`, 64)
	if _, err := channel.Exchange([]byte("x"), time.Now().Add(startBudget), nil); err == nil || err.Kind != invoke.FailureIO || err.Cleanup != invoke.CleanupConfirmed {
		t.Fatalf("eof = %+v", err)
	}
	channel, _ = startChannel(t, `read -r line; printf '12345\n'`, 4)
	if _, err := channel.Exchange([]byte("x"), time.Now().Add(startBudget), nil); err == nil || err.Kind != invoke.FailureOutputLimit || err.Stream != invoke.Stdout {
		t.Fatalf("frame limit = %+v", err)
	}
	channel, _ = startChannel(t, `printf 12345 >&2; read -r line; exec sleep 30`, 4)
	if _, err := channel.Exchange([]byte("x"), time.Now().Add(startBudget), nil); err == nil || err.Kind != invoke.FailureOutputLimit || err.Stream != invoke.Stderr {
		t.Fatalf("stderr limit = %+v", err)
	}
}

func TestSilentChildMeetsTheDeadlineAndIsGone(t *testing.T) {
	channel, f := startChannel(t, `echo $$ > pid; sleep 30`, 64)
	ready(t, filepath.Join(f.dir, "pid"))
	started := time.Now()
	_, err := channel.Exchange([]byte("x"), time.Now().Add(300*time.Millisecond), nil)
	if err == nil || err.Kind != invoke.FailureDeadline || err.Cleanup != invoke.CleanupConfirmed || time.Since(started) > 3*time.Second {
		t.Fatalf("deadline = %+v after %v", err, time.Since(started))
	}
	gone(t, filepath.Join(f.dir, "pid"))
}

func TestReceiveReadsStreamedFramesAndTerminateStopsTheGroup(t *testing.T) {
	channel, f := startChannel(t, `echo $$ > pid; printf 'a\nb\n'; printf c; sleep 1; printf '\n'; sleep 30`, 64)
	for _, want := range []string{"a", "b", "c"} {
		frame, err := channel.Receive(time.Now().Add(startBudget), nil)
		if err != nil || string(frame) != want {
			t.Fatalf("receive %q = %q, %+v", want, frame, err)
		}
	}
	output, err := channel.Terminate(time.Now().Add(startBudget))
	if err != nil || !output.Status.Signaled || output.Status.Signal != 15 {
		t.Fatalf("terminate = %+v, %+v", output, err)
	}
	gone(t, filepath.Join(f.dir, "pid"))
	if _, statErr := os.Stat(f.dir); statErr != nil {
		t.Fatal(statErr)
	}
}

func TestCloseAfterStderrEndedAndAFailedReceiveIsReaped(t *testing.T) {
	channel, _ := startChannel(t, `exec 2>&-; read -r line; printf 'ok\n'; read -r line; exit 0`, 64)
	if frame, err := channel.Exchange([]byte("x"), time.Now().Add(startBudget), nil); err != nil || string(frame) != "ok" {
		t.Fatalf("exchange = %q, %+v", frame, err)
	}
	output, err := channel.Close(time.Now().Add(startBudget), nil)
	if err != nil || !output.Status.Success() || len(output.Stderr) != 0 {
		t.Fatalf("close after stderr ended = %+v, %+v", output, err)
	}
	// Establish the descendant before publishing readiness. A fast reader
	// can terminate the group as soon as the bad frame or EOF is visible.
	for _, script := range []string{`sleep 30 >&- & echo $$ > pid; printf '12345\n'; wait`, `sleep 30 >&- & echo $$ > pid; exec 1>&-; wait`} {
		channel, f := startChannel(t, script, 4)
		ready(t, filepath.Join(f.dir, "pid"))
		_, err := channel.Receive(time.Now().Add(startBudget), nil)
		if err == nil || err.Cleanup != invoke.CleanupConfirmed {
			t.Fatalf("%s: receive = %+v", script, err)
		}
		gone(t, filepath.Join(f.dir, "pid"))
		if _, err := channel.Receive(time.Now().Add(startBudget), nil); err == nil {
			t.Fatal("a failed channel received again")
		}
	}
}

// A stopped wait is not a failure of the child: it keeps running until the
// caller's Terminate signals its group, as native terminate after receive.
func TestAnInterruptedReceiveLeavesTheChildForTerminate(t *testing.T) {
	channel, f := startChannel(t, `echo $$ > pid; trap 'echo graceful > term; exit 0' TERM; printf 'a\n'; while :; do sleep 1; done`, 64)
	if frame, err := channel.Receive(time.Now().Add(startBudget), nil); err != nil || string(frame) != "a" {
		t.Fatalf("receive = %q, %+v", frame, err)
	}
	at := time.Now().Add(200 * time.Millisecond)
	_, err := channel.Receive(time.Now().Add(startBudget), func() bool { return time.Now().After(at) })
	if err == nil || err.Kind != invoke.FailureInterrupted || err.Cleanup != invoke.CleanupNotStarted {
		t.Fatalf("interrupted receive = %+v", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.dir, "term")); statErr == nil {
		t.Fatal("the interrupted receive signalled the child")
	}
	if _, err := channel.Terminate(time.Now().Add(startBudget)); err != nil {
		t.Fatalf("terminate = %+v", err)
	}
	gone(t, filepath.Join(f.dir, "pid"))
	if raw, err := os.ReadFile(filepath.Join(f.dir, "term")); err != nil || string(raw) != "graceful\n" {
		t.Fatalf("the child did not stop on its own TERM handler: %q, %v", raw, err)
	}
}

// A shell may block signals while it forks (dash vforkexec does). A group
// signal in that window stays pending in the shell alone: the shell dies, and
// the new child keeps the pipes. The script waits for that pending signal
// before it forks, so the order is always the same (#8542).
func TestTerminateReachesAChildForkedAfterTheGroupSignal(t *testing.T) {
	channel, f := startChannel(t, `echo $$ > pid; exec perl -e '
use POSIX qw(:signal_h);
$| = 1;
my ($all, $old, $pending) = map { POSIX::SigSet->new } 1..3;
$all->fillset;
sigprocmask(SIG_BLOCK, $all, $old);
print "ready\n";
do { select undef, undef, undef, 0.005; sigpending($pending) } until $pending->ismember(SIGTERM);
if (!fork) { sigprocmask(SIG_SETMASK, $old); exec "sleep", "30" }
sigprocmask(SIG_SETMASK, $old);
sleep 30'`, 64)
	if frame, err := channel.Receive(time.Now().Add(startBudget), nil); err != nil || string(frame) != "ready" {
		t.Fatalf("receive = %q, %+v", frame, err)
	}
	output, err := channel.Terminate(time.Now().Add(startBudget))
	if err != nil || !output.Status.Signaled || output.Status.Signal != 15 {
		t.Fatalf("terminate = %+v, %+v", output, err)
	}
	gone(t, filepath.Join(f.dir, "pid"))
}

// Once the leader is reaped its group ID can belong to someone else, so the
// second signal must not be sent even though a member still holds the pipes.
func TestTerminateSendsNoSecondSignalAfterTheLeaderIsReaped(t *testing.T) {
	channel, f := startChannel(t, `echo $$ > pid
perl -e '$SIG{TERM} = sub { open F, ">>terms"; print F "x\n"; close F }; open F, ">up"; print F "1\n"; close F; select undef, undef, undef, 0.01 until -e "release"' &
exit 0`, 64)
	ready(t, filepath.Join(f.dir, "up"))
	raw, err := os.ReadFile(filepath.Join(f.dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	leader, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	process, err := os.FindProcess(leader)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := process.Wait(); err != nil || !state.Success() {
		t.Fatalf("reap = %v, %v", state, err)
	}
	finished := make(chan *invoke.Error, 1)
	go func() {
		_, err := channel.Terminate(time.Now().Add(startBudget))
		finished <- err
	}()
	// The member lives until it is released, so a slow handler is waited for.
	// A second signal would follow the first within one 20 ms pipe wait.
	ready(t, filepath.Join(f.dir, "terms"))
	time.Sleep(200 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(f.dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err == nil || err.Kind != invoke.FailureIO || err.Phase != invoke.PhaseWait {
		t.Fatalf("terminate without its leader = %+v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(f.dir, "terms")); err != nil || string(raw) != "x\n" {
		t.Fatalf("the member got %q, %v; want one signal", raw, err)
	}
	gone(t, filepath.Join(f.dir, "pid"))
}
