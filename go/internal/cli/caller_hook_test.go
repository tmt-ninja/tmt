package cli

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native provider_hook_command.rs observe_pane_snapshot_with: a caller
// snapshot without the pane is retried every 10 ms until the hook deadline;
// other probe failures end at once.
func TestHookCallerSnapshotRetriesLikeNative(t *testing.T) {
	live := func(pane ports.PaneRef) core.EndpointProbe {
		return core.EndpointProbe{State: core.EndpointProbeLive,
			Server: core.ServerEvidence{Host: "tmux", Socket: pane.Server, ID: "fixture", PID: 42, StartTime: "1700000000"},
			Panes:  []core.PaneObservation{{ID: pane.PaneID, PID: 45}}}
	}
	missing := func(pane ports.PaneRef) core.EndpointProbe {
		probe := live(pane)
		probe.Panes = nil
		return probe
	}
	selector := func(probe func(int, ports.PaneRef) (core.EndpointProbe, error)) (callerSelector, *int) {
		calls := new(int)
		env := map[string]string{"TMUX": "/tmp/private-test,42,0", "TMUX_PANE": "%9"}
		return callerSelector{
			lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
			probe: func(_ context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
				*calls++
				return probe(*calls, pane)
			},
		}, calls
	}

	t.Run("pane appears after missing snapshots", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
		defer cancel()
		s, calls := selector(func(call int, pane ports.PaneRef) (core.EndpointProbe, error) {
			if call <= 3 {
				return missing(pane), nil
			}
			return live(pane), nil
		})
		claim, probe, failure := s.observeHook(ctx)
		if failure != nil || claim.pane.PaneID != "%9" || probe.Server.ID != "fixture" || *calls != 4 {
			t.Fatalf("observeHook = %+v %+v %v after %d probes", claim, probe, failure, *calls)
		}
	})
	t.Run("pane never appears", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		defer cancel()
		s, calls := selector(func(_ int, pane ports.PaneRef) (core.EndpointProbe, error) { return missing(pane), nil })
		started := time.Now()
		_, _, failure := s.observeHook(ctx)
		if failure == nil || failure.Code != "PANE_NOT_FOUND" || *calls < 2 || time.Since(started) < 100*time.Millisecond {
			t.Fatalf("observeHook = %v after %d probes in %v", failure, *calls, time.Since(started))
		}
	})
	t.Run("tmux command failures are retried", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
		defer cancel()
		// A tmux command that times out under load is native TmuxFailure::Command.
		failing := tmux.Client{Path: "/bin/false", Process: timeoutRunner{}}
		s, calls := selector(func(call int, pane ports.PaneRef) (core.EndpointProbe, error) {
			if call <= 2 {
				return failing.ProbeBinding(ctx, ports.PaneRef{Server: filepath.Join(t.TempDir(), "s"), PaneID: pane.PaneID})
			}
			return live(pane), nil
		})
		if _, _, failure := s.observeHook(ctx); failure != nil || *calls != 3 {
			t.Fatalf("observeHook = %v after %d probes", failure, *calls)
		}
	})
	t.Run("other failures end at once", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
		defer cancel()
		s, calls := selector(func(int, ports.PaneRef) (core.EndpointProbe, error) {
			return core.EndpointProbe{}, errors.New("tmux runner failed")
		})
		if _, _, failure := s.observeHook(ctx); failure == nil || failure.Code != "PANE_NOT_FOUND" || *calls != 1 {
			t.Fatalf("observeHook = %v after %d probes", failure, *calls)
		}
	})
}

type timeoutRunner struct{}

func (timeoutRunner) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	return ports.Bounded{}, context.DeadlineExceeded
}
