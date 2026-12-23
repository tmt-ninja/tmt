package tmux

import (
	"context"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type budgetRunner struct{ command, total time.Duration }

func (r *budgetRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	end, _ := ctx.Deadline()
	r.command, r.total = spec.Timeout, time.Until(end)
	return ports.Bounded{}, context.DeadlineExceeded
}

// The start of a member waits for a busy tmux; every other command keeps its
// second (#8844).
func TestAStartGivesEveryTmuxCommandItsBudget(t *testing.T) {
	for _, test := range []struct{ budget, command, total time.Duration }{
		{0, time.Second, 3 * time.Second},
		{RequiredCallerTimeout, 5 * time.Second, 15 * time.Second},
	} {
		runner := &budgetRunner{}
		var slow string
		client := Client{Process: runner, Path: "/usr/bin/tmux", Budget: test.budget, Slow: &slow}
		if _, err := client.ProbeBinding(t.Context(), ports.PaneRef{Server: "/private/budget/tmux", PaneID: "%1"}); err == nil {
			t.Fatal("a tmux that does not answer gave a probe")
		}
		if slow != "list-panes" {
			t.Fatalf("slow command %q", slow)
		}
		if runner.command != test.command || runner.total > test.total || runner.total < test.total-time.Second {
			t.Fatalf("budget %s: command %s of %s", test.budget, runner.command, runner.total)
		}
	}
}
