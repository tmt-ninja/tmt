package tmux

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native tmux/mod.rs run: a non-zero exit and every runner failure (a spent
// deadline, a wait error, output over its bound) are TmuxFailure::Command;
// a refusal before running is not.
func TestIsCommandFailureMatchesNativeCommandClass(t *testing.T) {
	exit := &commandExit{op: "display-message", diagnostic: "can't find pane", status: 1}
	for _, err := range []error{exit, fmt.Errorf("probe: %w", exit),
		&commandFailure{errors.New("tmux display-message: signal: killed")},
		fmt.Errorf("probe: %w", &commandFailure{context.DeadlineExceeded})} {
		if !IsCommandFailure(err) {
			t.Fatalf("%v is not a command failure", err)
		}
	}
	for _, err := range []error{nil, errors.New("tmux socket must be an explicit absolute path"), context.DeadlineExceeded} {
		if IsCommandFailure(err) {
			t.Fatalf("%v is a command failure", err)
		}
	}
	runner := Client{Path: "/bin/false", Process: failingRunner{}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runner.runCommand(ctx, 64, nil, nil, []string{"display-message"}); !IsCommandFailure(err) {
		t.Fatalf("spent deadline = %v", err)
	}
	if _, err := runner.runCommand(context.Background(), 64, nil, nil, []string{"display-message"}); !IsCommandFailure(err) {
		t.Fatalf("runner timeout = %v", err)
	}
}

type failingRunner struct{}

func (failingRunner) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	return ports.Bounded{}, context.DeadlineExceeded
}

// slowRunner answers only when its command's bound or context ends, as a
// tmux that never replies does.
type slowRunner struct{ bounds *[]time.Duration }

func (r slowRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	*r.bounds = append(*r.bounds, spec.Timeout)
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	<-ctx.Done()
	return ports.Bounded{}, ctx.Err()
}

// Native Tmux::caller_pane_required (tmux/mod.rs:401-422): a complete claim's
// one check gets the required budget and running out of it is the budget
// error; without a complete claim, or when the caller's own context ends,
// nothing is reported as the budget.
func TestRequiredCallerCheckReportsItsBudget(t *testing.T) {
	var bounds []time.Duration
	client := Client{Path: "/bin/false", Process: slowRunner{&bounds}}
	_, timedOut, err := client.discoverCaller(context.Background(), "/tmp/private-test/s", 7, "%1", 1, 20*time.Millisecond)
	if !timedOut || !errors.Is(err, context.DeadlineExceeded) || len(bounds) != 1 || bounds[0] != 20*time.Millisecond {
		t.Fatalf("claimed check: timedOut=%v err=%v bounds=%v", timedOut, err, bounds)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, timedOut, err := client.discoverCaller(cancelled, "/tmp/private-test/s", 7, "%1", 1, 20*time.Millisecond); timedOut || err == nil {
		t.Fatalf("a cancelled caller is not the budget: timedOut=%v err=%v", timedOut, err)
	}
	if RequiredCallerTimeout != 5*time.Second || operationTimeout != time.Second ||
		ErrCallerBudget.Error() != "tmux did not answer within 5 s while checking the caller pane" {
		t.Fatalf("native bounds or text changed: %v %v %q", RequiredCallerTimeout, operationTimeout, ErrCallerBudget)
	}
}

// Native Tmux::probe (tmux/mod.rs:644-654): a failed scoped probe is an
// error only for a cleanup failure (or a denied socket, pinned with the
// socket dial tests); a spent bound, a failed run and a tmux exit leave the
// recorded server unknown.
func TestFailedScopedProbeIsUnknownUnlessCleanupFailed(t *testing.T) {
	const socket = "/tmp/private-test/absent/s"
	exit := &commandExit{op: "list-panes", diagnostic: "no server running on " + socket, status: 1}
	for _, err := range []error{exit, &commandFailure{context.DeadlineExceeded},
		&commandFailure{errors.New("tmux list-panes: connection refused")}} {
		if !ProbeFailureIsUnknown(context.Background(), socket, err) {
			t.Errorf("%v fails the listing", err)
		}
	}
	for _, err := range []error{nil, &commandFailure{fmt.Errorf("%w: wait", process.ErrChildCleanupUnconfirmed)}} {
		if ProbeFailureIsUnknown(context.Background(), socket, err) {
			t.Errorf("%v is treated as unknown", err)
		}
	}
}

// boundRecorder refuses every command at once and records the process bound
// each tmux command was given.
type boundRecorder struct {
	tmux   string
	bounds *[]time.Duration
}

func (r boundRecorder) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if spec.Path == r.tmux {
		*r.bounds = append(*r.bounds, spec.Timeout)
	}
	return ports.Bounded{}, errors.New("refused")
}

// The required caller budget is the only bound change (native tmux/mod.rs
// OPERATION_TIMEOUT 1 s, REQUIRED_CALLER_TIMEOUT 5 s): the check of a
// complete TMUX and TMUX_PANE claim through DiscoverRequiredCaller gets
// 5 s; the same check through DiscoverCaller, a required check without a
// complete claim, and every other tmux command keep the 1 s process bound.
func TestOnlyTheRequiredCallerCheckLeavesTheOneSecondBound(t *testing.T) {
	const tmux, socket = "/private-test/bin/tmux", "/tmp/private-test/s"
	bounds := func(run func(Client)) []time.Duration {
		var seen []time.Duration
		run(Client{Path: tmux, Process: boundRecorder{tmux, &seen}})
		return seen
	}
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		run  func(Client)
		want time.Duration
	}{
		{"required check of a complete claim", func(c Client) { _, _ = c.DiscoverRequiredCaller(ctx, socket, 7, "%1", 1) }, 5 * time.Second},
		{"ordinary check of a complete claim", func(c Client) { _, _ = c.DiscoverCaller(ctx, socket, 7, "%1", 1) }, time.Second},
		{"scoped binding probe", func(c Client) {
			_, _ = c.ProbeBindings(ctx, core.ServerEvidence{Host: "tmux", Socket: socket, PID: 7}, []string{"%1"})
		}, time.Second},
		{"any command on a socket", func(c Client) { _, _ = c.run(ctx, socket, 64, nil, "display-message", "-p", "x") }, time.Second},
		{"a default-server pane read", func(c Client) { _, _ = c.runPaneRead(ctx, "", 64, "list-panes", "-a", "-F", "x") }, time.Second},
	} {
		got := bounds(tc.run)
		if len(got) == 0 {
			t.Errorf("%s: no tmux command ran", tc.name)
		}
		for _, bound := range got {
			if bound != tc.want {
				t.Errorf("%s: process bound %v, want %v", tc.name, bound, tc.want)
			}
		}
	}
	// Without a complete claim the required check is the ordinary discovery:
	// whatever tmux command it reaches keeps one second.
	for _, bound := range bounds(func(c Client) { _, _ = c.DiscoverRequiredCaller(ctx, socket, 7, "", 1) }) {
		if bound != time.Second {
			t.Errorf("required check without a pane claim: process bound %v", bound)
		}
	}
}

func TestInterruptedProbeDistinguishesACompletedTmuxExit(t *testing.T) {
	for _, row := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("probe: %w", &commandFailure{context.DeadlineExceeded}), true},
		{&commandFailure{process.ErrOutputLimit}, true},
		{&commandFailure{process.ErrChildCleanupUnconfirmed}, true},
		{&commandFailure{errors.New("read probe output")}, true},
		{&commandFailure{process.ErrChildNotStarted}, false},
		{&commandExit{op: "list-panes", status: 1}, false},
		{ErrCallerUnobserved, false},
		{nil, false},
	} {
		if got := IsInterruptedProbe(row.err); got != row.want {
			t.Errorf("IsInterruptedProbe(%v) = %v, want %v", row.err, got, row.want)
		}
	}
}
