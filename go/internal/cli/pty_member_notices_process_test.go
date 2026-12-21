package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
)

// A member on the built-in host, with no Digest of its own, gets the notice
// of a reply to its message typed into its terminal, as a tmux member does.
// While it is idle, Digest's wake step and idle claim reach it through the
// same host (#8038).
func TestPTYMemberNotices(t *testing.T) {
	// The built-in host's AF_UNIX names live under the state root: keep
	// the test path short enough for them (104 bytes on macOS).
	t.Setenv("TMPDIR", "/tmp")
	// Only agy's fixture hooks prove the turn and its idle end here. The
	// idle claim and the wake each admit the one summary, so each has a run.
	for _, c := range []struct{ name, provider, idle string }{
		{"claim", "agy", "claim"}, {"wake", "agy", "wake"}, {"claude", "claude", ""}, {"codex", "codex", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				ptyMemberNotices(t, w, c.provider, c.idle)
			})
		})
	}
}

func ptyMemberNotices(t *testing.T, w *cliProcessWorld, provider, idleStep string) {
	scenario := w.providerScenario()
	owner := scenario.owner()
	recipient := field(owner.jsonCommand("identity", "create", "Recv"), "identity.id").(string)
	lead := field(owner.jsonCommand("identity", "create", "Owner"), "identity.id").(string)
	agy := provider == "agy"
	const session = "66666666-6666-4666-8666-666666666666"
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
	// A checkpoint stops its step before it runs.
	steps = append(steps,
		map[string]any{"args": []string{"talk", "Recv", "first message", "--detach", "--json"}},
		map[string]any{"args": []string{"whoami", "--json"}, "checkpoint": replied},
	)
	if agy {
		steps = append(steps,
			scenario.flushStep(hook(map[string]any{"hookEventName": "Stop", "terminationReason": "NO_TOOL_CALL",
				"executionNum": 1, "fullyIdle": true, "finalModelOutput": "done"})),
			map[string]any{"args": []string{"whoami", "--json"}, "checkpoint": idle},
		)
	}
	path, report := scenario.writeScenario("pty-notices-"+provider+idleStep, steps)
	retirePTYSender(t, w, owner, report, launched, replied, idle)
	var sender string
	checkpoints := map[string]func(){
		launched: func() {
			sender = field(owner.jsonCommand("identity", "show", "Sender"), "identity.id").(string)
		},
		replied: func() {
			rows := w.rows("SELECT request_id FROM request_attempts WHERE originator_identity_id = " + sqlText(sender))
			if len(rows) != 1 {
				t.Fatalf("member's message = %v", rows)
			}
			request := rows[0]["request_id"].(string)
			shown := owner.jsonCommand("x", "show", request, "--incoming", "--identity", recipient)
			answered := owner.run("reply", request, "--receipt", field(shown, "exchange.reply.receipt").(string), "--message", "the answer", "--json")
			if answered.ExitCode != 0 {
				t.Fatalf("reply: %d %s %s", answered.ExitCode, answered.Stdout, answered.Stderr)
			}
			if state := w.rows("SELECT reply_state FROM request_notifications WHERE request_id = " + sqlText(request)); len(state) != 1 ||
				state[0]["reply_state"] != "sent" {
				t.Fatalf("reply notice to the built-in member = %v; reply said %s", state, answered.Stdout)
			}
			ptyMemberScreenShows(t, w, sender, "the answer")
		},
		idle: func() {
			// Sender's Digest holds what a hold plan keeps from it, and its
			// wake is released when the plan ends.
			if set := owner.api("digest.policy.set", map[string]any{"identityId": sender, "ownerIdentityId": lead, "setterIdentityId": lead,
				"expectedRevision": 0, "untilMs": time.Now().Add(10 * time.Minute).UnixMilli()}, ""); set.status != 0 {
				t.Fatalf("Digest policy for Sender: %d %v", set.status, set.body)
			}
			// The Digest tick publishes receiving settings before any plan.
			if sync := owner.api("digest.receiving.sync", map[string]any{"expectedRevision": 0, "enabled": true,
				"defaultReceiving": map[string]any{"mode": "direct"}, "members": []any{}}, ""); sync.status != 0 {
				t.Fatalf("receiving settings: %d %v", sync.status, sync.body)
			}
			write := func(mutation map[string]any) {
				t.Helper()
				preview := owner.api("orchestration.write", map[string]any{"phase": "preview", "mutation": mutation}, "")
				if preview.status != 0 {
					t.Fatalf("preview %v: %d %v", mutation["kind"], preview.status, preview.body)
				}
				if applied := owner.api("orchestration.write", map[string]any{"phase": "apply", "mutation": preview.body["mutation"],
					"expectedConfigurationRevision": preview.body["configurationRevision"], "previewAtMs": preview.body["previewAtMs"],
					"previewDigest": preview.body["previewDigest"], "consent": true}, ""); applied.status != 0 {
					t.Fatalf("apply %v: %d %v", mutation["kind"], applied.status, applied.body)
				}
			}
			write(map[string]any{"kind": "plan.add", "candidate": map[string]any{
				"id": "00000000-0000-4000-8000-000000000020", "name": "Hold", "revision": 1, "priority": 1, "enabled": true,
				"targets": []map[string]any{{"kind": "all"}}, "schedule": map[string]any{"kind": "always"},
				"fields": map[string]any{"receiving": map[string]any{"mode": "hold"}},
			}})
			// A request to agy needs its turn-end hook: the owner's private
			// HOME records it as setup would.
			hooks := filepath.Join(owner.env["HOME"], ".gemini", "config")
			observer := `{"tmt":{"Stop":[{"type":"command","command":"'` + w.executable + `' __hook agy","timeout":3}]}}`
			if err := os.MkdirAll(hooks, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(hooks, "hooks.json"), []byte(observer), 0600); err != nil {
				t.Fatal(err)
			}
			if sent := owner.run("talk", "Sender", "held for the idle member", "--detach", "--json"); sent.ExitCode != 0 {
				t.Fatalf("talk Sender: %d %s %s", sent.ExitCode, sent.Stdout, sent.Stderr)
			}
			if held := w.rows("SELECT source FROM focus_items WHERE identity_id = " + sqlText(sender)); len(held) != 1 || held[0]["source"] != "incoming" {
				t.Fatalf("Sender Digest = %v", held)
			}
			write(map[string]any{"kind": "plan.rm", "plan": "Hold"})
			if idleStep == "claim" {
				claimed := owner.api("digest.checklist.claim", map[string]any{"identityId": sender, "opportunity": "idle"}, "")
				text, _ := claimed.body["text"].(string)
				if claimed.status != 0 || claimed.body["claimed"] != true || !strings.HasPrefix(text, "you have 1 messages, 0 urgent: ") {
					t.Fatalf("idle claim for the built-in member = %d %v", claimed.status, claimed.body)
				}
				return
			}
			woke := owner.api("digest.wake.step", map[string]any{"budgetMs": 2000, "limit": 8}, "")
			if woke.status != 0 || woke.body["state"] != "delivered" || woke.body["identityId"] != sender {
				t.Fatalf("wake of the idle built-in member = %d %v", woke.status, woke.body)
			}
			ptyMemberScreenShows(t, w, sender, "you have 1 messages, 0 urgent")
		},
	}
	if !agy {
		delete(checkpoints, idle)
	}
	// A built-in host on a machine without tmux: no tmux locator reaches it.
	results := scenario.launch(filepath.Join(w.sandbox, "home"), report, checkpoints, "/usr/bin/env", "-u", "TMUX", "-u", "TMUX_PANE",
		w.executable, "run", "--host", "pty", "--no-channel", "-s", "Sender", scenario.runtime[provider], w.executable, path, report)
	requireCleanResults(t, results, len(steps))
}

