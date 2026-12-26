//go:build darwin || linux

package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A hook of a headless member comes from Codex's app-server, below TMT's
// runner. It proves the runner, which is the process that TMT recorded. The
// same app-server below anything else still proves nobody.
func TestHeadlessRunnerStandsForItsAppServer(t *testing.T) {
	const start = "ps-v1:Sun Nov 29 10:30:00 2026"
	const rows = "10 1 10 20 sh\n15 10 20 20 " + flavor.Binary + "\n18 15 20 20 /fixture/" + flavor.Binary +
		"\n20 18 20 20 codex\n30 20 20 20 sh\n40 30 20 20 " + flavor.Binary
	identity := core.Identity{ID: "identity", Name: "Fixture", CanonicalName: "fixture"}
	server := core.ServerEvidence{Host: "pty", ID: "server", Socket: "/test/private", PID: 9, StartTime: start}
	for _, tc := range []struct {
		name, runner, codex string
		recorded            uint64
		want                int
	}{
		{"its runner", " __headless codex", "codex app-server --listen stdio://", 18, 18},
		{"another program of ours", " talk __headless", "codex app-server --listen stdio://", 18, 0},
		{"another process is recorded", " __headless codex", "codex app-server --listen stdio://", 20, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := core.ProcessIncarnation{PID: tc.recorded, StartIdentity: start}
			owner := core.ProcessIncarnation{PID: 15, StartIdentity: start}
			binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: "pty_1", PanePID: 10,
				PaneIncarnation: new(start), Session: core.BindingSessionState{RuntimeState: "running", Runtime: &agent, LaunchOwner: &owner}}
			marker := binding.Marker(identity)
			probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
				ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker,
			}}}
			runner := codexHookProbeRunner(func(spec ports.ProcessSpec) (ports.Bounded, error) {
				line := strings.Join(spec.Args, " ")
				switch ours := strings.Contains(line+" ", "-p 18 "); {
				case spec.Args[0] == "-A":
					return ports.Bounded{Stdout: []byte(rows)}, nil
				case strings.Contains(line, "comm=") && ours:
					return ports.Bounded{Stdout: []byte("/fixture/" + flavor.Binary)}, nil
				case strings.Contains(line, "comm="):
					return ports.Bounded{Stdout: []byte("/fixture/codex")}, nil
				case strings.Contains(line, "args=") && ours:
					return ports.Bounded{Stdout: []byte("/fixture/" + flavor.Binary + tc.runner)}, nil
				case strings.Contains(line, "args="):
					return ports.Bounded{Stdout: []byte(tc.codex)}, nil
				}
				return ports.Bounded{Stdout: []byte("Sun Nov 29 10:30:00 2026 S")}, nil
			})
			got, err := (Observer{Process: runner}).ProveEmbeddedCodexHook(context.Background(), identity, binding, probe,
				Incarnation{PID: 15, Start: start}, 40)
			if err != nil || got.PID != tc.want {
				t.Fatalf("proof = %+v, %v, want PID %d", got, err, tc.want)
			}
		})
	}
}
