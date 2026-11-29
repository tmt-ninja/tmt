//go:build darwin || linux

package runtime

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const codexHookSnapshot = "10 1 10 20 sh\n15 10 20 20 tmt-go\n20 15 20 20 codex\n30 20 20 20 sh\n40 30 20 20 tmt-go\n50 15 20 20 tmt-go"

func TestEmbeddedCodexHookRequiresExactOwnerAndForeground(t *testing.T) {
	const snapshot = codexHookSnapshot
	for _, test := range []struct {
		name, rows  string
		caller, own int
		want        int
	}{
		{"owned", snapshot, 40, 15, 20},
		{"sibling callback", snapshot, 50, 15, 0},
		{"wrong owner", snapshot, 40, 50, 0},
		{"callback is not a separate process", snapshot, 20, 15, 0},
		{"owner cannot be the provider", snapshot, 40, 20, 0},
		{"nested provider", strings.Replace(snapshot, "30 20 20 20 sh", "30 20 20 20 codex", 1), 40, 15, 0},
		{"background provider", strings.Replace(snapshot, "20 15 20 20 codex", "20 15 21 20 codex", 1), 40, 15, 0},
		{"shared server outside pane", strings.Replace(snapshot, "20 15 20 20 codex", "20 1 20 0 codex", 1), 40, 15, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := embeddedCodexHookPID(parseProcessRows([]byte(test.rows), true), test.caller, 10, test.own); got != test.want {
				t.Fatalf("provider PID = %d, want %d", got, test.want)
			}
		})
	}
}

func TestEmbeddedCodexHookRechecksIncarnationsAndPlacement(t *testing.T) {
	const start = "ps-v1:Sun Nov 29 10:30:00 2026"
	const live = "Sun Nov 29 10:30:00 2026 S"
	identity := core.Identity{ID: "identity", Name: "Fixture", CanonicalName: "fixture"}
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/test/private", PID: 9, StartTime: "1700000000"}
	runtime := core.ProcessIncarnation{PID: 20, StartIdentity: start}
	owner := core.ProcessIncarnation{PID: 15, StartIdentity: start}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: "%1", PanePID: 10,
		PaneIncarnation: new(start), Session: core.BindingSessionState{RuntimeState: "running", Runtime: &runtime, LaunchOwner: &owner}}
	marker := binding.Marker(identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker,
	}}}
	for _, test := range []struct {
		name     string
		pidReuse string
		move     bool
		args     string
		wantErr  bool
		want     int
	}{
		{name: "owned", want: 20},
		{name: "runtime PID reused", pidReuse: "20"},
		{name: "launcher PID reused", pidReuse: "15"},
		{name: "hook moved after proof", move: true},
		{name: "shared app-server", args: "/fixture/codex --profile example app-server"},
		{name: "argv contradicts executable", args: "/fixture/other", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshots := 0
			observer := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
				if spec.Args[0] == "-A" {
					snapshots++
					selected := codexHookSnapshot
					if test.move && snapshots == 2 {
						selected = strings.Replace(selected, "40 30 20 20", "40 50 20 20", 1)
					}
					return ports.Bounded{Stdout: []byte(selected)}
				}
				switch spec.Args[3] {
				case "comm=":
					return ports.Bounded{Stdout: []byte("/fixture/codex")}
				case "args=":
					args := test.args
					if args == "" {
						args = "/fixture/codex --no-daemon"
					}
					return ports.Bounded{Stdout: []byte(args)}
				}
				if spec.Args[1] == test.pidReuse {
					return ports.Bounded{Stdout: []byte("Sun Nov 29 10:31:00 2026 S")}
				}
				return ports.Bounded{Stdout: []byte(live)}
			})}
			got, err := observer.ProveEmbeddedCodexHook(t.Context(), identity, binding, probe, Incarnation{PID: 15, Start: start}, 40)
			if (err != nil) != test.wantErr || got.PID != test.want {
				t.Fatalf("proof = %+v, %v, want PID %d", got, err, test.want)
			}
		})
	}
}