// retirePTYSender closes the built-in member's kept terminal at cleanup:
// removing the identity awaits its supervisor, so nothing still writes
// under the state root when the test removes it. A run that failed at a
// checkpoint is first let through its remaining steps, bounded, so its
// agent ends and may be removed.
func retirePTYSender(t *testing.T, w *cliProcessWorld, owner *cliProcessWorld, report string, checkpoints ...string) {
	t.Cleanup(func() {
		if len(w.rows("SELECT id FROM identities WHERE name = 'Sender' AND retired_at_ms IS NULL")) == 0 {
			return
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			if _, err := os.Stat(report); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("scenario %s did not finish", report)
				break
			}
			for _, path := range checkpoints {
				if state, err := os.ReadFile(path); err == nil && string(state) == "ready" {
					if err := os.WriteFile(path, []byte("continue"), 0600); err != nil {
						t.Error(err)
					}
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		removed := owner.run("rm", "--force", "--json", "Sender")
		if removed.ExitCode != 0 {
			t.Errorf("rm Sender: %d %s %s", removed.ExitCode, removed.Stdout, removed.Stderr)
		}
		if sockets, _ := filepath.Glob(filepath.Join(w.root, "pty", "*.sock")); len(sockets) != 0 {
			t.Errorf("built-in terminals left open: %v", sockets)
		}
	})
}

// ptyMemberScreenShows waits, bounded, until the member's built-in terminal
// shows text.
func ptyMemberScreenShows(t *testing.T, w *cliProcessWorld, member, text string) {
	t.Helper()
	bound := w.rows("SELECT pane_id FROM bindings WHERE identity_id = " + sqlText(member))
	if len(bound) != 1 {
		t.Fatalf("member binding = %v", bound)
	}
	pane := bound[0]["pane_id"].(string)
	socket := filepath.Join(w.root, "pty", pane+".sock")
	deadline := time.Now().Add(5 * time.Second)
	for {
		screen, err := pty.CapturePane(context.Background(), socket, pane, 0)
		if err == nil && strings.Contains(screen, text) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q is not on the member's screen: %v\n%s", text, err, screen)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
