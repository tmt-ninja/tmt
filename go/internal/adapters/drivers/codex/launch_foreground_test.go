package codex

import (
	"context"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type foregroundFixture func(ports.ProcessSpec) ports.Bounded

func (f foregroundFixture) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(spec), nil
}

func TestNpmForegroundRechecksExactLauncherAndUniqueImmediateChild(t *testing.T) {
	executable, script, _ := npmShimFixture(t)
	shim, err := InspectNpmLauncher(ports.ProcessSpec{Path: executable})
	if err != nil || shim == nil {
		t.Fatalf("inspected npm launcher = %+v, %v", shim, err)
	}
	const start = "ps-v1:Sat Jan 1 00:00:00 2000"
	const topology = "10 1 10 30 sh\n15 10 30 30 sh\n20 15 30 30 tmt\n30 20 30 30 node\n40 30 30 30 codex\n"
	owner := core.ProcessIncarnation{PID: 20, StartIdentity: start}
	launcher := core.ProcessIncarnation{PID: 30, StartIdentity: start}
	identity := core.Identity{ID: "identity", Name: "fixture", CanonicalName: "fixture"}
	binding := core.Binding{
		ID: "binding", IdentityID: identity.ID, PaneID: "%3", PanePID: 10, PaneIncarnation: new(start),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private-fixture/socket", ID: "server", PID: 9, StartTime: "1"},
		Session: core.BindingSessionState{RuntimeState: "unknown"},
	}
	marker := binding.Marker(identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}
	for _, tc := range []struct {
		name          string
		newChild      bool
		changedScript bool
		commandPath   string
		argv0         string
		reusedPID     string
		want          int
		// refused is the native #7359 refusal step, when the evidence can
		// never become the selected launcher (launch_process.rs tests
		// unproved_interpreter_refuses_without_reobserving and
		// straddled_exec_refuses_a_changed_incarnation_or_wrong_shim).
		refused string
	}{
		{name: "exact", commandPath: "node", want: 40},
		{name: "absolute node path exceeds Darwin comm column width", commandPath: "/private/fixture/long-installation/bin/node", want: 40},
		{name: "forged node argv with a different executable", commandPath: "/private/fixture/different/bin/sh", argv0: "node", refused: "comm_mismatch"},
		{name: "second child appears", newChild: true},
		{name: "launcher argv changes", changedScript: true, refused: "node_argv_recheck"},
		{name: "intermediate PID is recycled", reusedPID: "15"},
		{name: "owner PID is recycled", reusedPID: "20"},
		{name: "provider PID is recycled", reusedPID: "40"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tables, argv, reused := 0, 0, 0
			command := tc.commandPath
			if command == "" {
				command = "node"
			}
			observer := runtime.Observer{Process: foregroundFixture(func(spec ports.ProcessSpec) ports.Bounded {
				if spec.Args[0] == "-A" {
					tables++
					output := topology
					if tc.newChild && tables == 2 {
						output += "41 30 30 30 codex\n"
					}
					return ports.Bounded{Stdout: []byte(output)}
				}
				switch spec.Args[len(spec.Args)-1] {
				case "comm=":
					return ports.Bounded{Stdout: []byte(command + "\n")}
				case "args=":
					argv++
					path := script
					if tc.changedScript && argv == 2 {
						path = "/foreign/codex.js"
					}
					argv0 := tc.argv0
					if argv0 == "" {
						argv0 = command
					}
					return ports.Bounded{Stdout: []byte(argv0 + " " + path + "\n")}
				}
				if spec.Args[1] == tc.reusedPID {
					reused++
					if reused > 1 {
						return ports.Bounded{Stdout: []byte("Sun Jan 2 00:00:00 2000 S\n")}
					}
				}
				return ports.Bounded{Stdout: []byte("Sat Jan 1 00:00:00 2000 S\n")}
			})}
			got, err := shim.ProveForeground(t.Context(), observer, identity, binding, probe, owner, launcher)
			var refusal *NpmForegroundRefusal
			if tc.refused != "" {
				if !errors.As(err, &refusal) || refusal.Step != tc.refused || got.Incarnation.PID != 0 {
					t.Fatalf("foreground = %+v, error = %v; want refusal at %s", got, err, tc.refused)
				}
				return
			}
			if err != nil || got.Incarnation.PID != tc.want {
				t.Fatalf("foreground = %+v, error = %v", got, err)
			}
		})
	}
}
