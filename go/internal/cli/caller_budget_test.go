package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native #4260 (tmux/mod.rs caller_pane_required, io_tests.rs:247): for the
// commands that cannot do without the caller's pane, a caller check that
// ran out of its budget is RECONCILIATION_FAILED with tmux's own sentence
// and never PANE_NOT_FOUND; a check that answered and did not match, and
// every other command's check, stay "no pane".
func TestRequiredCallerBudgetIsNotAMissingPane(t *testing.T) {
	env := map[string]string{"TMUX": "/tmp/private-test/s,7,0", "TMUX_PANE": "%1"}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	refuse := func(err error) callerDiscovery {
		return func(context.Context, string, uint64, string, int) (tmux.PaneSnapshot, error) {
			return tmux.PaneSnapshot{}, err
		}
	}
	absent := errors.New("can't find pane")
	for _, tc := range []struct {
		name             string
		required         bool
		ordinary, budget error
		code, message    string
		status           int
	}{
		{"required, budget spent", true, absent, tmux.ErrCallerBudget, "RECONCILIATION_FAILED",
			"tmux did not answer within 5 s while checking the caller pane (ETIMEDOUT).", 1},
		{"required, answered without the pane", true, tmux.ErrCallerBudget, absent, "PANE_NOT_FOUND",
			"Not running inside a resolvable tmux pane.", 3},
		{"another command keeps its second", false, absent, tmux.ErrCallerBudget, "PANE_NOT_FOUND",
			"Not running inside a resolvable tmux pane.", 3},
	} {
		cli := bindingCLI{lookup: lookup, discover: refuse(tc.ordinary), discoverRequired: refuse(tc.budget), requiredCaller: tc.required}
		_, failure := cli.callerClaim(context.Background())
		if failure == nil || failure.Code != tc.code || failure.Message != tc.message || failure.Status != tc.status {
			t.Errorf("%s: %+v", tc.name, failure)
		}
	}
}

type slowCallerRead struct {
	t     *testing.T
	calls int
}

func (r *slowCallerRead) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	r.calls++
	if _, bounded := ctx.Deadline(); !bounded || spec.Timeout != tmux.RequiredCallerTimeout {
		r.t.Fatalf("bounded: %v, command budget: %v", bounded, spec.Timeout)
	}
	return ports.Bounded{}, context.DeadlineExceeded
}

func TestWhoamiSnapshotBudgetIsNotAMissingPane(t *testing.T) {
	runner := &slowCallerRead{t: t}
	b := bindingCLI{
		host:   tmux.Client{Path: "/usr/bin/tmux", Process: runner},
		caller: &callerClaim{pane: ports.PaneRef{Server: "/tmp/private-test/s", PaneID: "%1"}},
	}
	got, ok := b.whoami(t.Context()).(*output.Failure)
	if !ok || got.Code != "RECONCILIATION_FAILED" || got.Status != 1 || runner.calls != 1 {
		t.Fatalf("whoami: %+v after %d calls", got, runner.calls)
	}
}
