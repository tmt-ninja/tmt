package digest

import (
	"context"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestTimerChecks(t *testing.T) {
	rule := core.DigestRule{Mode: "enforce", Check: core.DigestRuleCheck{Kind: "script", Body: "untrusted", TimeoutMs: 250}}
	for _, tc := range []struct {
		out  string
		exit int
		err  error
		want string
	}{
		{"", 0, nil, "empty_stdout"}, {"report", 0, nil, ""}, {"report", 1, nil, "script_failed"}, {"", 0, context.DeadlineExceeded, "timeout"},
	} {
		calls := 0
		proc := digestProcessFunc(func(ctx context.Context, s ports.ProcessSpec) (ports.Bounded, error) {
			calls++
			if s.Path != "/private/approved" || s.Timeout != 250*time.Millisecond || s.MaxOut != 8192 || len(s.Env) != 0 || s.Env == nil {
				t.Fatalf("unsafe spec %+v", s)
			}
			return ports.Bounded{Stdout: []byte(tc.out), ExitCode: tc.exit}, tc.err
		})
		if got := CheckTimer(t.Context(), rule, proc, nil); got != "script_unapproved" || calls != 0 {
			t.Fatalf("default %s starts %d", got, calls)
		}
		approve := func(core.DigestRuleCheck) (string, []string) { return "/private/approved", nil }
		if got := CheckTimer(t.Context(), rule, proc, approve); got != tc.want || calls != 1 {
			t.Fatalf("got %q starts %d", got, calls)
		}
	}
}
