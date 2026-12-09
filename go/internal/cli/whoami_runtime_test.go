package cli

import (
	"context"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// A2 (codex-hooks :450, first fail :597). Native whoami's sessionState is
// the observed runtime, process/runtime.rs binding_runtime :253-297: a
// provider session that ended (stored ended, or unknown after an ended
// transition) whose recorded key is alive and still descends from the pane
// is running; a gone key is ended; a running runtime whose launch owner is
// not alive is unknown. "This observation never repairs the stored session."
func TestWhoamiSessionStateObservesTheRecordedRuntimeAsNative(t *testing.T) {
	const start = "ps-v1:Sun Nov 29 10:30:00 2026"
	ended, resumed := "ended", "resumed"
	key := core.ProcessIncarnation{PID: 20, StartIdentity: start}
	owner := core.ProcessIncarnation{PID: 15, StartIdentity: start}
	for _, tc := range []struct {
		name, stored       string
		last               *string
		owner              *core.ProcessIncarnation
		keyGone, ownerGone bool
		outsidePane        bool
		want               string
	}{
		{name: "running", stored: "running", last: &resumed, want: "running"},
		{name: "unknown after an end, alive in the pane", stored: "unknown", last: &ended, want: "running"},
		{name: "ended, alive in the pane", stored: "ended", last: &ended, want: "running"},
		{name: "ended, alive outside the pane", stored: "ended", last: &ended, outsidePane: true, want: "unknown"},
		{name: "unknown without an end", stored: "unknown", last: &resumed, want: "unknown"},
		{name: "running, key gone", stored: "running", last: &resumed, keyGone: true, want: "ended"},
		{name: "running, launch owner gone", stored: "running", last: &resumed, owner: &owner, ownerGone: true, want: "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound := core.Binding{PanePID: 10, Session: core.BindingSessionState{RuntimeState: tc.stored, LastTransition: tc.last,
				Runtime: &key, LaunchOwner: tc.owner}}
			process := func(_ context.Context, pid int) (runtime.Observation, error) {
				live := runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: start}}
				if pid == 20 && tc.keyGone || pid == 15 && tc.ownerGone {
					live.Incarnation.Start = "ps-v1:Sun Nov 29 10:31:00 2026"
				}
				return live, nil
			}
			ancestry := func(_ context.Context, pid, _, pane int) (bool, error) {
				return pid == 20 && pane == 10 && !tc.outsidePane, nil
			}
			if got := callerRuntimeState(t.Context(), bound, process, ancestry); got != tc.want {
				t.Fatalf("sessionState = %q, want %q", got, tc.want)
			}
		})
	}
}
