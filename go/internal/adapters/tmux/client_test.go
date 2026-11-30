package tmux

import (
	"context"
	"errors"
	"fmt"
	"testing"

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
