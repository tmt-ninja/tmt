package cli

import (
	"context"
	"encoding/json"
	"fmt"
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

func waitPTYScreenContains(t *testing.T, w *cliProcessWorld, identityID, want string) {
	t.Helper()
	bound := w.rows("SELECT pane_id FROM bindings WHERE identity_id = " + sqlText(identityID))
	if len(bound) != 1 {
		t.Fatalf("member binding = %v", bound)
	}
	pane := bound[0]["pane_id"].(string)
	socket := filepath.Join(w.root, "pty", pane+".sock")
	deadline := time.Now().Add(5 * time.Second)
	for {
		screen, err := pty.CapturePane(context.Background(), socket, pane, 0)
		if err == nil && strings.Contains(screen, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %q on built-in member's screen: %v\n%s", want, err, screen)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func cleanupPTYMember(t *testing.T, w *cliProcessWorld, owner *cliProcessWorld, name string) {
	t.Cleanup(func() {
		if len(w.rows("SELECT id FROM identities WHERE name = "+sqlText(name)+" AND retired_at_ms IS NULL")) == 0 {
			return
		}
		removed := owner.run("rm", "--force", "--json", name)
		if removed.ExitCode != 0 {
			t.Errorf("rm %s: %d %s %s", name, removed.ExitCode, removed.Stdout, removed.Stderr)
		}
		if sockets, _ := filepath.Glob(filepath.Join(w.root, "pty", "*.sock")); len(sockets) != 0 {
			t.Errorf("built-in terminals left open: %v", sockets)
		}
	})
}

// Non-Digest reply notices reach an originator on the built-in pty host
// (both immediate and batched worker delivery) with no tmux locator (#8038).
func TestPTYReplyNotice(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	for _, tc := range []struct {
		name         string
		windowMs     string
		quietMs      string
		wantNotify   string
		replyMessage string
	}{
		{name: "immediate", windowMs: "0", quietMs: "0", wantNotify: "sent", replyMessage: "immediate reply notice"},
		{name: "batched", windowMs: "100", quietMs: "100", wantNotify: "queued", replyMessage: "batched reply notice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				scenario := w.providerScenario()
				owner := scenario.owner()
				cleanupPTYMember(t, w, owner, "Sender")
				if res := owner.run("config", "set", "--global", "notifications.replyBatchWindowMs", tc.windowMs); res.ExitCode != 0 {
					t.Fatalf("set replyBatchWindowMs: %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
				}
				if res := owner.run("config", "set", "--global", "notifications.typingQuietMs", tc.quietMs); res.ExitCode != 0 {
					t.Fatalf("set typingQuietMs: %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
				}
				recipient := field(owner.jsonCommand("identity", "create", "Recv"), "identity.id").(string)

				replied := filepath.Join(w.sandbox, "replied")
				steps := []map[string]any{
					{"args": []string{"talk", "Recv", "hello from pty", "--detach", "--json"}},
					{"args": []string{"whoami", "--json"}, "checkpoint": replied},
				}
				path, report := scenario.writeScenario("pty-reply-notice-"+tc.name, steps)
				checkpoints := map[string]func(){
					replied: func() {
						sender := field(owner.jsonCommand("identity", "show", "Sender"), "identity.id").(string)
						rows := w.rows("SELECT request_id, originator_identity_id FROM request_attempts")
						if len(rows) != 1 || rows[0]["originator_identity_id"] != sender {
							t.Fatalf("attempt rows = %v", rows)
						}
						request := rows[0]["request_id"].(string)
						shown := owner.jsonCommand("x", "show", request, "--incoming", "--identity", recipient)
						answered := owner.jsonCommand("reply", request, "--receipt", field(shown, "exchange.reply.receipt").(string),
							"--message", tc.replyMessage)
						if got := field(answered, "notification"); got != tc.wantNotify {
							t.Fatalf("reply notification = %v, want %q (full: %v)", got, tc.wantNotify, answered)
						}
						waitPTYScreenContains(t, w, sender, tc.replyMessage)
					},
				}
				results := scenario.launch(filepath.Join(w.sandbox, "home"), report, checkpoints, "/usr/bin/env", "-u", "TMUX", "-u", "TMUX_PANE",
					w.executable, "run", "--host", "pty", "--no-channel", "-s", "Sender", scenario.runtime["claude"], w.executable, path, report)
				requireCleanResults(t, results, len(steps))
			})
		})
	}
}

// Digest's idle checklist claim and wake step prove and deliver to an idle
// member on the built-in pty host with no tmux locator (#8038).
func TestPTYDigestWake(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	for _, mode := range []string{"claim", "wake"} {
		t.Run(mode, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				scenario := w.providerScenario()
				owner := scenario.owner()
				cleanupPTYMember(t, w, owner, "Member")

				lead := field(owner.jsonCommand("identity", "create", "Owner"), "identity.id").(string)
				peer := field(owner.jsonCommand("identity", "create", "Peer"), "identity.id").(string)
				const session = "66666666-6666-4666-8666-666666666666"
				hook := func(input map[string]any) map[string]any {
					input["session_id"] = session
					return map[string]any{"args": []string{"__hook", "claude"}, "input": input}
				}
				launched := filepath.Join(w.sandbox, "launched")
				idle := filepath.Join(w.sandbox, "idle")
				steps := []map[string]any{
					{"args": []string{"whoami", "--json"}, "checkpoint": launched},
					hook(map[string]any{"hook_event_name": "SessionStart", "source": "startup"}),
					hook(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "initial prompt"}),
					scenario.flushStep(hook(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "done"})),
					{"args": []string{"whoami", "--json"}, "checkpoint": idle},
				}
				path, report := scenario.writeScenario("pty-digest-"+mode, steps)
				var member string
				checkpoints := map[string]func(){
					launched: func() {
						member = field(owner.jsonCommand("identity", "show", "Member"), "identity.id").(string)
						reply := owner.api("digest.policy.set", map[string]any{
							"identityId": member, "ownerIdentityId": lead, "setterIdentityId": lead,
							"expectedRevision": 0, "untilMs": time.Now().Add(10 * time.Minute).UnixMilli(),
						}, "")
						if reply.status != 0 {
							t.Fatalf("digest.policy.set: %d %v", reply.status, reply.body)
						}
					},
					idle: func() {
						msg := "held for " + mode
						if sent := owner.run("talk", "Member", msg, "--detach", "--identity", peer, "--json"); sent.ExitCode != 0 {
							t.Fatalf("talk: %d %s %s", sent.ExitCode, sent.Stdout, sent.Stderr)
						}
						if held := w.rows("SELECT source FROM focus_items WHERE identity_id = " + sqlText(member)); len(held) != 1 || held[0]["source"] != "incoming" {
							t.Fatalf("member Digest before %s = %v", mode, held)
						}
						if mode == "claim" {
							if due := owner.api("digest.checklist.dueNow", map[string]any{"identityId": member}, ""); due.status != 0 || due.body["heldCount"] != float64(1) {
								t.Fatalf("dueNow: %d %v", due.status, due.body)
							}
							claimed := owner.api("digest.checklist.claim", map[string]any{"identityId": member, "opportunity": "idle"}, "")
							if claimed.status != 0 || claimed.body["claimed"] != true {
								t.Fatalf("digest.checklist.claim(idle) on idle built-in member = %d %v", claimed.status, claimed.body)
							}
							if text, _ := claimed.body["text"].(string); !strings.Contains(text, msg) {
								t.Fatalf("claimed checklist text = %q, want %q", text, msg)
							}
							return
						}
						sync := owner.api("digest.receiving.sync", map[string]any{
							"expectedRevision": 0, "enabled": true,
							"defaultReceiving": map[string]any{"mode": "direct"}, "members": []any{},
						}, "")
						if sync.status != 0 {
							t.Fatalf("digest.receiving.sync: %d %v", sync.status, sync.body)
						}
						now := time.Now().UnixMilli()
						w.mutate(fmt.Sprintf(
							`INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (%s,1,%d)
							 ON CONFLICT(identity_id) DO UPDATE SET released_classes=1,released_at_ms=excluded.released_at_ms
							 WHERE checklist_id IS NULL`, sqlText(member), now))

						wake := owner.api("digest.wake.step", map[string]any{"budgetMs": 2000, "limit": 8}, "")
						if wake.status != 0 || wake.body["state"] != "delivered" || wake.body["identityId"] != member {
							t.Fatalf("digest.wake.step on idle built-in member = %d %v", wake.status, wake.body)
						}
						waitPTYScreenContains(t, w, member, "you have 1 messages, 0 urgent")
					},
				}
				results := scenario.launch(filepath.Join(w.sandbox, "home"), report, checkpoints, "/usr/bin/env", "-u", "TMUX", "-u", "TMUX_PANE",
					w.executable, "run", "--host", "pty", "--no-channel", "-s", "Member", scenario.runtime["claude"], w.executable, path, report)
				requireCleanResults(t, results, len(steps))
			})
		})
	}
}
