package cli

import (
	"context"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// No driver answers for the built-in host or tmux. A member whose built-in
// terminal ended with its supervisor can be bound in a pane of another host.
func TestAnEndedBuiltinTerminalLetsItsMemberGoToAnotherHost(t *testing.T) {
	identity := core.Identity{ID: "a", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	binding := core.Binding{ID: "b", IdentityID: "a", PaneID: "pty_1", PanePID: 41,
		Server: core.ServerEvidence{Host: "pty", ID: "s", Socket: "/state/pty/1.sock", PID: 40, StartTime: "ps-v1:Mon Jan 1 00:00:00 2001"}}
	for _, tc := range []struct {
		name string
		seen runtime.Observation
		want core.BindingEvidence
	}{
		{"it ended", runtime.Observation{State: runtime.Gone}, core.BindingEndpointLost},
		{"it cannot be read", runtime.Observation{State: runtime.Unknown}, core.BindingUnknown},
	} {
		cli := bindingCLI{process: func(context.Context, int) (runtime.Observation, error) { return tc.seen, nil }}
		if got, _ := core.EvaluateBinding(identity, &binding, cli.guardedRecordedProbe(t.Context(), binding)); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
