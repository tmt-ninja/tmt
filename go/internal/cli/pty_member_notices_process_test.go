//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
)

// A built-in (pty) member without Digest receives reply notices for its own
// detached messages, both immediately and through the batch worker (#8038).
func TestPTYNotice(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	for _, tc := range []struct {
		name           string
		window, quiet  int
		wantReplyState string
	}{
		{name: "now", window: 0, quiet: 0, wantReplyState: "sent"},
		{name: "bat", window: 300, quiet: 100, wantReplyState: "queued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				settingsFile(t, w, tc.window, tc.quiet)
				ptyMemberReplyNotice(t, w, tc.wantReplyState)
			})
		})
	}
}

func ptyMemberReplyNotice(t *testing.T, w *cliProcessWorld, wantReplyState string) {
	scenario := w.providerScenario()
	owner := scenario.owner()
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
	const session = "66666666-6666-4666-8666-666666666666"
	hook := func(input map[string]any) map[string]any {
		input["conversationId"] = session
		return map[string]any{"args": []string{"__hook", "agy"}, "input": input}
	}
	replied := filepath.Join(w.sandbox, "replied")
	steps := []map[string]any{
		hook(map[string]any{"hookEventName": "PreInvocation", "invocationNum": 1, "lastUserInput": "initial prompt"}),
		{"args": []string{"talk", "Recv", "first question", "--detach", "--json"}},
		scenario.flushStep(hook(map[string]any{"hookEventName": "Stop", "terminationReason": "NO_TOOL_CALL",
			"executionNum": 1, "fullyIdle": true, "finalModelOutput": "done"})),
		{"args": []string{"whoami", "--json"}, "checkpoint": replied},
	}
	path, report := scenario.writeScenario("pty-reply-notice", steps)
	var sender, request string
	checkpoints := map[string]func(){
		replied: func() {
			sender = field(owner.jsonCommand("identity", "show", "Sender"), "identity.id").(string)
			rows := w.rows("SELECT request_id, originator_identity_id FROM request_attempts")
			if len(rows) != 1 || rows[0]["originator_identity_id"] != sender {
				t.Fatalf("first message from built-in member: %v", rows)
			}
			request = rows[0]["request_id"].(string)
			shown := owner.jsonCommand("x", "show", request, "--incoming", "--identity", recipient)
			answered := owner.jsonCommand("reply", request, "--receipt", field(shown, "exchange.reply.receipt").(string), "--message", "direct reply answer")
			if got := answered["notification"]; got != wantReplyState {
				t.Fatalf("reply notification = %v, want %q: %v", got, wantReplyState, answered)
			}
			if wantReplyState == "queued" {
				waitWithin(t, 5*time.Second, "batched reply notice sent", func() bool {
					if rows := w.rows("SELECT reply_state FROM request_notifications WHERE request_id = " + sqlText(request)); len(rows) == 1 && rows[0]["reply_state"] == "sent" {
						return true
					}
					return false
				})
				if workers := w.rows("SELECT worker_pid FROM reply_notice_batches WHERE worker_pid IS NOT NULL"); len(workers) != 0 {
					t.Cleanup(func() {
						for _, row := range workers {
							if pid, ok := row["worker_pid"].(int64); ok {
								w.waitObserverGone(int(pid))
							}
						}
					})
				}
			}
			bound := w.rows("SELECT pane_id FROM bindings WHERE identity_id = " + sqlText(sender))
			if len(bound) != 1 {
				t.Fatalf("member binding = %v", bound)
			}
			pane := bound[0]["pane_id"].(string)
			socket := filepath.Join(w.root, "pty", pane+".sock")
			waitWithin(t, 5*time.Second, "reply notice on member screen", func() bool {
				screen, err := pty.CapturePane(context.Background(), socket, pane, 0)
				return err == nil && strings.Contains(screen, "direct reply answer")
			})
		},
	}
	results := scenario.launch(filepath.Join(w.sandbox, "home"), report, checkpoints, "/usr/bin/env", "-u", "TMUX", "-u", "TMUX_PANE",
		w.executable, "run", "--host", "pty", "--no-channel", "-s", "Sender", scenario.runtime["agy"], w.executable, path, report)
	requireCleanResults(t, results, len(steps))
}

// Digest's idle claim and wake step must prove and deliver to a built-in (pty)
// member without tmux (#8038).
func TestPTYDigest(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	t.Run("claim", func(t *testing.T) {
		runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
			ptyMemberDigestClaimOrWake(t, w, false)
		})
	})
	t.Run("wake", func(t *testing.T) {
		runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
			ptyMemberDigestClaimOrWake(t, w, true)
		})
	})
}

