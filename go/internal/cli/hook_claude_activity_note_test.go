package cli

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// What a Claude activity hook answers for its observation (native
// provider_hook_command.rs): the bound server is named for an observed
// event alone (:2781-2784); an event of another session ends as
// Observation::default(), with no server and no failure (:2543-2562,
// :2630-2646); a failed observation is Err, which the hook reports as a
// failed callback and names nothing (:2936-2960, execute :198-213).
func TestClaudeActivityHookNamesTheServerOnlyForAnObservedEvent(t *testing.T) {
	server := core.ServerEvidence{Host: "tmux", Socket: "/tmp/s", PID: 7}
	for _, tc := range []struct {
		name          string
		observed      bool
		err           error
		named, failed bool
		goesOnToAForm bool
	}{
		{name: "observed", observed: true, named: true, goesOnToAForm: true},
		{name: "not this session's event"},
		{name: "the observation failed", err: errors.New("Claude preferences changed during activity"), failed: true},
		{name: "a failure is not softened by observed", observed: true, err: errors.New("read failed"), failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, state := withHookBudget(t.Context())
			if got := noteClaudeActivity(ctx, server, tc.observed, tc.err); got != tc.goesOnToAForm {
				t.Errorf("the hook goes on to the form = %t, want %t", got, tc.goesOnToAForm)
			}
			if named := state.workspace != nil; named != tc.named {
				t.Errorf("the server is named = %t (%+v), want %t", named, state.workspace, tc.named)
			}
			if state.failed != tc.failed {
				t.Errorf("the hook is noted failed = %t, want %t", state.failed, tc.failed)
			}
		})
	}
}
