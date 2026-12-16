//go:build darwin || linux

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// routingRows is the e2e rows() oracle: attempts with their notification.
func (w *cliProcessWorld) routingRows() []map[string]any {
	w.t.Helper()
	return w.rows(`SELECT a.request_id, a.route_kind, a.wake_state, a.wait_active,
		a.recipient_attention_revision AS revision, a.recipient_attention_acknowledged_revision AS ack,
		n.reply_state, n.timeout_state, n.observed, n.deadline_ms FROM request_attempts a
		LEFT JOIN request_notifications n USING(request_id) ORDER BY prepared_at_ms`)
}

func (w *cliProcessWorld) waitRouting(id string, ready func(map[string]any) bool) {
	w.t.Helper()
	waitForPrivateFake(w.t, w.t.Context(), func() (bool, error) {
		for _, row := range w.routingRows() {
			if row["request_id"] == id {
				return ready(row), nil
			}
		}
		return false, nil
	})
}

func (w *cliProcessWorld) observerLog(id string) string {
	return filepath.Join(w.root, "request-observers", id+".log")
}

// observerPID reads the observer's PID from its log, which a clean exit
// removes.
func (w *cliProcessWorld) observerPID(id string) int {
	w.t.Helper()
	match := regexp.MustCompile(`(?m)^observer_pid=(\d+)$`).FindStringSubmatch(string(mustRead(w.t, w.observerLog(id))))
	pid, err := strconv.Atoi(func() string {
		if match == nil {
			return ""
		}
		return match[1]
	}())
	if err != nil || pid <= 1 {
		w.t.Fatalf("observer pid %v (%v)", match, err)
	}
	return pid
}

// requireNoObserver checks that a detached request has no timeout observer.
func (w *cliProcessWorld) requireNoObserver(id string) {
	w.t.Helper()
	requireMissing(w.t, w.observerLog(id))
	// pgrep exits 1 when no process matches.
	if found := w.tool("/usr/bin/pgrep", "-f", "__request-observer "+id); found.ExitCode != 1 {
		w.t.Fatalf("observer for %s: pgrep exit %d %q", id, found.ExitCode, found.Stdout)
	}
}

func (w *cliProcessWorld) waitObserverGone(pid int) {
	w.t.Helper()
	waitForPrivateFake(w.t, w.t.Context(), func() (bool, error) { return !w.processAlive(int64(pid)), nil })
}

// routingWorld is a gated receiver agent in the caller's pane, with
// immediate notices, and a sender agent.
type routingWorld struct {
	caller, base, senderCaller *cliProcessWorld
	receiver, sender           *mockAgent
	server                     *tmuxtest.Server
}

