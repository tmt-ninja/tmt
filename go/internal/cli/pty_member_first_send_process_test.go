package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
)

// A fresh member on the built-in host sends before anyone has messaged it
// (#8038). Its talk, x and inbox name it like whoami does, so the first
// message carries its identity, and the reply its Digest holds reaches it
// on the next Digest flush while it is idle, not on a turn nobody starts.
func TestPTYFirstSend(t *testing.T) {
	// The built-in host's AF_UNIX names live under the state root: keep
	// the test path short enough for them (104 bytes on macOS).
	t.Setenv("TMPDIR", "/tmp")
	for _, provider := range []string{"agy", "claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				ptyMemberFirstSend(t, w, provider)
			})
		})
	}
}

func ptyMemberFirstSend(t *testing.T, w *cliProcessWorld, provider string) {
	scenario := w.providerScenario()
	owner := scenario.owner()
	// The built-in host keeps the member's terminal after its program ends.
	// Removing the identity closes it and awaits its supervisor, so nothing
	// still writes under the state root when the test removes it.
	t.Cleanup(func() {
		if len(w.rows("SELECT id FROM identities WHERE name = 'Sender' AND retired_at_ms IS NULL")) == 0 {
			return
		}
		removed := owner.run("rm", "--force", "--json", "Sender")
		if removed.ExitCode != 0 {
			t.Errorf("rm Sender: %d %s %s", removed.ExitCode, removed.Stdout, removed.Stderr)
		}
		if sockets, _ := filepath.Glob(filepath.Join(w.root, "pty", "*.sock")); len(sockets) != 0 {
			t.Errorf("built-in terminals left open: %v", sockets)
		}
	})
	recipient := field(owner.jsonCommand("identity", "create", "Recv"), "identity.id").(string)
	lead := field(owner.jsonCommand("identity", "create", "Owner"), "identity.id").(string)
	digest := func(id string) {
		t.Helper()
		reply := owner.api("digest.policy.set", map[string]any{"identityId": id, "ownerIdentityId": lead, "setterIdentityId": lead,
			"expectedRevision": 0, "untilMs": time.Now().Add(10 * time.Minute).UnixMilli()}, "")
		if reply.status != 0 {
			t.Fatalf("digest policy for %s: %d %v", id, reply.status, reply.body)
		}
	}
	// Only agy's fixture hooks prove the turn and its idle end here.
	agy := provider == "agy"
	const session = "55555555-5555-4555-8555-555555555555"
	hook := func(input map[string]any) map[string]any {
		input["conversationId"] = session
		return map[string]any{"args": []string{"__hook", "agy"}, "input": input}
	}
	launched := filepath.Join(w.sandbox, "launched")
	replied := filepath.Join(w.sandbox, "replied")
	idle := filepath.Join(w.sandbox, "idle")
	steps := []map[string]any{{"args": []string{"whoami", "--json"}, "checkpoint": launched}}
	if agy {
		steps = append(steps, hook(map[string]any{"hookEventName": "PreInvocation", "invocationNum": 1, "lastUserInput": "initial prompt"}))
	}
	steps = append(steps,
		map[string]any{"args": []string{"inbox", "--json"}},
		map[string]any{"args": []string{"talk", "Recv", "first message", "--detach", "--json"}},
		map[string]any{"args": []string{"x", "--json"}, "checkpoint": replied},
	)
	if agy {
		steps = append(steps,
			scenario.flushStep(hook(map[string]any{"hookEventName": "Stop", "terminationReason": "NO_TOOL_CALL",
				"executionNum": 1, "fullyIdle": true, "finalModelOutput": "done"})),
			map[string]any{"args": []string{"whoami", "--json"}, "checkpoint": idle},
		)
	}
	path, report := scenario.writeScenario("pty-first-send-"+provider, steps)
	var sender, request string
	checkpoints := map[string]func(){
		launched: func() {
			sender = field(owner.jsonCommand("identity", "show", "Sender"), "identity.id").(string)
			digest(sender)
			digest(recipient)
		},
		replied: func() {
			rows := w.rows("SELECT request_id, originator_identity_id FROM request_attempts")
			if len(rows) != 1 || rows[0]["originator_identity_id"] != sender {
				t.Fatalf("first message from the built-in member is not its own: %v", rows)
			}
			request = rows[0]["request_id"].(string)
			// The recipient's Digest holds it as the member's message.
			if held := w.rows("SELECT identity_id, source FROM focus_items WHERE request_id = " + sqlText(request)); len(held) != 1 ||
				held[0]["identity_id"] != recipient || held[0]["source"] != "incoming" {
				t.Fatalf("recipient Digest = %v", held)
			}
			shown := owner.jsonCommand("x", "show", request, "--incoming", "--identity", recipient)
			answered := owner.run("reply", request, "--receipt", field(shown, "exchange.reply.receipt").(string), "--message", "the answer", "--json")
			if answered.ExitCode != 0 {
				t.Fatalf("reply: %d %s %s", answered.ExitCode, answered.Stdout, answered.Stderr)
			}
		},
		idle: func() {
			if held := w.rows("SELECT source FROM focus_items WHERE identity_id = " + sqlText(sender)); len(held) != 1 || held[0]["source"] != "result" {
				t.Fatalf("sender Digest before flush = %v", held)
			}
			if due := owner.api("digest.checklist.dueNow", map[string]any{"identityId": sender}, ""); due.status != 0 || due.body["heldCount"] != float64(1) {
				t.Fatalf("dueNow %d %v", due.status, due.body)
			}
			flushed := owner.api("digest.checklist.flush", map[string]any{"identityId": sender}, "")
			if flushed.status != 0 || flushed.body["state"] != "delivered" {
				t.Fatalf("idle built-in member's Digest flush = %d %v", flushed.status, flushed.body)
			}
			bound := w.rows("SELECT pane_id FROM bindings WHERE identity_id = " + sqlText(sender))
			if len(bound) != 1 {
				t.Fatalf("member binding = %v", bound)
			}
			pane := bound[0]["pane_id"].(string)
			socket := filepath.Join(w.root, "pty", pane+".sock")
			deadline := time.Now().Add(5 * time.Second)
			for {
				screen, err := pty.CapturePane(context.Background(), socket, pane, 0)
				if err == nil && strings.Contains(screen, "the answer") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("delivered checklist is not on the member's screen: %v\n%s", err, screen)
				}
				time.Sleep(50 * time.Millisecond)
			}
		},
	}
	if !agy {
		delete(checkpoints, idle)
	}
	// A built-in host on a machine without tmux: no tmux locator reaches it.
	results := scenario.launch(filepath.Join(w.sandbox, "home"), report, checkpoints, "/usr/bin/env", "-u", "TMUX", "-u", "TMUX_PANE",
		w.executable, "run", "--host", "pty", "--no-channel", "-s", "Sender", scenario.runtime[provider], w.executable, path, report)
	requireCleanResults(t, results, len(steps))
	var who struct {
		Bound bool   `json:"bound"`
		ID    string `json:"id"`
		Pane  string `json:"pane"`
	}
	if err := json.Unmarshal([]byte(results[0].Stdout), &who); err != nil || !who.Bound || who.ID != sender || !strings.HasPrefix(who.Pane, "pty_") {
		t.Fatalf("whoami %q: %v", results[0].Stdout, err)
	}
	// inbox and x, like talk, name the member rather than refusing it.
	for _, result := range results[1:] {
		if strings.HasPrefix(result.Stdout, `{"identity":`) && !strings.Contains(result.Stdout, `"id":"`+sender+`"`) {
			t.Fatalf("command did not name the member: %s", result.Stdout)
		}
	}
}
