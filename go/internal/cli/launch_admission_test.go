//go:build darwin || linux

package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Native can_admit (run_command/run.rs:548-566) then check_process
// (run_command/resume.rs:66-89) on the bound row's recorded process.
func TestResumeLaunchAdmissionMatchesNativeOutcomes(t *testing.T) {
	exact := runtime.Incarnation{PID: 4242, Start: "ps-v1:Mon Dec  7 01:00:00 2026"}
	exact.Start = "ps-v1:" + strings.Join(strings.Fields(strings.TrimPrefix(exact.Start, "ps-v1:")), " ")
	identity := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Direct", Lifetime: core.LifetimeSaved}
	binding := core.Binding{PaneID: "%1", Session: core.BindingSessionState{RuntimeState: "running",
		Runtime: &core.ProcessIncarnation{PID: uint64(exact.PID), StartIdentity: exact.Start}}}
	const attached = "An agent is still attached to this pane (possibly suspended). Resume it with fg or exit it first."
	for _, tc := range []struct {
		name     string
		observed runtime.Observation
		want     string
	}{
		{"live", runtime.Observation{State: runtime.Alive, Incarnation: exact}, attached},
		{"stopped", runtime.Observation{State: runtime.Suspended, Incarnation: exact}, attached},
		{"unknown", runtime.Observation{State: runtime.Unknown}, "TMT cannot confirm that the recorded agent in pane %1 has ended."},
		{"gone", runtime.Observation{State: runtime.Gone}, ""},
		{"reused pid", runtime.Observation{State: runtime.Alive,
			Incarnation: runtime.Incarnation{PID: exact.PID, Start: "ps-v1:Thu Jan 1 00:00:00 1970"}}, ""},
	} {
		observe := func(context.Context, int) (runtime.Observation, error) { return tc.observed, nil }
		failure := resumeLaunchAdmissionWith(t.Context(), observe, identity, binding)
		switch {
		case tc.want == "" && failure != nil:
			t.Fatalf("%s = %+v", tc.name, failure)
		case tc.want != "" && (failure == nil || failure.Status != 5 || !strings.HasPrefix(failure.Message, tc.want)):
			t.Fatalf("%s = %+v, want %q", tc.name, failure, tc.want)
		}
	}
	observe := func(context.Context, int) (runtime.Observation, error) {
		t.Fatal("observed a binding with no recorded process")
		return runtime.Observation{}, nil
	}
	if failure := resumeLaunchAdmissionWith(t.Context(), observe, identity, core.Binding{PaneID: "%1"}); failure != nil {
		t.Fatalf("no recorded process = %+v", failure)
	}
}