func (w *cliProcessWorld) newRoutingWorld(gate bool) routingWorld {
	w.t.Helper()
	settings := map[string]string{}
	if gate {
		settings["MOCK_GATE"] = "1"
	}
	writeFixture(w.t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
	caller, receiver, base := w.agentWorld(settings)
	caller.jsonCommand("name", "receiver")
	sender := w.mockAgent(base, receiver.server, nil)
	return routingWorld{caller, base, sender.caller(base), receiver, sender, receiver.server}
}

// bindOfflineRecipient records a saved "offline" binding whose pane is gone.
func (w *cliProcessWorld) bindOfflineRecipient(base *cliProcessWorld, server *tmuxtest.Server) {
	w.t.Helper()
	previous := w.mockAgent(base, server, nil)
	previous.caller(base).jsonCommand("name", "offline", "-s")
	id := w.identityIDNamed("offline")
	server.Run("kill-pane", "-t", previous.pane)
	w.waitPaneGone(server, previous.pane)
	if len(w.rows("SELECT id FROM bindings WHERE identity_id = '"+id+"'")) != 1 {
		w.t.Fatal("offline recipient lost its recorded binding")
	}
}

func noRequests(t *testing.T, agents ...*mockAgent) {
	t.Helper()
	for _, agent := range agents {
		if agent.has("request", "") {
			t.Fatalf("pane %s received a request: %q", agent.pane, agent.events())
		}
	}
}

// Ported: session-aware durable routing. TestSessionRoutingProcessRestart
// exercises the ended shell with a fresh Codex listener.
func TestSessionRoutingProcess(t *testing.T) {
	t.Parallel()
	// Ported: a detached request starts no timeout observer and its reply
	// callback still fires once.
	t.Run("detached without observer", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			r := w.newRoutingWorld(true)
			r.senderCaller.jsonCommand("name", "sender")
			id := r.senderCaller.jsonCommand("talk", "receiver", "no observer", "--detach")["requestId"].(string)
			w.requireNoObserver(id)
			r.receiver.release(id + ".release")
			hint := "▚ ✓ receiver · no observer · " + id
			waitInput(t, r.sender, hint)
			r.receiver.waitEvent("submitted", id)
			requireSubset(t, w.routingRows()[0], map[string]any{"timeout_state": "not_attempted", "reply_state": "sent"})
			if r.sender.inputLines(hint) != 1 || r.receiver.count("request", id) != 1 {
				t.Fatal("hint or request repeated")
			}
			requireSubset(t, r.caller.jsonCommand("result", id[4:12]), map[string]any{"requestId": id, "response": "mock-agent response: no observer"})
		})
	})

	// Ported: routes a reply by original originator UUID after rebound,
	// offline, and retired-name-reused, not the captured pane or name.
	for _, transition := range []string{"rebound", "offline", "retired-name-reused"} {
		t.Run("originator UUID after "+transition, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				r := w.newRoutingWorld(true)
				r.senderCaller.jsonCommand("name", "sender", "-s")
				id := r.senderCaller.jsonCommand("talk", "receiver", "held reply", "--detach")["requestId"].(string)
				r.receiver.waitEvent("request", id)
				r.senderCaller.jsonCommand("unbind")
				replacement := w.mockAgent(r.base, r.server, nil)
				if transition == "retired-name-reused" {
					r.caller.jsonCommand("rm", "sender", "--force")
				}
				if transition != "offline" {
					replacement.caller(r.base).jsonCommand("name", "sender", "-s")
				}
				r.receiver.release(id + ".release")
				r.receiver.waitEvent("submitted", id)
				hint := "▚ ✓ receiver · held reply · " + id
				if r.sender.inputLines(hint) != 0 {
					t.Fatal("hint reached the captured pane")
				}
				if transition == "rebound" {
					waitInput(t, replacement, hint)
					requireSubset(t, w.routingRows()[0], map[string]any{"reply_state": "sent"})
				} else {
					// The reply command decides the notice before it exits, and the
					// mock records "submitted" after that.
					if replacement.inputLines(hint) != 0 {
						t.Fatal("hint reached a pane of another identity")
					}
					requireSubset(t, w.routingRows()[0], map[string]any{"reply_state": "unavailable"})
				}
				requireSubset(t, r.caller.jsonCommand("result", id), map[string]any{"status": "completed", "response": "mock-agent response: held reply"})
				w.requireNoObserver(id)
			})
		})
	}

	// Ported: a reply run outside tmux, or without tmux, leaves the durable
	// reply intact and reports its notification.
	for _, mode := range []string{"outsideTmux", "withoutTmux"} {
		t.Run("reply "+mode, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				r := w.newRoutingWorld(true)
				r.senderCaller.jsonCommand("name", "sender")
				id := r.senderCaller.jsonCommand("talk", "receiver", "question", "--detach")["requestId"].(string)
				outside := r.caller.outside()
				receipt := field(outside.jsonCommand("x", "show", id, "--incoming", "--identity", "receiver"), "exchange.reply.receipt").(string)
				// Delivery uses the originator's recorded binding and socket,
				// never the replier's tmux context; without tmux it is refused.
				replier, notification, hints := outside, "sent", 1
				if mode == "withoutTmux" {
					replier, notification, hints = w, "unavailable", 0
					w.calibrateTripwire()
				}
				replied := replier.jsonCommand("reply", id, "--receipt", receipt, "--message", "answer")
				requireSubset(t, replied, map[string]any{"status": "submitted", "requestId": id, "notification": notification})
				requireSubset(t, w.routingRows()[0], map[string]any{"reply_state": notification})
				hint := "▚ ✓ receiver · question · " + id
				if hints > 0 {
					waitInput(t, r.sender, hint)
				} else if data, err := os.ReadFile(w.tripwire); err != nil || len(data) == 0 {
					t.Fatalf("reply without tmux never reached the refusing tmux: %v", err)
				}
				// The notice is written before reply exits.
				if r.sender.inputLines(hint) != hints {
					t.Fatalf("hints %d", r.sender.inputLines(hint))
				}
				requireSubset(t, outside.jsonCommand("result", id), map[string]any{"status": "completed", "response": "answer"})
			})
		})
	}

	// Ported: a detached request past its deadline gets no timeout hint and a
	// late reply still wakes the originator once.
	t.Run("detached past its deadline", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			r := w.newRoutingWorld(true)
			writeFixture(t, w.config, `{"defaults":{"timeout":1},"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
			r.senderCaller.jsonCommand("name", "sender")
			id := r.senderCaller.jsonCommand("talk", "receiver", "late", "--detach")["requestId"].(string)
			w.requireNoObserver(id)
			// No observer exists to send a hint; pass the recorded deadline.
			w.waitRouting(id, func(row map[string]any) bool {
				deadline, ok := row["deadline_ms"].(int64)
				if !ok {
					t.Fatalf("no recorded deadline: %v", row)
				}
				return time.Now().UnixMilli() > deadline
			})
			for _, line := range strings.Split(r.sender.file("input"), "\n") {
				if strings.Contains(line, "no reply yet") {
					t.Fatalf("timeout hint %q", line)
				}
			}
			requireSubset(t, w.routingRows()[0], map[string]any{"timeout_state": "not_attempted"})
			if result := r.caller.run("result", id, "--json"); result.ExitCode != 3 {
				t.Fatalf("result before reply %+v", result)
			}
			r.receiver.release(id + ".release")
			waitInput(t, r.sender, "▚ ✓ receiver · late · "+id)
			r.receiver.waitEvent("submitted", id)
			requireSubset(t, w.routingRows()[0], map[string]any{"timeout_state": "not_attempted", "reply_state": "sent"})
			requireSubset(t, r.caller.jsonCommand("result", id), map[string]any{"response": "mock-agent response: late"})
		})
	})

	// Ported: keeps live talk output and delivers once without incoming
	// attention or a second waiter hint.
	t.Run("live talk", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			r := w.newRoutingWorld(false)
			r.senderCaller.jsonCommand("name", "sender")
			result := r.senderCaller.jsonCommand("talk", "receiver", "one live request!", "--timeout", "8")
			requireSubset(t, result, map[string]any{"status": "completed", "target": "receiver", "pane": r.receiver.pane,
				"identity.name": "receiver", "identity.canonicalName": "receiver", "response": "mock-agent response: one live request！"})
			state := w.routingRows()[0]
			requireSubset(t, state, map[string]any{"route_kind": "inbox", "wake_state": "sent", "wait_active": int64(0),
				"reply_state": "not_attempted", "observed": int64(1)})
			if state["revision"] != state["ack"] {
				t.Fatalf("attention %v", state)
			}
			incoming := r.caller.jsonCommand("x", "listen", "--identity", "receiver", "--timeout", "100ms", "--debounce", "1ms")
			if items, _ := incoming["items"].([]any); len(items) != 0 {
				t.Fatalf("incoming %v", incoming)
			}
			requireSubset(t, r.caller.jsonCommand("whoami", "--context"), map[string]any{"bound": true, "incoming.count": float64(0)})
			if n := r.receiver.count("request", result["requestId"].(string)); n != 1 || r.sender.has("request", "") {
				t.Fatalf("requests %d", n)
			}
		})
	})

	// Ported: wakes a detached originator once and does not notify again for
	// an identical reply.
	t.Run("identical reply notifies once", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			r := w.newRoutingWorld(true)
			r.senderCaller.jsonCommand("name", "sender")
			sent := r.senderCaller.jsonCommand("talk", "receiver", "detached", "--detach")
			requireSubset(t, sent, map[string]any{"status": "sent", "target": "receiver", "pane": r.receiver.pane})
			id := sent["requestId"].(string)
			w.requireNoObserver(id)
			r.receiver.waitEvent("request", id)
			r.receiver.release(id + ".release")
			w.waitRouting(id, func(row map[string]any) bool { return row["reply_state"] == "sent" })
			r.caller.jsonCommand("reply", id, "--receipt", r.receiver.file(id+".receipt"), "--message", "mock-agent response: detached")
			requireSubset(t, w.routingRows()[0], map[string]any{"reply_state": "sent", "timeout_state": "not_attempted"})
			hint := "▚ ✓ receiver · detached · " + id
			waitInput(t, r.sender, hint)
			if r.sender.inputLines(hint) != 1 || r.receiver.count("request", id) != 1 {
				t.Fatal("hint or request repeated")
			}
			w.requireNoObserver(id)
		})
	})

	// Ported: losing the offline timeout observer does not resend or suppress
	// the later reply callback.
	t.Run("lost offline observer", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			writeFixture(t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
			caller, self, base := w.agentWorld(nil)
			caller.jsonCommand("name", "sender")
			w.bindOfflineRecipient(base, self.server)
			sent := caller.jsonCommand("talk", "offline", "worker crash", "--timeout", "60")
			requireSubset(t, sent, map[string]any{"status": "queued", "offline": true, "target": "offline"})
			id := sent["requestId"].(string)
			pid := w.observerPID(id)
			args := strings.TrimSpace(string(w.tool("/bin/ps", "-p", strconv.Itoa(pid), "-o", "args=").Stdout))
			group := strings.TrimSpace(string(w.tool("/bin/ps", "-p", strconv.Itoa(pid), "-o", "pgid=").Stdout))
			if !strings.HasSuffix(args, "__request-observer "+id) || group != strconv.Itoa(pid) {
				t.Fatalf("observer %q group %q", args, group)
			}
			// The observer leads its own group, which this test started.
			// "-s KILL --": util-linux kill reads a bare negative PID as an option.
			if result := w.tool("/bin/kill", "-s", "KILL", "--", "-"+strconv.Itoa(pid)); result.ExitCode != 0 {
				t.Fatalf("kill group %d: %+v", pid, result)
			}
			w.waitObserverGone(pid)
			// A crashed observer never reaches cleanup; its log remains.
			if !strings.Contains(string(mustRead(t, w.observerLog(id))), "observer_pid=") {
				t.Fatal("observer log missing")
			}
			recipient := w.mockAgent(base, self.server, nil)
			recipientCaller := recipient.caller(base)
			recipientCaller.jsonCommand("name", "offline")
			receipt := field(w.jsonCommand("x", "show", id, "--incoming", "--identity", "offline"), "exchange.reply.receipt").(string)
			// The reply pastes the originator hint through tmux, so it runs
			// from the recipient's pane like an agent would.
			recipientCaller.jsonCommand("reply", id, "--receipt", receipt, "--message", "late answer")
			hint := "▚ ✓ offline · worker crash · " + id
			waitInput(t, self, hint)
			w.waitRouting(id, func(row map[string]any) bool { return row["reply_state"] == "sent" })
			requireSubset(t, w.routingRows()[0], map[string]any{"timeout_state": "not_attempted", "reply_state": "sent"})
			if self.inputLines(hint) != 1 {
				t.Fatal("hint repeated")
			}
			// Neither the crash nor the later binding resends the request.
			noRequests(t, self, recipient)
			requireSubset(t, caller.jsonCommand("result", id), map[string]any{"response": "late answer"})
		})
	})

	// Ported: queues an offline recipient, emits a bounded timeout hint and
	// never re-wakes after binding.
	t.Run("offline timeout hint", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			writeFixture(t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
			caller, self, base := w.agentWorld(nil)
			caller.jsonCommand("name", "sender")
			w.bindOfflineRecipient(base, self.server)
			result := caller.jsonCommand("talk", "offline", "kept offline", "--timeout", "1")
			requireSubset(t, result, map[string]any{"status": "queued", "offline": true, "target": "offline"})
			id := result["requestId"].(string)
			// A waiting sender to an offline recipient keeps its observer.
			observer := w.observerPID(id)
			w.waitRouting(id, func(row map[string]any) bool { return row["timeout_state"] == "sent" })
			w.waitObserverGone(observer)
			requireMissing(t, w.observerLog(id))
			waitInput(t, self, "▚ … offline · kept offline · no reply yet · 1s · "+w.binary+" result "+id[4:12])
			recipient := w.mockAgent(base, self.server, nil)
			recipientCaller := recipient.caller(base)
			recipientCaller.jsonCommand("name", "offline")
			incoming := caller.jsonCommand("x", "listen", "--identity", "offline", "--timeout", "100ms", "--debounce", "1ms")
			if items, _ := incoming["items"].([]any); len(items) != 1 {
				t.Fatalf("incoming %v", incoming)
			}
			requireSubset(t, recipientCaller.jsonCommand("whoami", "--context"), map[string]any{"bound": true, "incoming.count": float64(1)})
			requireSubset(t, w.routingRows()[0], map[string]any{"wake_state": "unavailable", "reply_state": "not_attempted"})
			noRequests(t, self, recipient)
		})
	})
}

// SessionEnd makes the retained shell unavailable. A fresh plain Codex
// process can receive new work but must not receive the offline request.
func TestSessionRoutingProcessRestart(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		writeFixture(t, w.config, `{"notifications":{"replyBatchWindowMs":0,"typingQuietMs":0}}`)
		p := w.providerScenario()
		sender := p.owner()
		sender.jsonCommand("name", "sender")
		pane, home := p.shell(), t.TempDir()
		hook := func(event string) map[string]any {
			return map[string]any{"args": []string{"__hook", "codex"}, "input": map[string]any{"hook_event_name": event, "session_id": probeOldSession, "source": "startup", "reason": "other"}}
		}
		scenario, report := p.writeScenario("ended", []map[string]any{{"args": []string{"name", "receiver", "-s", "--json"}}, hook("SessionStart"), hook("SessionEnd")})
		endedLog := strings.TrimSuffix(report, ".json") + ".log"
		p.typeCommand(pane, p.paneEnv(home), endedLog, p.runtime["codex"], w.executable, scenario, report)
		if p.exitStatus(endedLog) != "0" {
			t.Fatal(string(mustRead(t, endedLog)))
		}
		results := readScenarioReport(t, report)
		if len(results) != 3 {
			t.Fatal(results)
		}
		for _, r := range results {
			if r.Code == nil || *r.Code != 0 {
				t.Fatal(r)
			}
		}
		requireSubset(t, sender.jsonCommand("talk", "receiver", "DO_NOT_PASTE_OLD", "--timeout", "1"), map[string]any{"status": "queued", "offline": true})
		if strings.Contains(p.server.Run("capture-pane", "-p", "-t", pane), "DO_NOT_PASTE_OLD") {
			t.Fatal("offline request reached the shell")
		}
		scenario, report = p.writeScenario("restarted", []map[string]any{})
		log := strings.TrimSuffix(report, ".json") + ".log"
		p.typeCommand(pane, p.paneEnv(home), log, p.runtime["codex"], w.executable, scenario, report, "--listen")
		waitWithin(t, 5*time.Second, "fresh runtime", func() bool { _, err := os.Stat(report); return err == nil })
		requireSubset(t, sender.jsonCommand("talk", "receiver", "FRESH_ONLY", "--detach"), map[string]any{"status": "sent", "pane": pane})
		input := strings.TrimSuffix(report, ".json") + ".input.json"
		waitWithin(t, 5*time.Second, "fresh runtime paste", func() bool { _, err := os.Stat(input); return err == nil })
		lines := jsonValue(t, mustRead(t, input)).([]any)
		if !slices.Contains(lines, any("FRESH_ONLY")) || strings.Contains(fmt.Sprint(lines), "DO_NOT_PASTE_OLD") {
			t.Fatal(lines)
		}
		if p.exitStatus(log) != "0" {
			t.Fatal(string(mustRead(t, log)))
		}
		if rows := w.routingRows(); len(rows) != 2 || rows[0]["wake_state"] != "unavailable" || rows[1]["wake_state"] != "sent" {
			t.Fatal(rows)
		}
	})
}