func ptyMemberDigestClaimOrWake(t *testing.T, w *cliProcessWorld, wake bool) {
	scenario := w.providerScenario()
	owner := scenario.owner()
	t.Cleanup(func() {
		if len(w.rows("SELECT id FROM identities WHERE name = 'Member' AND retired_at_ms IS NULL")) == 0 {
			return
		}
		removed := owner.run("rm", "--force", "--json", "Member")
		if removed.ExitCode != 0 {
			t.Errorf("rm Member: %d %s %s", removed.ExitCode, removed.Stdout, removed.Stderr)
		}
		if sockets, _ := filepath.Glob(filepath.Join(w.root, "pty", "*.sock")); len(sockets) != 0 {
			t.Errorf("built-in terminals left open: %v", sockets)
		}
	})
	lead := field(owner.jsonCommand("identity", "create", "Owner"), "identity.id").(string)
	sender := field(owner.jsonCommand("identity", "create", "Caller"), "identity.id").(string)
	const session = "77777777-7777-4777-8777-777777777777"
	hook := func(input map[string]any) map[string]any {
		input["conversationId"] = session
		return map[string]any{"args": []string{"__hook", "agy"}, "input": input}
	}
	idle := filepath.Join(w.sandbox, "idle")
	steps := []map[string]any{
		hook(map[string]any{"hookEventName": "PreInvocation", "invocationNum": 1, "lastUserInput": "initial prompt"}),
		scenario.flushStep(hook(map[string]any{"hookEventName": "Stop", "terminationReason": "NO_TOOL_CALL",
			"executionNum": 1, "fullyIdle": true, "finalModelOutput": "done"})),
		{"args": []string{"whoami", "--json"}, "checkpoint": idle},
	}
	path, report := scenario.writeScenario("pty-digest-claim-wake", steps)
	var member string
	checkpoints := map[string]func(){
		idle: func() {
			member = field(owner.jsonCommand("identity", "show", "Member"), "identity.id").(string)
			policy := owner.api("digest.policy.set", map[string]any{
				"identityId": member, "ownerIdentityId": lead, "setterIdentityId": lead,
				"expectedRevision": 0, "untilMs": time.Now().Add(10 * time.Minute).UnixMilli(),
			}, "")
			if policy.status != 0 {
				t.Fatalf("digest.policy.set: %d %v", policy.status, policy.body)
			}
			dispatched := owner.api("dispatch.create", map[string]any{
				"operationId":  "88888888-8888-4888-8888-888888888888",
				"recipientIds": []string{member}, "message": "held digest message",
			}, sender)
			if dispatched.status != 0 {
				t.Fatalf("dispatch.create: %d %v", dispatched.status, dispatched.body)
			}
			if due := owner.api("digest.checklist.dueNow", map[string]any{"identityId": member}, ""); due.status != 0 || due.body["heldCount"] != float64(1) {
				t.Fatalf("dueNow: %d %v", due.status, due.body)
			}
			if !wake {
				claimed := owner.api("digest.checklist.claim", map[string]any{"identityId": member, "opportunity": "idle"}, "")
				if claimed.status != 0 || claimed.body["claimed"] != true {
					t.Fatalf("digest.checklist.claim (idle) on built-in member = %d %v", claimed.status, claimed.body)
				}
				return
			}
			synced := owner.api("digest.receiving.sync", map[string]any{
				"expectedRevision": 0, "enabled": true,
				"defaultReceiving": map[string]any{"mode": "direct"}, "members": []any{},
			}, "")
			if synced.status != 0 {
				t.Fatalf("digest.receiving.sync: %d %v", synced.status, synced.body)
			}
			w.mutate(fmt.Sprintf(`INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (%s,1,%d)
				ON CONFLICT(identity_id) DO UPDATE SET released_classes=1,released_at_ms=excluded.released_at_ms
				WHERE checklist_id IS NULL`, sqlText(member), time.Now().UnixMilli()))
			step := owner.api("digest.wake.step", map[string]any{"budgetMs": 5000, "limit": 8}, "")
			if step.status != 0 || step.body["state"] != "delivered" || step.body["identityId"] != member {
				t.Fatalf("digest.wake.step on built-in member = %d %v", step.status, step.body)
			}
			bound := w.rows("SELECT pane_id FROM bindings WHERE identity_id = " + sqlText(member))
			if len(bound) != 1 {
				t.Fatalf("member binding = %v", bound)
			}
			pane := bound[0]["pane_id"].(string)
			socket := filepath.Join(w.root, "pty", pane+".sock")
			waitWithin(t, 5*time.Second, "wake summary on member screen", func() bool {
				screen, err := pty.CapturePane(context.Background(), socket, pane, 0)
				return err == nil && strings.Contains(screen, "1 message")
			})
		},
	}
	results := scenario.launch(filepath.Join(w.sandbox, "home"), report, checkpoints, "/usr/bin/env", "-u", "TMUX", "-u", "TMUX_PANE",
		w.executable, "run", "--host", "pty", "--no-channel", "-s", "Member", scenario.runtime["agy"], w.executable, path, report)
	requireCleanResults(t, results, len(steps))
}
