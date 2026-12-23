package cli

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var requestIDShape = regexp.MustCompile(`^req_[0-9a-f-]+$`)

// talkWorld is a caller in a cat pane and a mock agent pane on its server.
func talkWorld(t *testing.T, w *cliProcessWorld, settings map[string]string) (*cliProcessWorld, *mockAgent) {
	t.Helper()
	caller, server := w.catCaller()
	return caller, w.mockAgent(caller, server, settings)
}

// talkTo runs one foreground talk to the agent pane and returns its exit
// code and document.
func (w *cliProcessWorld) talkTo(agent *mockAgent, message string, extra ...string) (int, map[string]any) {
	w.t.Helper()
	// start bounds stdout at 4 MiB: a one-megabyte body is longer once
	// JSON-escaped than run's bound.
	result, err := w.start(w.sandbox, nil, nil, append([]string{"--json", "talk", agent.pane, message, "--no-preamble"}, extra...)...)
	if err != nil || result.Truncated || len(result.Stderr) != 0 {
		w.t.Fatalf("talk %+v stderr %q (%v)", result.ExitCode, result.Stderr, err)
	}
	return result.ExitCode, w.documentOf(result, nil)
}

func requireTimeout(t *testing.T, code int, doc map[string]any) {
	t.Helper()
	if code != 4 || doc["status"] != "timeout" || field(doc, "error.code") != "TIMEOUT" {
		t.Fatalf("want timeout, got exit %d %v", code, doc)
	}
}

