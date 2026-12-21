//go:build (darwin || linux) && !trial

package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestFreshProviderFirstSendDigestProcess verifies #8038 across agy, claude,
// and codex on real private tmux panes and built CLI processes:
//   - A fresh managed `tmt run -s` agent with no prior inbound exchange sends
//     its first outgoing message to:
//     1. a live bound peer with Digest off (delivered immediately, not held),
//     2. a person (`user=true`) even with an active Digest policy (never held),
//     3. a live bound peer with Digest on (held by the recipient's Digest and
//     delivered to the peer's pane when flushed).
//   - When the fresh sender itself has Digest on, sends first during its first
//     turn, and the peer replies:
//   - the reply notice is held in the sender's Digest while working, and
//   - after the sender finishes its turn (Stop), the reply notice is delivered
//     to the sender's pane (for agy via idle flush; for claude/codex via Stop
//     or idle flush).
func TestFreshProviderFirstSendDigestProcess(t *testing.T) {
	for _, provider := range []string{"agy", "claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				p := w.providerScenario()
				owner := p.owner()
				home := t.TempDir()

				// Install owned Stop hook so Stop capture/idle transition works.
				if provider == "agy" {
					hookCfg, err := json.Marshal(map[string]any{"tmt": map[string]any{
						"Stop": []any{map[string]any{"type": "command", "command": shellWord(w.executable) + " __hook agy", "timeout": 3}},
					}})
					if err != nil {
						t.Fatal(err)
					}
					writeFixture(t, filepath.Join(home, ".gemini", "config", "hooks.json"), string(hookCfg))
				} else {
					installTurnEndHook(t, w, provider, home)
				}

				// Peer 1: live bound agent with Digest OFF.
				livePane := p.shell()
				liveID := owner.jsonCommand("add", livePane, "LivePeer", "-s")["id"].(string)

				// Peer 2: unbound agent with Digest ON (canReportIdle is true; verifies hold + dueNow eligibility).
				digestID := field(owner.jsonCommand("identity", "create", "DigestPeer"), "identity.id").(string)

				// Peer 3: person (`user=true`), even with an active Digest policy.
				personID := field(owner.jsonCommand("identity", "create", "Person"), "identity.id").(string)
				owner.jsonCommand("identity", "meta", "set", "--identity", "Person", "user", "true")

				// Digest owner distinct from peers so Digest policies hold peer traffic.
				policyOwnerID := field(owner.jsonCommand("identity", "create", "PolicyOwner"), "identity.id").(string)

				untilMs := uint64(time.Now().Add(10 * time.Minute).UnixMilli())
				setDigestPolicy := func(targetID string) {
					t.Helper()
					res := owner.api("digest.policy.set", map[string]any{
						"identityId":       targetID,
						"expectedRevision": 0,
						"ownerIdentityId":  policyOwnerID,
						"setterIdentityId": policyOwnerID,
						"untilMs":          untilMs,
					}, "")
					if res.status != 0 {
						t.Fatalf("digest.policy.set(%s): status=%d body=%v", targetID, res.status, res.body)
					}
				}
				setDigestPolicy(digestID)
				setDigestPolicy(personID)

				const session = "80380000-0000-4000-8000-000000000001"
				hookStep := func(kind string) map[string]any {
					switch provider {
					case "agy":
						switch kind {
						case "start":
							return map[string]any{
								"args":  []string{"__hook", "agy"},
								"input": map[string]any{"hookEventName": "SessionStart", "conversationId": session},
							}
						case "prompt":
							return map[string]any{
								"args": []string{"__hook", "agy"},
								"input": map[string]any{
									"hookEventName": "PreInvocation", "conversationId": session,
									"invocationNum": 1, "lastUserInput": "send first message",
								},
							}
						default:
							return p.flushStep(map[string]any{
								"args": []string{"__hook", "agy"},
								"input": map[string]any{
									"hookEventName": "Stop", "conversationId": session,
									"terminationReason": "completed", "fullyIdle": true,
									"finalModelOutput": "sent first message",
								},
							})
						}
					case "codex":
						switch kind {
						case "start":
							return codexStart("startup", session, "gpt-5")
						case "prompt":
							return map[string]any{
								"args": []string{"__hook", "codex"},
								"input": map[string]any{
									"hook_event_name": "UserPromptSubmit", "session_id": session,
									"turn_id": "turn-1", "prompt": "send first message",
								},
							}
						default:
							return p.flushStep(map[string]any{
								"args": []string{"__hook", "codex"},
								"input": map[string]any{
									"hook_event_name": "Stop", "session_id": session,
									"turn_id": "turn-1", "last_assistant_message": "sent first message",
								},
							})
						}
					default:
						switch kind {
						case "start":
							return claudeHookStep("SessionStart", "startup", session, "")
						case "prompt":
							return map[string]any{
								"args": []string{"__hook", "claude"},
								"input": map[string]any{
									"hook_event_name": "UserPromptSubmit", "session_id": session,
									"prompt": "send first message",
								},
							}
						default:
							return p.flushStep(map[string]any{
								"args": []string{"__hook", "claude"},
								"input": map[string]any{
									"hook_event_name": "Stop", "session_id": session,
									"last_assistant_message": "sent first message",
								},
							})
						}
					}
				}

				cpAfterOutgoing := filepath.Join(w.sandbox, "cp-after-outgoing")
				cpBeforeStop := filepath.Join(w.sandbox, "cp-before-stop")
				cpAfterStop := filepath.Join(w.sandbox, "cp-after-stop")

				steps := []map[string]any{
					// 0-2: Before ANY hook or inbound exchange, send first to LivePeer, Person, and DigestPeer.
					{"args": []string{"talk", "LivePeer", "first-to-live", "--detach", "--json"}},
					{"args": []string{"talk", "Person", "first-to-person", "--detach", "--json"}},
					{"args": []string{"talk", "DigestPeer", "first-to-digest", "--detach", "--json"}},
					// 3: Checkpoint verifies outgoing delivery & Digest flush on DigestPeer, then enables Digest on FreshSender.
					func() map[string]any {
						s := hookStep("start")
						s["checkpoint"] = cpAfterOutgoing
						return s
					}(),
					// 4: First turn starts (still zero prior inbound exchanges).
					hookStep("prompt"),
					// 5: Send a message whose reply will come back while FreshSender has Digest ON.
					{"args": []string{"talk", "LivePeer", "need-reply-first", "--detach", "--json"}},
					// 6: Checkpoint replies from LivePeer while FreshSender is still working, then FreshSender finishes its turn.
					func() map[string]any {
						s := hookStep("stop")
						s["checkpoint"] = cpBeforeStop
						return s
					}(),
					// 7: Final checkpoint flushes FreshSender's Digest after Stop and verifies pane delivery.
					{"args": []string{"whoami", "--json"}, "checkpoint": cpAfterStop},
				}

				var senderID string
				senderPane := p.shell()
				checkpoints := map[string]func(){
					cpAfterOutgoing: func() {
						// Verify LivePeer received the first outgoing message directly (not held in Digest).
						liveScreen := p.server.Run("capture-pane", "-p", "-t", livePane)
						if !strings.Contains(liveScreen, "first-to-live") {
							t.Fatalf("%s: LivePeer pane did not receive first outgoing message:\n%s", provider, liveScreen)
						}

						// Verify Person is waiting_for_person (not held in Digest).
						senderID = field(owner.jsonCommand("identity", "show", "FreshSender"), "identity.id").(string)
						xDoc := owner.jsonCommand("x", "--identity", senderID, "--json")
						items, _ := xDoc["items"].([]any)
						foundPerson := false
						for _, raw := range items {
							item := raw.(map[string]any)
							if item["recipientIdentityId"] == personID {
								foundPerson = true
								if field(item, "messageState.state") != "delivered" || field(item, "messageState.reason.code") != "waiting_for_person" {
									t.Fatalf("%s: person request messageState = %v, want delivered/waiting_for_person", provider, item["messageState"])
								}
							}
						}
						if !foundPerson {
							t.Fatalf("%s: missing Person request in FreshSender x list: %v", provider, xDoc)
						}

						// Verify DigestPeer holds the first message and dueNow makes it due (not stuck).
						beforeDue := owner.api("digest.stats.show", map[string]any{"identities": []string{digestID}}, "")
						if beforeDue.status != 0 {
							t.Fatalf("%s: digest.stats.show(DigestPeer before dueNow): %d %v", provider, beforeDue.status, beforeDue.body)
						}
						beforeRow := beforeDue.body["stats"].([]any)[0].(map[string]any)
						if beforeRow["heldCount"] != float64(1) || beforeRow["dueCount"] != float64(0) {
							t.Fatalf("%s: DigestPeer before dueNow = %v, want heldCount=1 dueCount=0", provider, beforeRow)
						}
						if res := owner.api("digest.checklist.dueNow", map[string]any{"identityId": digestID}, ""); res.status != 0 {
							t.Fatalf("%s: digest.checklist.dueNow(DigestPeer): %d %v", provider, res.status, res.body)
						}
						afterDue := owner.api("digest.stats.show", map[string]any{"identities": []string{digestID}}, "")
						if afterDue.status != 0 {
							t.Fatalf("%s: digest.stats.show(DigestPeer after dueNow): %d %v", provider, afterDue.status, afterDue.body)
						}
						afterRow := afterDue.body["stats"].([]any)[0].(map[string]any)
						if afterRow["heldCount"] != float64(1) || afterRow["dueCount"] != float64(1) {
							t.Fatalf("%s: DigestPeer after dueNow = %v, want heldCount=1 dueCount=1", provider, afterRow)
						}

						// Now turn Digest ON for FreshSender itself for the reply-notice half of the scenario.
						setDigestPolicy(senderID)
					},
					cpBeforeStop: func() {
						// LivePeer answers "need-reply-first" while FreshSender is mid-turn with Digest ON.
						inbox := owner.jsonCommand("inbox", "--identity", liveID, "--json")
						items, _ := inbox["items"].([]any)
						var reqID string
						for _, raw := range items {
							item := raw.(map[string]any)
							if item["preview"] == "need-reply-first" {
								reqID = item["requestId"].(string)
							}
						}
						if reqID == "" {
							t.Fatalf("%s: LivePeer inbox missing need-reply-first: %v", provider, inbox)
						}
						owner.jsonCommand("answer", "--identity", liveID, "--request", reqID, "reply-to-fresh-sender")

						// Reply notice is held in FreshSender's Digest while working.
						stats := owner.api("digest.stats.show", map[string]any{"identities": []string{senderID}}, "")
						if stats.status != 0 {
							t.Fatalf("%s: digest.stats.show(FreshSender): %d %v", provider, stats.status, stats.body)
						}
						row := stats.body["stats"].([]any)[0].(map[string]any)
						if row["heldCount"] != float64(1) {
							t.Fatalf("%s: expected 1 held reply notice while working, got %v", provider, row)
						}
						// While working, idle flush must report not_idle.
						if res := owner.api("digest.checklist.dueNow", map[string]any{"identityId": senderID}, ""); res.status != 0 {
							t.Fatalf("%s: dueNow(FreshSender while working): %d %v", provider, res.status, res.body)
						}
						busyFlush := owner.api("digest.checklist.flush", map[string]any{"identityId": senderID, "whenBusy": false}, "")
						if busyFlush.status != 0 || busyFlush.body["state"] != "not_idle" {
							t.Fatalf("%s: flush while working = %d %v, want not_idle", provider, busyFlush.status, busyFlush.body)
						}
					},
					cpAfterStop: func() {
						// After Stop, FreshSender is idle. Flush its Digest (agy always delivers via idle flush).
						if res := owner.api("digest.checklist.dueNow", map[string]any{"identityId": senderID}, ""); res.status != 0 {
							t.Fatalf("%s: dueNow(FreshSender after Stop): %d %v", provider, res.status, res.body)
						}
						idleFlush := owner.api("digest.checklist.flush", map[string]any{"identityId": senderID, "whenBusy": false}, "")
						if idleFlush.status != 0 {
							t.Fatalf("%s: flush after Stop = %d %v", provider, idleFlush.status, idleFlush.body)
						}
						if provider == "agy" {
							if idleFlush.body["state"] != "delivered" {
								t.Fatalf("agy: flush after Stop = %v, want delivered", idleFlush.body)
							}
							senderScreen := p.server.Run("capture-pane", "-p", "-t", senderPane)
							if !strings.Contains(senderScreen, "reply-to-fresh-sender") {
								t.Fatalf("agy: FreshSender pane did not receive reply notice:\n%s", senderScreen)
							}
						} else if idleFlush.body["state"] != "delivered" && idleFlush.body["state"] != "nothing_due" {
							t.Fatalf("%s: flush after Stop = %v, want delivered or nothing_due", provider, idleFlush.body)
						}
					},
				}

				scenario, report := p.writeScenario("fresh-first-send-"+provider, steps)
				argv := []string{w.executable, "run", "-s", "FreshSender", p.runtime[provider]}
				switch provider {
				case "agy":
					argv = append(argv, "--no-daemon", "--add-dir", w.root)
				case "codex":
					argv = append(argv, "--no-daemon")
				}
				argv = append(argv, w.executable, scenario, report)

				results := p.launchIn(senderPane, home, report, checkpoints, argv...)
				if status := p.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
					t.Fatalf("%s: tmt run exited with %q", provider, status)
				}
				if len(results) != len(steps) {
					t.Fatalf("%s: got %d results, want %d", provider, len(results), len(steps))
				}
				for i, r := range results {
					if r.Code == nil || *r.Code != 0 {
						t.Fatalf("%s: step %d failed: code=%v stdout=%q stderr=%q", provider, i, r.Code, r.Stdout, r.Stderr)
					}
				}

				// Verify the JSON outputs of the first 3 outgoing sends before any hook ran.
				var toLive, toPerson, toDigest map[string]any
				for idx, dst := range []*map[string]any{&toLive, &toPerson, &toDigest} {
					if err := json.Unmarshal([]byte(results[idx].Stdout), dst); err != nil {
						t.Fatalf("%s: step %d JSON %q: %v", provider, idx, results[idx].Stdout, err)
					}
				}
				if toLive["status"] != "sent" || toLive["digest"] != nil {
					t.Fatalf("%s: first talk to LivePeer = %v, want status=sent without digest", provider, toLive)
				}
				if toPerson["status"] != "queued" || toPerson["digest"] != nil || toPerson["waitingFor"] != "recipient_inbox_pull" {
					t.Fatalf("%s: first talk to Person = %v, want queued without digest", provider, toPerson)
				}
				if toDigest["status"] != "queued" || toDigest["digest"] != true || toDigest["waitingFor"] != "digest_checklist" {
					t.Fatalf("%s: first talk to DigestPeer = %v, want queued with digest=true", provider, toDigest)
				}
			})
		})
	}
}
