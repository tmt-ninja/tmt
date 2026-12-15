//go:build darwin || linux

package cli

import (
	"fmt"
	"strings"
	"testing"
)

const unboundPaneCount = 200

// invocationArgs is the argv part of one traced "<command>\t<argv>" line.
func invocationArgs(line string) string {
	_, args, found := strings.Cut(line, "\t")
	if !found {
		return line
	}
	return args
}

// Ported: scoped identity operations in a large tmux session
// (large-session.e2e): keeps fresh binding, routing, conflicts, and
// inspection cost scoped to selected panes.
func TestLargeSessionProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, agent, base := w.agentWorld(nil)
		server, pane := agent.server, agent.pane
		traced, trace := traceTmux(t, caller)
		unbound := map[string]any{"code": 0, "doc": map[string]any{"bound": false, "pane": pane, "interfaceKind": "container", "sessionState": "unknown"}}
		whoami := func(label string) {
			t.Helper()
			code, doc := w.humanWhoami(traced)
			requireJSONEqual(t, label, map[string]any{"code": code, "doc": doc}, unbound)
		}
		// Initialize server and storage through the public CLI first.
		whoami("initial whoami")
		trace.clear()
		whoami("small whoami")
		small := trace.invocations()
		smallReads := trace.count("show-options")
		if trace.count("list-panes") == 0 || smallReads == 0 {
			t.Fatalf("small whoami reads %q", small)
		}
		idle := make([]string, 0, unboundPaneCount)
		for index := range unboundPaneCount {
			idle = append(idle, strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
				"-n", fmt.Sprintf("idle-%03d", index), "-c", w.sandbox, "/bin/sleep", "300")))
		}
		for _, idlePane := range idle {
			if w.paneMarker(server, idlePane) != "" {
				t.Fatalf("idle pane %s has metadata", idlePane)
			}
		}
		trace.clear()
		whoami("large whoami")
		// Subprocess counts are the deterministic gate for the former
		// O(panes) fallback.
		if large := trace.invocations(); trace.count("list-panes") == 0 || len(large) != len(small) || trace.count("show-options") != smallReads {
			t.Fatalf("large whoami %d calls %q, small %d", len(large), large, len(small))
		}

		opaque := map[string]any{"version": float64(1), "unrelated": "preserve-me", "nested": map[string]any{"owner": "fixture", "enabled": true}}
		server.Run("set-option", "-p", "-t", pane, w.agentOption(), `{"version":1,"unrelated":"preserve-me","nested":{"owner":"fixture","enabled":true}}`)
		// The first binding after the large session exists: the cold
		// explicit-target publication, with no metadata in idle panes.
		trace.clear()
		named := traced.jsonCommand("add", pane, "LargeSession")
		id := w.identityIDNamed("LargeSession")
		requireJSONEqual(t, "add", named, map[string]any{"bound": true, "session": map[string]any{"unbound": nil},
			"id": id, "name": "LargeSession", "pane": pane, "lifetime": "temporary"})
		workspaceOption := strings.TrimSuffix(w.agentOption(), "agent") + "workspace-command"
		var topology, binding []string
		for _, line := range trace.invocations() {
			if name, _, _ := strings.Cut(line, "\t"); name != "list-panes" {
				continue
			}
			args := invocationArgs(line)
			if strings.Contains(args, "#{window_visible_layout}") && strings.Contains(args, workspaceOption) {
				topology = append(topology, args)
			} else {
				binding = append(binding, args)
			}
		}
		// Snapshot capture reads the whole remembered layout once; binding
		// evidence still selects only its panes.
		if len(topology) != 1 || !strings.Contains(topology[0], " -a ") || len(binding) == 0 {
			t.Fatalf("topology %q binding %q", topology, binding)
		}
		for _, args := range binding {
			if !strings.Contains(args, " -f ") {
				t.Fatalf("unfiltered binding read %q", args)
			}
		}
		marker := jsonValue(t, []byte(w.paneMarker(server, pane))).(map[string]any)
		requireSubset(t, marker, map[string]any{"globalIdentity.name": "LargeSession", "globalIdentity.canonicalName": "largesession"})
		for key, value := range opaque {
			requireJSONEqual(t, "opaque "+key, marker[key], value)
		}
		requireJSONEqual(t, "this", traced.jsonCommand("this", "LargeSession"), named)

		// Caller discovery from a real descendant of a tmux pane.
		real := w.realCLIPane(base, server, "t", nil, "name", "DescendantAlias", "--json")
		code, doc, stderr := real.run()
		requireJSONEqual(t, "descendant", map[string]any{"code": code, "doc": doc, "stderr": stderr}, map[string]any{"code": 0, "stderr": "",
			"doc": map[string]any{"bound": true, "session": map[string]any{"unbound": nil}, "id": w.identityIDNamed("DescendantAlias"),
				"name": "DescendantAlias", "pane": real.pane, "lifetime": "temporary"}})

		code, doc = w.humanWhoami(traced)
		requireJSONEqual(t, "bound whoami", map[string]any{"code": code, "doc": doc}, boundWhoami(id, "LargeSession", pane, "temporary"))
		for _, target := range []string{"LargeSession", pane} {
			requireSubset(t, traced.jsonCommand("check", target, "--lines=20"), map[string]any{"target": target, "pane": pane,
				"identity.name": "LargeSession", "identity.canonicalName": "largesession", "lines": float64(20)})
		}
		for target, message := range map[string]string{"LargeSession": "named large-session request", pane: "direct large-session request"} {
			talk := traced.jsonCommand("talk", target, message, "--no-preamble", "--timeout", "10")
			if talk["status"] != "completed" || talk["response"] != "mock-agent response: "+message {
				t.Fatalf("talk %s %v", target, talk)
			}
			agent.waitEvent("submitted", talk["requestId"].(string))
			if body := agent.file(talk["requestId"].(string) + ".body"); body != "mock-agent response: "+message {
				t.Fatalf("body %q", body)
			}
		}

		before := w.durableIdentityState()
		metadata := w.paneMarker(server, pane)
		if message := traced.preflightError(5, "PANE_ALREADY_BOUND", "add", pane, "ConflictingName"); message != "Pane is already bound to another name." {
			t.Fatalf("conflict message %q", message)
		}
		if w.paneMarker(server, pane) != metadata {
			t.Fatal("conflict changed the marker")
		}
		after := w.durableIdentityState()
		requireJSONEqual(t, "bindings", after["bindings"], before["bindings"])
		requireJSONEqual(t, "profiles", after["profiles"], before["profiles"])
		for _, idlePane := range idle {
			if w.paneMarker(server, idlePane) != "" {
				t.Fatalf("idle pane %s gained metadata", idlePane)
			}
		}
	})
}
