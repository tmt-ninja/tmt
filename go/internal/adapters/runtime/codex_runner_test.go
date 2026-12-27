//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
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
		{"unreadable runner arguments", "", "codex app-server --listen stdio://", 18, 0},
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
					if tc.runner == "" {
						return ports.Bounded{ExitCode: 1}, nil
					}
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

// The look upwards that keeps an agent from answering for the person.
func TestBelowAgentLooksAtEveryParent(t *testing.T) {
	failure := errors.New("no table")
	for _, tc := range []struct {
		name, rows string
		args       map[string]string
		readErr    error
		want       bool
		wantErr    bool
	}{
		{name: "a person's shell", rows: "40 30 tmt\n30 20 zsh\n20 10 tmux\n10 1 login"},
		{name: "a board in a person's shell", rows: "40 30 tmt\n30 20 tmt-ops\n20 10 zsh\n10 1 login"},
		{name: "Claude", rows: "40 30 tmt\n30 20 zsh\n20 10 /opt/bin/claude\n10 1 zsh", want: true},
		{name: "Codex far above", rows: "40 30 tmt\n30 20 zsh\n20 15 python3\n15 10 codex\n10 1 zsh", want: true},
		{name: "a headless runner", rows: "40 30 tmt\n30 20 sh\n20 10 " + flavor.Binary + "\n10 1 sh",
			args: map[string]string{"20": flavor.Binary + " __headless codex"}, want: true},
		{name: "our program without readable arguments", rows: "40 30 tmt\n30 20 sh\n20 10 " + flavor.Binary + "\n10 1 sh", wantErr: true},
		{name: "our program for a person", rows: "40 30 tmt\n30 20 sh\n20 10 " + flavor.Binary + "\n10 1 sh",
			args: map[string]string{"20": flavor.Binary + " ops"}},
		{name: "an agent from npm", rows: "40 30 tmt\n30 20 sh\n20 10 node\n10 1 sh",
			args: map[string]string{"20": "node --no-warnings /opt/lib/node_modules/@anthropic-ai/claude-code/cli.js -p"}, want: true},
		{name: "a linked script", rows: "40 30 tmt\n30 20 sh\n20 10 node\n10 1 sh",
			args: map[string]string{"20": "node /opt/bin/pi"}, want: true},
		{name: "another script", rows: "40 30 tmt\n30 20 sh\n20 10 node\n10 1 sh",
			args: map[string]string{"20": "node /home/codex/work/server.js claude"}},
		{name: "an agent behind an option's value", rows: "40 30 tmt\n30 20 sh\n20 10 node\n10 1 sh",
			args: map[string]string{"20": "node --require /opt/preload.js /opt/lib/node_modules/@earendil/pi-coding-agent/dist/cli.js"}, want: true},
		{name: "an agent behind a verb", rows: "40 30 tmt\n30 20 sh\n20 10 bun\n10 1 sh",
			args: map[string]string{"20": "bun run /opt/bin/pi"}, want: true},
		{name: "a script that cannot be read", rows: "40 30 tmt\n30 20 sh\n20 10 node\n10 1 sh", wantErr: true},
		{name: "no look", readErr: failure, wantErr: true},
		{name: "a parent is missing", rows: "40 30 tmt", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := codexHookProbeRunner(func(spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Args[0] == "-A" {
					return ports.Bounded{Stdout: []byte(tc.rows)}, tc.readErr
				}
				if args := tc.args[spec.Args[len(spec.Args)-1]]; args != "" {
					return ports.Bounded{Stdout: []byte(args)}, nil
				}
				return ports.Bounded{ExitCode: 1}, nil
			})
			below, err := (Observer{Process: runner}).BelowAgent(t.Context(), 40)
			if below != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("below = %t, %v", below, err)
			}
		})
	}
}

// Arguments are read as the program got them, word by word.
func TestBelowAgentReadsWholeWords(t *testing.T) {
	tree := paneTree(t)
	tree.names[20] = "/opt/bin/node"
	for script, want := range map[string]bool{"/Users/a b/node_modules/pi-coding-agent/dist/cli.js": true, "/Users/a b/server.js": false} {
		tree.argv[20] = []string{"node", "-r", "/Users/a b/preload.js", script}
		tree.argv[40] = []string{"tmt", "ops"}
		if below, err := (Observer{Process: tree}).BelowAgent(t.Context(), 50); below != want || err != nil {
			t.Errorf("%s: %t, %v", script, below, err)
		}
	}
}

// Stop, restart and the hooks ask for a member's main process. Without a
// screen that is the runner, seen from below it and from itself.
func TestTheRunnerIsTheMainProcess(t *testing.T) {
	ours := "/fixture/" + flavor.Binary
	rows := "10 1 sh\n18 10 " + ours + "\n20 18 codex\n40 20 " + flavor.Binary
	for _, tc := range []struct {
		name, args, provider, rows string
		caller, want               int
	}{
		{"its hook", " __headless codex", "codex", rows, 40, 18},
		{"itself", " __headless codex", "codex", rows, 18, 18},
		{"its hook, with Codex from npm", " __headless codex", "codex", strings.Replace(rows, "20 18 codex", "19 18 /opt/bin/node\n20 19 codex", 1), 40, 18},
		{"another program of ours above", " run codex", "codex", rows, 40, 20},
		{"another program of ours itself", " run codex", "codex", rows, 18, 0},
		{"another provider's hook", " __headless codex", "claude", rows, 40, 0},
		{"a runner below an agent", " __headless codex", "codex", strings.Replace(rows, "10 1 sh", "10 1 claude", 1), 18, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := codexHookProbeRunner(func(spec ports.ProcessSpec) (ports.Bounded, error) {
				line := strings.Join(spec.Args, " ")
				switch {
				case spec.Args[0] == "-A":
					return ports.Bounded{Stdout: []byte(tc.rows)}, nil
				case strings.Contains(line, "args="):
					return ports.Bounded{Stdout: []byte(ours + tc.args)}, nil
				}
				return ports.Bounded{Stdout: []byte("Sun Nov 29 10:30:00 2026 S")}, nil
			})
			got, err := (Observer{Process: runner}).MainInPane(t.Context(), tc.caller, 10, tc.provider)
			if err != nil || got.PID != tc.want {
				t.Fatalf("main = %+v, %v, want PID %d", got, err, tc.want)
			}
		})
	}
}
