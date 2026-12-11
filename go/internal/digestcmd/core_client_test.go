package digestcmd

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type observedCore func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (observe observedCore) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return observe(ctx, spec)
}

func TestCoreClockUsesPublicAPIAndRequiresTheExactParentAndToken(t *testing.T) {
	for _, row := range []struct {
		name, response, code string
		status               int
		err                  error
	}{
		{"exact", `{"schemaVersion":1,"state":"running","holder":{"token":"exact","pid":42}}`, "", 0, nil},
		{"token", `{"schemaVersion":1,"state":"running","holder":{"token":"other","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"parent", `{"schemaVersion":1,"state":"running","holder":{"token":"exact","pid":43}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"state", `{"schemaVersion":1,"state":"unconfirmed","holder":{"token":"exact","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"version", `{"schemaVersion":2,"state":"running","holder":{"token":"exact","pid":42}}`, "DIGEST_CLOCK_LOST", 0, nil},
		{"response", "not JSON", "CORE_RESPONSE_INVALID", 0, nil},
		{"api failure", `{"error":{"code":"STORAGE_BUSY","message":"Busy"}}`, "STORAGE_BUSY", 1, nil},
		{"spawn failure", "", "CORE_UNAVAILABLE", 0, process.ErrChildNotStarted},
		{"uncertain deadline", "", "CORE_UNAVAILABLE", 0, errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed)},
	} {
		t.Run(row.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fake-core")
			calls := 0
			client := coreClient{program: path, runner: observedCore(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if spec.Path != path || !slices.Equal(spec.Args, []string{"api"}) ||
					string(spec.Stdin) != `{"version":1,"operation":"tick.status","input":{}}` ||
					spec.Timeout != 15*time.Second || spec.MaxOut != 1<<20 {
					t.Fatalf("unexpected Core call: %s %q %s %s %d", spec.Path, spec.Args, spec.Stdin, spec.Timeout, spec.MaxOut)
				}
				return ports.Bounded{ExitCode: row.status, Stdout: []byte(row.response)}, row.err
			})}
			failure := client.verifyClock(t.Context(), "exact", 42)
			if calls != 1 || (failure == nil) != (row.code == "") || (failure != nil && failure.Code != row.code) {
				t.Fatalf("calls = %d, failure = %+v, want one call and code %q", calls, failure, row.code)
			}
			if row.name == "uncertain deadline" && failure.Message != "Invocation failed: Deadline (cleanup unconfirmed; outcome unknown)" {
				t.Fatalf("uncertain failure = %+v", failure)
			}
		})
	}
}
