package host

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A failed driver call says native host.rs HostError over process.rs
// CommandError (:75-84, :122-131), with the kinds from the shared process
// helper. Every row here is the text this package gave before it used the
// helper.
func TestDriverCommandFailureTextIsNativeDisplay(t *testing.T) {
	op := driverprotocol.OpSnapshot
	const prefix = "Driver fixture: External command failed: "
	for _, row := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("start child: %w", process.ErrChildNotStarted), "Spawn"},
		{context.DeadlineExceeded, "Timeout"},
		{process.ErrOutputLimit, "OutputLimit"},
		{errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed), "Timeout (cleanup failed)"},
		{process.ErrChildCleanupUnconfirmed, "Io (cleanup failed)"},
		// Not the runner's own failures: the kind this package keeps.
		{context.Canceled, "Io"},
		{errors.New("any other error"), "Io"},
	} {
		failure := driverRunFailure("fixture", op, row.err)
		if got := failure.HostText(); got != prefix+row.want || !errors.Is(failure, row.err) {
			t.Errorf("run failure %v = %q, want %q with the cause kept", row.err, got, prefix+row.want)
		}
	}
	for _, row := range []struct {
		got  ports.Bounded
		want string
	}{
		{ports.Bounded{ExitCode: 3}, prefix + "Exit { code: Some(3), signal: None }"},
		{ports.Bounded{ExitCode: -1, Signal: 9}, prefix + "Exit { code: None, signal: Some(9) }"},
		{ports.Bounded{Truncated: true}, prefix + "OutputLimit"},
		{ports.Bounded{Truncated: true, ExitCode: 3}, prefix + "OutputLimit"},
		// Neither a signal nor a positive code: no native text.
		{ports.Bounded{ExitCode: -1}, ""},
	} {
		if got := driverExitFailure("fixture", op, row.got).HostText(); got != row.want {
			t.Errorf("exit failure %+v = %q, want %q", row.got, got, row.want)
		}
	}
}
