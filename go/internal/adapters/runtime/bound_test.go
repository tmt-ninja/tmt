//go:build darwin || linux

package runtime

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestForegroundProviderRequiresExactMainPlacement(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows string
		want string
	}{
		{"claude", "10 1 10 20 sh\n20 10 20 20 /bin/claude", "claude"},
		{"codex", "10 1 10 20 sh\n20 10 20 20 /bin/codex", "codex"},
		{"gemini", "10 1 10 20 sh\n20 10 20 20 /bin/gemini", "gemini"},
		{"pi", "10 1 10 20 sh\n20 10 20 20 /bin/pi", "pi"},
		{"agy", "10 1 10 20 sh\n20 10 20 20 /bin/agy", "agy"},
		{"nested pi", "10 1 10 20 claude\n20 10 20 20 /bin/pi", ""},
		{"generic wrapper", "10 1 10 20 sh\n20 10 20 20 /bin/node", ""},
		{"background", "10 1 10 10 sh\n20 10 20 10 /bin/claude", ""},
		{"no tty", "10 1 10 0 sh\n20 10 20 0 /bin/claude", ""},
		{"different tty group", "10 1 10 40 sh\n20 10 20 20 /bin/claude", ""},
		{"nested", "10 1 10 20 codex\n20 10 20 20 /bin/claude", ""},
		{"nested gemini", "10 1 10 20 gemini\n20 10 20 20 /bin/codex", ""},
		{"unrelated pane", "10 1 10 20 sh\n20 5 20 20 /bin/claude\n5 1 5 20 sh", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := parseProcessRows([]byte(tc.rows), true)
			if got := foregroundProvider(rows, 20, 10); got != tc.want {
				t.Fatalf("provider = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBoundLaunchChildRequiresExactOwnerAndForeground(t *testing.T) {
	const start = "ps-v1:Sun Nov 29 10:30:00 2026"
	const live = "Sun Nov 29 10:30:00 2026 S"
	const rows = "10 1 10 20 sh\n15 10 20 20 tmt\n20 15 20 20 node"
	identity := core.Identity{ID: "identity", Name: "Fixture", CanonicalName: "fixture"}
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/test/private", PID: 9, StartTime: "1700000000"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: "%1", PanePID: 10,
		PaneIncarnation: new(start), Session: core.BindingSessionState{RuntimeState: "running",
			Runtime:     &core.ProcessIncarnation{PID: 20, StartIdentity: start},
			LaunchOwner: &core.ProcessIncarnation{PID: 15, StartIdentity: start}}}
	marker := binding.Marker(identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker,
	}}}
	for _, tc := range []struct {
		name, rows, reused string
		want               bool
	}{
		{"direct interpreter", rows, "", true},
		{"unrelated child", strings.Replace(rows, "20 15", "20 10", 1), "", false},
		{"wrong pane", strings.Replace(rows, "15 10", "15 5", 1), "", false},
		{"background", strings.Replace(rows, "20 15 20 20", "20 15 20 21", 1), "", false},
		{"reused child", rows, "20", false},
		{"reused owner", rows, "15", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observer := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
				if spec.Args[0] == "-A" {
					return ports.Bounded{Stdout: []byte(tc.rows)}
				}
				if spec.Args[1] == tc.reused {
					return ports.Bounded{Stdout: []byte("Sun Nov 29 10:31:00 2026 S")}
				}
				return ports.Bounded{Stdout: []byte(live)}
			})}
			got, err := observer.ProveBoundLaunchChild(t.Context(), identity, binding, probe)
			if err != nil || got != tc.want {
				t.Fatalf("foreground proof = %v (%v), want %v", got, err, tc.want)
			}
		})
	}
}

// A2. Native process/runtime.rs binding_runtime (:253-297) observes the
// recorded runtime key: a provider whose session ended (stored Ended, or
// Unknown after an Ended transition) but whose process is alive inside the
// pane still runs, and host/driver.rs send (:295-319) delivers to it. A
// stored Unknown without that end, or a gone launch owner, stays refused.
func TestBoundMainAdmitsALiveProviderAfterItsSessionEnded(t *testing.T) {
	const start = "ps-v1:Sun Nov 29 10:30:00 2026"
	const live = "Sun Nov 29 10:30:00 2026 S"
	const rows = "10 1 10 20 sh\n15 10 15 20 tmt\n20 10 20 20 /bin/codex"
	identity := core.Identity{ID: "identity", Name: "Fixture", CanonicalName: "fixture"}
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/test/private", PID: 9, StartTime: "1700000000"}
	ended, started := string(core.LaunchTransitionEnded), string(core.LaunchTransitionStarted)
	for _, tc := range []struct {
		name, state string
		last        *string
		ownerGone   bool
		want        string
	}{
		{"running", "running", &started, false, "codex"},
		{"unknown after an end", "unknown", &ended, false, "codex"},
		{"ended", "ended", &ended, false, "codex"},
		{"unknown without an end", "unknown", &started, false, ""},
		{"unknown, no transition", "unknown", nil, false, ""},
		{"ended with a gone launch owner", "ended", &ended, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: "%1", PanePID: 10,
				PaneIncarnation: new(start), Session: core.BindingSessionState{RuntimeState: tc.state, LastTransition: tc.last,
					Runtime:     &core.ProcessIncarnation{PID: 20, StartIdentity: start},
					LaunchOwner: &core.ProcessIncarnation{PID: 15, StartIdentity: start}}}
			marker := binding.Marker(identity)
			probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
				ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker,
			}}}
			observer := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
				if spec.Args[0] == "-A" {
					return ports.Bounded{Stdout: []byte(rows)}
				}
				if tc.ownerGone && spec.Args[1] == "15" {
					return ports.Bounded{Stdout: []byte("Sun Nov 29 10:31:00 2026 S")}
				}
				return ports.Bounded{Stdout: []byte(live)}
			})}
			got, err := observer.ProveBoundMain(t.Context(), identity, binding, probe)
			if err != nil || got.Name != tc.want {
				t.Fatalf("bound main = %+v (%v), want %q", got, err, tc.want)
			}
		})
	}
}
