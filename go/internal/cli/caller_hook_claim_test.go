package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A callback's supplied TMUX and TMUX_PANE are checked once before any
// wait, as native observed_hook_pane asks Host::caller_pane first
// (provider_hook_command.rs :1153; tmux/caller.rs resolve :104-131, one
// display-message). A claim that does not hold, or whose check fails, is no
// pane at all and nothing is polled (tmux/mod.rs optional_observation
// :827-833); only a failed cleanup stays an error. The snapshot wait is for
// a claim that passed.
func TestHookCallerChecksItsClaimOnceBeforeWaiting(t *testing.T) {
	claimed := ports.PaneRef{Server: "/tmp/private-test", PaneID: "%9"}
	holds := tmux.PaneSnapshot{Pane: claimed, Server: core.ServerEvidence{Host: "tmux", Socket: claimed.Server, PID: 42}}
	elsewhere := holds
	elsewhere.Pane.Server, elsewhere.Server.Socket = "/private/tmp/real-socket", "/private/tmp/real-socket"
	restarted := holds
	restarted.Server.PID = 43
	for _, tc := range []struct {
		name      string
		seen      tmux.PaneSnapshot
		err       error
		checks    int
		probes    int
		probed    bool
		errorKept bool
	}{
		{"the socket path differs as text", elsewhere, nil, 1, 0, false, false},
		{"another server answers at the path", restarted, nil, 1, 0, false, false},
		{"the check's command fails", tmux.PaneSnapshot{}, errors.New("tmux display-message: exit 1"), 1, 0, false, false},
		{"the check's cleanup is unconfirmed", tmux.PaneSnapshot{}, process.ErrChildCleanupUnconfirmed, 1, 0, true, true},
		{"the claim holds", holds, nil, 1, 1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
			defer cancel()
			env := map[string]string{"TMUX": claimed.Server + ",42,0", "TMUX_PANE": claimed.PaneID}
			var checks, probes int
			s := callerSelector{
				lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
				discover: func(_ context.Context, socket string, pid uint64, pane string, _ int) (tmux.PaneSnapshot, error) {
					checks++
					if socket != claimed.Server || pid != 42 || pane != claimed.PaneID {
						t.Fatalf("check asked %q %d %q", socket, pid, pane)
					}
					return tc.seen, tc.err
				},
				probe: func(_ context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					return core.EndpointProbe{State: core.EndpointProbeLive,
						Server: core.ServerEvidence{Host: "tmux", Socket: pane.Server, ID: "fixture", PID: 42, StartTime: "1700000000"},
						Panes:  []core.PaneObservation{{ID: pane.PaneID, PID: 45}}}, nil
				},
			}
			s.hookClaim = new(hookClaimAnswer)
			_, _, failure, probed, err := s.observeCallerWithError(ctx, true)
			if checks != tc.checks || probes != tc.probes || probed != tc.probed || (err != nil) != tc.errorKept ||
				(failure == nil) != (tc.probes == 1) {
				t.Fatalf("checks=%d probes=%d probed=%t err=%v failure=%+v; want checks=%d probes=%d probed=%t error kept=%t",
					checks, probes, probed, err, failure, tc.checks, tc.probes, tc.probed, tc.errorKept)
			}
			// A second route of the same callback reuses a settled answer and
			// asks tmux nothing more; an error is asked again.
			_, _, _, again, _ := s.observeCallerWithError(ctx, true)
			if want := tc.checks + map[bool]int{true: 1, false: 0}[tc.errorKept]; checks != want || again != tc.probed {
				t.Fatalf("second route: checks=%d probed=%t, want checks=%d probed=%t", checks, again, want, tc.probed)
			}
		})
	}
}
