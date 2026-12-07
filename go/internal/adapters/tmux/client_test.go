package tmux

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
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
