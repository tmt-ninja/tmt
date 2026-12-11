package process

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native process.rs :122-131: "External command failed: {kind:?}" and
// " (cleanup failed)"; CommandFailure :75-84 is Spawn, Timeout, OutputLimit,
// Io, Exit { code, signal }.
func TestCommandFailureUsesNativeDisplay(t *testing.T) {
	for _, row := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("start child: %w: %w", ErrChildNotStarted, errors.New("enoent")), "External command failed: Spawn"},
		{context.DeadlineExceeded, "External command failed: Timeout"},
		{ErrOutputLimit, "External command failed: OutputLimit"},
		{errors.Join(context.DeadlineExceeded, fmt.Errorf("%w: kill", ErrChildCleanupUnconfirmed)), "External command failed: Timeout (cleanup failed)"},
		{ErrChildCleanupUnconfirmed, "External command failed: Io (cleanup failed)"},
	} {
		got := RunFailure(row.err)
		if got == nil || got.Error() != row.want || !errors.Is(got, row.err) {
			t.Errorf("RunFailure(%v) = %v, want %q with the cause kept", row.err, got, row.want)
		}
	}
	for _, err := range []error{nil, context.Canceled, errors.New("child executable must be absolute")} {
		if got := RunFailure(err); got != nil {
			t.Errorf("RunFailure(%v) = %v, want none: not the runner's own failure", err, got)
		}
	}
	if got := ExitFailure(ports.Bounded{ExitCode: 3}).Error(); got != "External command failed: Exit { code: Some(3), signal: None }" {
		t.Errorf("exit = %q", got)
	}
	if got := ExitFailure(ports.Bounded{ExitCode: -1, Signal: 9}).Error(); got != "External command failed: Exit { code: None, signal: Some(9) }" {
		t.Errorf("signal = %q", got)
	}
}
