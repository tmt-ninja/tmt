package tmux

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsCommandExitMatchesOnlyCompletedTmuxStatus(t *testing.T) {
	exit := &commandExit{op: "display-message", diagnostic: "can't find pane", status: 1}
	if !IsCommandExit(exit) || !IsCommandExit(fmt.Errorf("probe: %w", exit)) {
		t.Fatal("a completed non-zero tmux status must be retryable")
	}
	if IsCommandExit(errors.New("tmux display-message: signal: killed")) || IsCommandExit(nil) {
		t.Fatal("runner failures and success are not tmux command exits")
	}
}