// Ported: TMT-39 durable talk contract (durable-talk.e2e).
func TestDurableTalkProcess(t *testing.T) {
	t.Parallel()
	t.Run("quiet confirmation reaches a waiting talk", func(t *testing.T) {
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_MODE": "silent"})
			run := caller.startCLI("--json", "talk", agent.pane, "Confirm", "--no-preamble", "--timeout", "8")
			id := agent.requestFor("Confirm")
			agent.waitEvent("silent", id)
			requireSubset(t, w.talkAttempts()[0], map[string]any{"wait_active": int64(1)})
			reply := caller.outside().jsonCommand("reply", id, "--receipt", agent.requireReceipt(id), "--quiet", "--message", "Done")
			code, got := run.wait()
			if code != 0 {
				t.Fatalf("talk: %d %v", code, got)
			}
			requireSubset(t, got, map[string]any{"requestId": id, "response": "Done", "submittedAtMs": reply["submittedAtMs"]})
		})
	})
	// Ported: returns the exact empty, whitespace and structured Unicode
	// response body. Only --message can send an empty one.
	for _, c := range []struct{ name, body, input string }{
		{"empty", "", "message"},
		{"whitespace", " \t  \n\r\n ", "stdin"},
		{"structured-unicode", "\uFEFF日本語🙂\x00\r\nRESPONSE-END-fake-marker", "stdin"},
	} {
		t.Run("exact body "+c.name, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				body := filepath.Join(w.sandbox, "body")
				writeFixture(t, body, c.body)
				caller, agent := talkWorld(t, w, map[string]string{"MOCK_BODY": body, "MOCK_INPUT": c.input})
				code, doc := caller.talkTo(agent, "exact body request", "--timeout", "8")
				id, _ := doc["requestId"].(string)
				if code != 0 || doc["status"] != "completed" || doc["response"] != c.body ||
					doc["bodyBytes"] != float64(len(c.body)) || !requestIDShape.MatchString(id) {
					t.Fatalf("talk exit %d %v", code, doc)
				}
				agent.waitEvent("submitted", id)
				if reply := agent.replyDocument(id + ".reply"); reply["bodyBytes"] != float64(len(c.body)) || reply["submittedAtMs"] != doc["submittedAtMs"] {
					t.Fatalf("reply %v, talk %v", reply, doc)
				}
			})
		})
	}

	// Ported: submits an exact Unicode and whitespace body through the
	// inline public reply.
	t.Run("inline public reply", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const text = "  日本語🙂\t\nline two  \r\n"
			body := filepath.Join(w.sandbox, "body")
			writeFixture(t, body, text)
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_BODY": body, "MOCK_INPUT": "message"})
			code, doc := caller.talkTo(agent, "inline public reply request", "--timeout", "8")
			id, _ := doc["requestId"].(string)
			if code != 0 || doc["status"] != "completed" || doc["response"] != text || doc["bodyBytes"] != float64(len(text)) {
				t.Fatalf("talk exit %d %v", code, doc)
			}
			agent.waitEvent("submitted", id)
			requireSubset(t, caller.jsonCommand("result", id), map[string]any{"status": "completed", "requestId": id,
				"response": text, "bodyBytes": float64(len(text)), "submittedAtMs": doc["submittedAtMs"]})
		})
	})

	// Ported: accepts the exact one-megabyte UTF-8 boundary and rejects one
	// byte over it.
	t.Run("one megabyte boundary", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			boundary := strings.Repeat("🙂", 1<<20/4)
			for _, c := range []struct {
				text string
				over bool
			}{{boundary, false}, {boundary + "a", true}} {
				body := filepath.Join(w.t.TempDir(), "body")
				writeFixture(t, body, c.text)
				caller, agent := talkWorld(t, w, map[string]string{"MOCK_BODY": body})
				if !c.over {
					code, doc := caller.talkTo(agent, "one megabyte", "--timeout", "8")
					if code != 0 || doc["response"] != boundary || doc["bodyBytes"] != float64(1<<20) {
						t.Fatalf("boundary exit %d, %d bytes", code, len(fmt.Sprint(doc["response"])))
					}
					agent.waitEvent("submitted", doc["requestId"].(string))
					continue
				}
				code, doc := caller.talkTo(agent, "oversize body", "--timeout", "2")
				requireTimeout(t, code, doc)
				id := doc["requestId"].(string)
				if !agent.has("failure", id) || field(agent.replyDocument(id+".reply"), "error.code") != "RESPONSE_INPUT_TOO_LARGE" || agent.has("submitted", id) {
					t.Fatalf("oversize events %q reply %q", agent.events(), agent.file(id+".reply"))
				}
			}
		})
	})

	// Ported: supports detach followed by result without confusing
	// submission with task completion.
	t.Run("detach then result", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_GATE": "1"})
			code, sent := caller.talkTo(agent, "detached request", "--detach")
			id, _ := sent["requestId"].(string)
			if code != 0 || sent["status"] != "sent" || id == "" {
				t.Fatalf("detach exit %d %v", code, sent)
			}
			agent.waitEvent("request", id)
			agent.release(id + ".release")
			agent.waitEvent("submitted", id)
			const response = "mock-agent response: detached request"
			requireSubset(t, caller.jsonCommand("result", id), map[string]any{"status": "completed", "requestId": id,
				"response": response, "bodyBytes": float64(len(response))})
		})
	})

	// Ported: refuses --inbox and always notifies a bound recipient (#4302).
	t.Run("inbox refused and bound recipient notified", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, nil)
			bound := *caller
			bound.env = maps.Clone(caller.env)
			bound.env["TMUX_PANE"] = agent.pane
			bound.jsonCommand("name", "Alice")
			for _, args := range [][]string{
				{"talk", "Alice", "must reach the pane", "--inbox", "--detach"},
				{"room", "send", "Design", "hello", "--inbox"},
			} {
				message := bound.preflightError(1, "USAGE_ERROR", args...)
				if !strings.Contains(message, "unexpected argument '--inbox'") {
					t.Fatalf("%q: %s", args, message)
				}
			}
			if rows := w.requestAttemptRows(); len(rows) != 0 || agent.has("submitted", "") {
				t.Fatalf("refused commands stored %v, events %q", rows, agent.events())
			}
			sent := bound.jsonCommand("talk", "Alice", "reaches the pane", "--no-preamble", "--detach")
			if _, has := sent["notification"]; sent["status"] != "sent" || has {
				t.Fatalf("talk %v", sent)
			}
			agent.waitEvent("submitted", sent["requestId"].(string))
		})
	})

	// Ported: makes a late reply available after the observer times out.
	t.Run("late reply after timeout", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_GATE": "1"})
			code, doc := caller.talkTo(agent, "late request", "--timeout", "1")
			requireTimeout(t, code, doc)
			id := doc["requestId"].(string)
			agent.release(id + ".release")
			agent.waitEvent("submitted", id)
			requireSubset(t, caller.jsonCommand("result", id), map[string]any{"status": "completed",
				"response": "mock-agent response: late request"})
		})
	})

	// Ported: records a fake marker as non-terminal output without a
	// durable submission.
	t.Run("fake marker", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_MODE": "fake-marker"})
			code, doc := caller.talkTo(agent, "fake marker request", "--timeout", "1")
			requireTimeout(t, code, doc)
			id := doc["requestId"].(string)
			if agent.requestFor("fake marker request") != id || !agent.has("fake-marker", id) || agent.has("submitted", "") {
				t.Fatalf("events %q", agent.events())
			}
		})
	})

	// Ported: correlates same-pane concurrent replies when the fast reply
	// commits first, with and without the slow reply child held open.
	for _, hold := range []bool{false, true} {
		t.Run(fmt.Sprintf("same-pane concurrent replies held-%t", hold), func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				settings := map[string]string{"MOCK_GATE": "1"}
				if hold {
					settings["MOCK_HOLD"] = "1"
				}
				caller, agent := talkWorld(t, w, settings)
				slow := caller.startCLI("--json", "talk", agent.pane, "slow same pane", "--no-preamble", "--timeout", "8")
				slowID := agent.requestFor("slow same pane")
				fast := caller.startCLI("--json", "talk", agent.pane, "fast same pane", "--no-preamble", "--timeout", "8")
				fastID := agent.requestFor("fast same pane")
				if hold {
					agent.release(fastID + ".closed")
				}
				agent.release(fastID + ".release")
				agent.waitEvent("submitted", fastID)
				agent.release(slowID + ".release")
				for _, c := range []struct {
					run      *runningCLI
					id, text string
				}{{slow, slowID, "slow same pane"}, {fast, fastID, "fast same pane"}} {
					if code, doc := c.run.wait(); code != 0 || doc["requestId"] != c.id || doc["response"] != "mock-agent response: "+c.text {
						t.Fatalf("%s exit %d %v", c.text, code, doc)
					}
				}
				if hold {
					// The slow reply committed and talk returned while the
					// mock had not yet recorded the submission.
					agent.waitEvent("committed", slowID)
					if agent.has("submitted", slowID) {
						t.Fatal("slow submission recorded before its reply closed")
					}
					agent.release(slowID + ".closed")
				}
				agent.waitEvent("submitted", slowID)
				var order []string
				for _, line := range agent.events() {
					if name, id, _ := strings.Cut(line, " "); name == "submitted" {
						order = append(order, agent.file(id+".body"))
					}
				}
				if want := []string{"mock-agent response: fast same pane", "mock-agent response: slow same pane"}; !reflect.DeepEqual(order, want) {
					t.Fatalf("submissions %q", order)
				}
			})
		})
	}

	// Ported: accepts an identical public reply retry without resubmitting a
	// different body; also the ack-loss retry of the causal-records case.
	t.Run("identical reply retry", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_AFTER": "retry"})
			code, doc := caller.talkTo(agent, "identical retry request", "--timeout", "8")
			id, _ := doc["requestId"].(string)
			if code != 0 {
				t.Fatalf("talk exit %d %v", code, doc)
			}
			agent.waitEvent("retry", id)
			first, retry := agent.replyDocument(id+".reply"), agent.replyDocument(id+".retry")
			if first["submittedAtMs"] != retry["submittedAtMs"] || first["bodyBytes"] != retry["bodyBytes"] ||
				first["submittedAtMs"] != doc["submittedAtMs"] || retry["status"] != "submitted" {
				t.Fatalf("reply %v retry %v talk %v", first, retry, doc)
			}
		})
	})

	// Ported: surfaces a failed submission without a success summary.
	t.Run("failed submission", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_AFTER": "wrong-id"})
			code, doc := caller.talkTo(agent, "failed submission request", "--timeout", "1")
			requireTimeout(t, code, doc)
			id := doc["requestId"].(string)
			if !agent.has("failure", id) || field(agent.replyDocument(id+".reply"), "error.code") != "RESPONSE_REQUEST_NOT_FOUND" || agent.has("submitted", id) {
				t.Fatalf("events %q reply %q", agent.events(), agent.file(id+".reply"))
			}
		})
	})

	// Ported: the conflict row of "records accepted reply, retry, conflict,
	// ack loss, and summary failure causally".
	t.Run("conflicting second reply", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_AFTER": "conflict"})
			code, doc := caller.talkTo(agent, "conflict request", "--timeout", "8")
			id, _ := doc["requestId"].(string)
			if code != 0 || doc["response"] != "mock-agent response: conflict request" {
				t.Fatalf("talk exit %d %v", code, doc)
			}
			agent.waitEvent("conflict", id)
			if field(agent.replyDocument(id+".conflict"), "error.code") != "RESPONSE_CONFLICT" || agent.count("submitted", id) != 1 {
				t.Fatalf("conflict %q events %q", agent.file(id+".conflict"), agent.events())
			}
			requireSubset(t, caller.jsonCommand("result", id), map[string]any{"response": "mock-agent response: conflict request"})
		})
	})

	// Ported: #4207 asks the recipient to reply once and not to repeat the
	// answer in its pane.
	t.Run("one answer guidance", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, nil)
			code, doc := caller.talkTo(agent, "one question", "--timeout", "8")
			id, _ := doc["requestId"].(string)
			if code != 0 || doc["status"] != "completed" || doc["response"] != "mock-agent response: one question" {
				t.Fatalf("talk exit %d %v", code, doc)
			}
			agent.waitEvent("submitted", id)
			const guidance = "Reply with the command above (add --quiet if you only confirm); chat output does not answer it."
			waitForPrivateFake(t, w.ctx, func() (bool, error) { return agent.file(id+".guidance") != "", nil })
			if got := agent.file(id + ".guidance"); got != guidance || agent.count("submitted", id) != 1 {
				t.Fatalf("guidance %q events %q", got, agent.events())
			}
		})
	})
}
