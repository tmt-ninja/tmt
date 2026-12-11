//go:build darwin || linux

package runtime

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native drivers/pi/caller.rs classifies argv only after proving the executable.
func TestPiHookClassifiesIndependentAndRPCCommands(t *testing.T) {
	const command = "/fake with spaces/pi"
	for _, test := range []struct {
		args string
		want bool
	}{
		{command, true}, {"pi --mode tui", true}, {"pi --mode rpc", false},
		{"/elsewhere/pi --mode=rpc", false}, {"pi --prompt -- --mode rpc", true},
		{command + "x --mode tui", false}, {"other pi", false},
		{"pi-rpc", false}, {"pi --mode\u2003rpc", false},
	} {
		if got := independentPiCommand(command, test.args); got != test.want {
			t.Fatalf("Pi argv %q: independent = %t, want %t", test.args, got, test.want)
		}
	}
	if independentPiCommand("/fixture/not-pi", "pi") {
		t.Fatal("argv alone granted Pi authority")
	}
}

func TestPiHookRequiresExactBindingAndNamedLiveAncestor(t *testing.T) {
	const snapshot = "10 1 sh\n20 10 pi\n30 20 sh\n40 30 tmt-go"
	const live = "Sun Nov 29 10:30:00 2026 S"
	const start = "ps-v1:Sun Nov 29 10:30:00 2026"
	identity := core.Identity{ID: "identity", Name: "Fixture", CanonicalName: "fixture"}
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/fixture/private", PID: 9, StartTime: "server-start"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server,
		PaneID: "%1", PanePID: 10, PaneIncarnation: new("pane-start")}
	for _, test := range []struct {
		name, rows, args string
		moved, reused    bool
		markerChanged    bool
		owner            *Incarnation
		want             int
	}{
		{name: "independent", want: 20},
		{name: "managed exact owner", owner: &Incarnation{PID: 10, Start: start}, want: 20},
		{name: "managed forged owner start", owner: &Incarnation{PID: 10, Start: "wrong"}},
		{name: "managed sibling owner", owner: &Incarnation{PID: 99, Start: start}},
		{name: "managed runtime as owner", owner: &Incarnation{PID: 20, Start: start}},
		{name: "managed owner reused", owner: &Incarnation{PID: 10, Start: start}, reused: true},
		{name: "managed caller moved", owner: &Incarnation{PID: 10, Start: start}, moved: true},
		{name: "sibling", rows: strings.Replace(snapshot, "40 30", "40 10", 1)},
		{name: "generic descendant", rows: strings.Replace(snapshot, "20 10 pi", "20 10 node", 1)},
		{name: "nested provider", rows: strings.Replace(snapshot, "30 20 sh", "30 20 codex", 1)},
		{name: "RPC intermediary", rows: strings.Replace(snapshot, "30 20 sh", "30 20 pi-rpc", 1)},
		{name: "RPC mode", args: "/fixture/pi --mode rpc"},
		{name: "argv disagrees", args: "/fixture/fake"},
		{name: "caller moved", moved: true},
		{name: "PID reused", reused: true},
		{name: "binding changed", markerChanged: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			marker := binding.Marker(identity)
			if test.markerChanged {
				marker.BindingID = "other-binding"
			}
			probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
				ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker,
			}}}
			snapshots := 0
			observer := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
				if spec.Args[0] == "-A" {
					snapshots++
					rows := snapshot
					if test.rows != "" {
						rows = test.rows
					}
					if test.moved && snapshots == 2 {
						rows = strings.Replace(rows, "40 30", "40 10", 1)
					}
					return ports.Bounded{Stdout: []byte(rows)}
				}
				switch spec.Args[3] {
				case "comm=":
					return ports.Bounded{Stdout: []byte("/fixture/pi")}
				case "args=":
					args := test.args
					if args == "" {
						args = "/fixture/pi --mode tui"
					}
					return ports.Bounded{Stdout: []byte(args)}
				}
				value := live
				if test.reused && snapshots == 2 {
					value = "Sun Nov 29 10:31:00 2026 S"
				}
				return ports.Bounded{Stdout: []byte(value)}
			})}
			var got Incarnation
			var err error
			if test.owner == nil {
				got, err = observer.ProvePiHook(t.Context(), identity, binding, probe, 40)
			} else {
				got, err = observer.ProveManagedPiHook(t.Context(), identity, binding, probe, 40, *test.owner)
			}
			if err != nil || got.PID != test.want || test.want != 0 && got.Start != start {
				t.Fatalf("proof = %+v, %v, want PID %d", got, err, test.want)
			}
			if test.markerChanged && snapshots != 0 {
				t.Fatal("mismatching binding started a process probe")
			}
		})
	}
}

func TestObservePiIncumbentRequiresExactLiveness(t *testing.T) {
	const stamp = "Sun Nov 29 10:30:00 2026"
	previous := core.ProcessIncarnation{PID: 22, StartIdentity: "ps-v1:" + stamp}
	for _, test := range []struct {
		name string
		ps   ports.Bounded
		want ports.PiIncumbentEvidence
	}{
		{"exact alive", ports.Bounded{Stdout: []byte(stamp + " S")}, ports.PiIncumbentAlive},
		{"PID reused", ports.Bounded{Stdout: []byte("Sun Nov 29 10:31:00 2026 S")}, ports.PiIncumbentGone},
		{"zombie gone", ports.Bounded{Stdout: []byte(stamp + " Z")}, ports.PiIncumbentGone},
		{"suspended unproved", ports.Bounded{Stdout: []byte(stamp + " T")}, ports.PiIncumbentUnproved},
		{"truncated unproved", ports.Bounded{Stdout: []byte(stamp + " S"), Truncated: true}, ports.PiIncumbentUnproved},
		{"invalid output unproved", ports.Bounded{Stdout: []byte("partial observation")}, ports.PiIncumbentUnproved},
	} {
		t.Run(test.name, func(t *testing.T) {
			observer := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
				if spec.Args[0] != "-p" || spec.Args[1] != "22" {
					t.Fatalf("sampled different process: %v", spec.Args)
				}
				return test.ps
			})}
			if got := observer.ObservePiIncumbent(t.Context(), previous); got != test.want {
				t.Fatalf("incumbent evidence = %q, want %q", got, test.want)
			}
		})
	}
	if got := (Observer{}).ObservePiIncumbent(t.Context(), previous); got != ports.PiIncumbentUnproved {
		t.Fatalf("failed lookup supplied evidence: %q", got)
	}
}
