package cli

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native consumption_sample_command.rs tick (:76-91): a worker the runner
// could not complete prints "worker {kind}" with the kind's Debug text
// (process.rs CommandFailure :74-84), and a non-zero exit is such a
// failure; a clean exit prints the outcome it reported.
func TestSamplerDebugLineNamesTheWorkersFailureKind(t *testing.T) {
	for name, tc := range map[string]struct {
		result ports.Bounded
		err    error
		want   string
	}{
		"did not start": {err: fmt.Errorf("start child: %w: %w", process.ErrChildNotStarted, errors.New("enoent")), want: "worker Spawn"},
		"timed out":     {err: fmt.Errorf("wait: %w", context.DeadlineExceeded), want: "worker Timeout"},
		"too much":      {result: ports.Bounded{Truncated: true}, err: process.ErrOutputLimit, want: "worker OutputLimit"},
		"other":         {err: errors.New("read stdout"), want: "worker Io"},
		"exit 1":        {result: ports.Bounded{ExitCode: 1}, want: "worker Exit { code: Some(1), signal: None }"},
		"killed":        {result: ports.Bounded{ExitCode: -1, Signal: 9}, want: "worker Exit { code: None, signal: Some(9) }"},
		"skipped":       {result: ports.Bounded{Stdout: []byte("Skipped")}, want: "skipped"},
		"declined":      {result: ports.Bounded{Stdout: []byte("CommitDeclined")}, want: "commit declined"},
		"no counter":    {result: ports.Bounded{Stdout: []byte("NoCounter")}, want: "commit without a counter"},
		"committed":     {result: ports.Bounded{Stdout: []byte("CounterCommitted")}, want: "counter committed"},
		"no report":     {result: ports.Bounded{}, want: "worker exited without a report"},
	} {
		if got := samplerOutcome(tc.result, tc.err); got != tc.want {
			t.Errorf("%s: tmt: sampler %s, want tmt: sampler %s", name, got, tc.want)
		}
	}
}
