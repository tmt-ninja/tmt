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

var receiptShape = regexp.MustCompile(`^v2_[A-Za-z0-9_-]{22}$`)

// talkAttempts is request-state-oracle requestAttempts with the columns the
// talk-completion scenarios read.
func (w *cliProcessWorld) talkAttempts() []map[string]any {
	w.t.Helper()
	return w.rows(`SELECT request_id, message_text, message_bytes, status, wait_active, route_kind, wake_state,
		inject_preamble, originator_kind, originator_identity_id, recipient_identity_id FROM request_attempts ORDER BY request_id`)
}

func (w *cliProcessWorld) identityID(name string) string {
	w.t.Helper()
	rows := w.rows("SELECT id FROM identities WHERE name = '" + name + "'")
	if len(rows) != 1 {
		w.t.Fatalf("identity %s: %v", name, rows)
	}
	return rows[0]["id"].(string)
}

func (w *cliProcessWorld) preambleCount(identity string) any {
	w.t.Helper()
	rows := w.rows("SELECT reserved_count FROM preamble_counters WHERE identity_id = '" + identity + "'")
	if len(rows) != 1 {
		w.t.Fatalf("preamble counters %v", rows)
	}
	return rows[0]["reserved_count"]
}

// outsideResult is `result <id> --json` without a tmux context.
func (w *cliProcessWorld) outsideResult(id string) map[string]any {
	w.t.Helper()
	return w.outside().jsonCommand("result", id)
}

// requireReceipt checks the frame's compact v2 receipt for id.
func (m *mockAgent) requireReceipt(id string) string {
	m.t.Helper()
	receipt := m.file(id + ".receipt")
	if !receiptShape.MatchString(receipt) || len(receipt) != 25 {
		m.t.Fatalf("receipt %q for %s", receipt, id)
	}
	return receipt
}

// Ported: public talk completion and observer lifecycle (talk-completion.e2e).
func TestTalkCompletionProcess(t *testing.T) {
	t.Parallel()
	// Ported: keeps human completed, detached and timeout output correlated
	// with the durable request and exact final.
	for _, mode := range []string{"completed", "detached", "timeout"} {
		t.Run("human "+mode, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				const text = "  human final\r\nsecond line  "
				body := filepath.Join(w.sandbox, "body")
				writeFixture(t, body, text)
				settings := map[string]string{"MOCK_BODY": body}
				if mode != "completed" {
					settings["MOCK_GATE"] = "1"
				}
				caller, agent := talkWorld(t, w, settings)
				pane := agent.pane
				args := []string{"talk", pane, "human-" + mode, "--no-preamble", "--timeout", "8"}
				switch mode {
				case "detached":
					args = []string{"talk", pane, "human-" + mode, "--no-preamble", "--detach"}
				case "timeout":
					args[5] = "1"
				}
				result := caller.run(args...)
				attempts := w.talkAttempts()
				if len(attempts) != 1 {
					t.Fatalf("attempts %v", attempts)
				}
				id := attempts[0]["request_id"].(string)
				requireSubset(t, attempts[0], map[string]any{"message_text": "human-" + mode, "status": "sent", "wait_active": int64(0)})
				hint := "hint: retrieve it later with " + w.binary + " result " + id + "\n"
				var wantOut, wantErr string
				wantCode := 0
				switch mode {
				case "completed":
					wantOut = "✓ Completed request " + id + " for " + pane + " (" + pane + ")\n" + text + "\n" + hint
				case "detached":
					wantOut = "✓ Sent request " + id + " to " + pane + " (" + pane + ")\n" + hint
				case "timeout":
					wantCode = 4
					wantErr = "error: Timed out waiting for " + pane + " after 1s\nhint: Inspect with '" + w.binary + " result " + id +
						"' and '" + w.binary + " check " + pane + "' before deciding whether to retry\n"
				}
				if result.ExitCode != wantCode || string(result.Stdout) != wantOut || string(result.Stderr) != wantErr {
					t.Fatalf("exit %d stdout %q stderr %q\nwant %d %q %q", result.ExitCode, result.Stdout, result.Stderr, wantCode, wantOut, wantErr)
				}
				if mode != "completed" {
					if agent.has("submitted", "") {
						t.Fatal("submitted before release")
					}
					agent.waitEvent("request", id)
					agent.release(id + ".release")
				}
				agent.waitEvent("submitted", id)
				requireSubset(t, caller.outsideResult(id), map[string]any{"requestId": id, "status": "completed",
					"response": text, "bodyBytes": float64(len(text))})
			})
		})
	}

	// Ported: returns the exact empty, whitespace and Unicode nested reply,
	// with the frame's compact receipt and the complete result document. Only
	// --message can send an empty one.
	for _, c := range []struct{ name, body, input string }{
		{"empty", "", "message"},
		{"whitespace", " \t  \n\r\n ", "stdin"},
		{"unicode-and-marker", "\uFEFF日本語🙂\x00\r\nRESPONSE-END-fake-marker", "stdin"},
	} {
		t.Run("exact nested reply "+c.name, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				body := filepath.Join(w.sandbox, "body")
				writeFixture(t, body, c.body)
				caller, agent := talkWorld(t, w, map[string]string{"MOCK_BODY": body, "MOCK_INPUT": c.input})
				code, talk := caller.talkTo(agent, "exact native reply", "--timeout", "8")
				id, _ := talk["requestId"].(string)
				if code != 0 || talk["status"] != "completed" || talk["response"] != c.body || talk["bodyBytes"] != float64(len(c.body)) || !requestIDShape.MatchString(id) {
					t.Fatalf("talk exit %d %v", code, talk)
				}
				agent.requireReceipt(id)
				if agent.file(id+".message") != "exact native reply" {
					t.Fatalf("message %q", agent.file(id+".message"))
				}
				agent.waitEvent("submitted", id)
				requireJSONEqual(t, "result", caller.outsideResult(id), map[string]any{"status": "completed", "requestId": id,
					"response": c.body, "bodyBytes": float64(len(c.body)), "submittedAtMs": talk["submittedAtMs"]})
			})
		})
	}

	// Ported: supports detach followed by storage-only result through the
	// nested reply.
	t.Run("detach then storage-only result", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const text = "detached 日本語\r\nreply"
			body := filepath.Join(w.sandbox, "body")
			writeFixture(t, body, text)
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_BODY": body})
			code, sent := caller.talkTo(agent, "detached native request", "--detach")
			id, _ := sent["requestId"].(string)
			if _, has := sent["response"]; code != 0 || has || sent["status"] != "sent" || !requestIDShape.MatchString(id) ||
				sent["target"] != agent.pane || sent["pane"] != agent.pane {
				t.Fatalf("detach exit %d %v", code, sent)
			}
			agent.waitEvent("request", id)
			agent.requireReceipt(id)
			agent.waitEvent("submitted", id)
			requireSubset(t, caller.outsideResult(id), map[string]any{"status": "completed", "requestId": id,
				"response": text, "bodyBytes": float64(len(text))})
		})
	})

	// Ported: returns timeout while retaining a late final for result, and
	// interrupts only the observer, releasing its wait, before a late final.
	for _, stop := range []string{"timeout", "interrupt"} {
		t.Run("late final after "+stop, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				text := "late native final"
				if stop == "interrupt" {
					text = "late final after SIGINT"
				}
				body := filepath.Join(w.sandbox, "body")
				writeFixture(t, body, text)
				caller, agent := talkWorld(t, w, map[string]string{"MOCK_BODY": body, "MOCK_GATE": "1"})
				var id string
				if stop == "timeout" {
					code, doc := caller.talkTo(agent, "native timeout request", "--timeout", "1")
					requireTimeout(t, code, doc)
					if _, has := doc["response"]; has {
						t.Fatalf("timeout %v", doc)
					}
					id = doc["requestId"].(string)
					agent.waitEvent("request", id)
					agent.requireReceipt(id)
				} else {
					run := caller.startCLI("--json", "talk", agent.pane, "native interrupt request", "--no-preamble", "--timeout", "20")
					id = agent.requestFor("native interrupt request")
					w.waitAttempts(func(rows []map[string]any) bool { return len(rows) == 1 && rows[0]["status"] == "sent" })
					run.interrupt()
					if code, doc := run.wait(); code != 1 || doc["requestId"] != id || field(doc, "error.code") != "INTERRUPTED" {
						t.Fatalf("interrupt exit %d %v", code, doc)
					}
				}
				w.waitAttempts(func(rows []map[string]any) bool {
					return len(rows) == 1 && rows[0]["status"] == "sent" && rows[0]["wait_active"] == int64(0)
				})
				if agent.has("submitted", id) || agent.file(id+".reply") != "" {
					t.Fatalf("reply started before release: %q", agent.events())
				}
				agent.release(id + ".release")
				agent.waitEvent("submitted", id)
				requireSubset(t, caller.outsideResult(id), map[string]any{"status": "completed", "requestId": id,
					"response": text, "bodyBytes": float64(len(text))})
			})
		})
	}

	// Ported: delivers a compact v2 receipt and retrieves a manually
	// submitted result.
	t.Run("manual reply with compact receipt", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const original, text = "receipt guidance request", "manual native final"
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_MODE": "silent"})
			_, sent := caller.talkTo(agent, original, "--detach")
			id := sent["requestId"].(string)
			agent.waitEvent("silent", id)
			receipt := agent.requireReceipt(id)
			if got, want := agent.file(id+".command"), " reply "+id+" --receipt "+receipt+" --message <text>"; !strings.HasSuffix(got, want) ||
				!strings.HasPrefix(got, w.binary+" reply ") {
				t.Fatalf("frame command %q", got)
			}
			requireSubset(t, w.talkAttempts()[0], map[string]any{"message_text": original, "status": "sent", "wait_active": int64(0)})
			reply := caller.outside().jsonCommand("reply", id, "--receipt", receipt, "--message", text)
			requireSubset(t, reply, map[string]any{"status": "submitted", "requestId": id, "bodyBytes": float64(len(text))})
			requireSubset(t, caller.outsideResult(id), map[string]any{"status": "completed", "requestId": id,
				"response": text, "bodyBytes": float64(len(text)), "submittedAtMs": reply["submittedAtMs"]})
		})
	})

	// Ported: preserves the original prompt while preamble and bang
	// protection affect only delivery.
	t.Run("preamble and bang protection", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const original = "if (!ready) { return; }"
			const protected = "if (！ready) { return; }"
			// The mock joins non-empty lines, so the preamble's blank
			// separator is not part of the recorded message.
			const delivered = "[SYSTEM: Review before answering.]\n" + protected
			caller, agent := talkWorld(t, w, nil)
			caller.jsonCommand("name", "NativeCaller", "-s")
			caller.jsonCommand("add", agent.pane, "NativePeer")
			caller.jsonCommand("preamble", "set", "NativePeer", "Review before answering.")
			caller.jsonCommand("role", "set", "ROLE_MUST_NOT_BE_INJECTED", "--identity", "NativePeer")
			talk := caller.jsonCommand("talk", "NativePeer", original, "--timeout", "8")
			id := talk["requestId"].(string)
			agent.requireReceipt(id)
			if got := agent.file(id + ".message"); got != delivered || talk["response"] != "mock-agent response: "+delivered {
				t.Fatalf("delivered %q, talk %v", got, talk)
			}
			callerID, peerID := w.identityID("NativeCaller"), w.identityID("NativePeer")
			if callerID == peerID {
				t.Fatal("caller and peer share an identity")
			}
			attempt := func(id string) map[string]any {
				for _, row := range w.talkAttempts() {
					if row["request_id"] == id {
						return row
					}
				}
				t.Fatalf("no attempt %s", id)
				return nil
			}
			requireSubset(t, attempt(id), map[string]any{"message_text": original, "message_bytes": int64(len(original)),
				"originator_kind": "verified", "inject_preamble": int64(1), "wait_active": int64(0), "status": "queued",
				"route_kind": "inbox", "wake_state": "sent", "originator_identity_id": callerID, "recipient_identity_id": peerID})
			if got := w.preambleCount(peerID); got != int64(1) {
				t.Fatalf("preamble count %v", got)
			}
			// A raw stable pane resolves the same bound identity and cadence
			// owner; the default cadence does not inject again.
			direct := caller.jsonCommand("talk", agent.pane, original, "--timeout", "8")
			directID := direct["requestId"].(string)
			if !reflect.DeepEqual(direct["identity"], map[string]any{"name": "NativePeer", "canonicalName": "nativepeer"}) ||
				agent.file(directID+".message") != protected || direct["response"] != "mock-agent response: "+protected {
				t.Fatalf("direct %v, delivered %q", direct, agent.file(directID+".message"))
			}
			requireSubset(t, attempt(directID), map[string]any{"recipient_identity_id": peerID, "inject_preamble": int64(0), "message_text": original})
			if got := w.preambleCount(peerID); got != int64(2) {
				t.Fatalf("preamble count %v", got)
			}
		})
	})

	// Ported: honors an explicit offline originator and rejects a missing
	// one before sending.
	t.Run("explicit offline originator", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, nil)
			caller.jsonCommand("name", "NativeCaller", "-s")
			caller.jsonCommand("identity", "create", "OfflineOriginator")
			caller.preflightError(3, "NAME_NOT_FOUND", "talk", agent.pane, "missing originator must not send",
				"--identity", "DoesNotExist", "--no-preamble", "--detach")
			if rows := w.talkAttempts(); len(rows) != 0 || agent.inputLines("missing originator must not send") != 0 {
				t.Fatalf("missing originator sent: %v %q", rows, agent.file("input"))
			}
			sent := caller.jsonCommand("talk", agent.pane, "explicit offline originator", "--identity", "OfflineOriginator", "--no-preamble", "--timeout", "8")
			id := sent["requestId"].(string)
			agent.requireReceipt(id)
			if agent.file(id+".message") != "explicit offline originator" || sent["response"] != "mock-agent response: explicit offline originator" {
				t.Fatalf("talk %v", sent)
			}
			originator := w.identityID("OfflineOriginator")
			if originator == w.identityID("NativeCaller") {
				t.Fatal("originator is the caller")
			}
			requireSubset(t, w.talkAttempts()[0], map[string]any{"originator_kind": "explicit", "originator_identity_id": originator,
				"recipient_identity_id": nil, "status": "sent", "wait_active": int64(0)})
		})
	})

	// Ported: keeps json, human and forced overlapping requests correlated
	// with appropriate warnings.
	for _, mode := range []string{"json", "human", "forced"} {
		t.Run("overlapping "+mode, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				caller, agent := talkWorld(t, w, map[string]string{"MOCK_GATE": "1"})
				slow := caller.startCLI("--json", "talk", agent.pane, "native slow overlap", "--no-preamble", "--timeout", "8")
				slowID := agent.requestFor("native slow overlap")
				var flags []string
				switch mode {
				case "json":
					flags = []string{"--json"}
				case "forced":
					flags = []string{"--force"}
				}
				fast := caller.startCLI(append(flags, "talk", agent.pane, "native fast overlap", "--no-preamble", "--timeout", "8")...)
				fastID := agent.requestFor("native fast overlap")
				if slowID == fastID {
					t.Fatal("one request ID for both")
				}
				w.waitAttempts(func(rows []map[string]any) bool {
					return countRows(rows, func(row map[string]any) bool {
						return row["status"] == "sent" && row["wait_active"] == int64(1)
					}) == 2
				})
				agent.release(fastID + ".release")
				agent.waitEvent("submitted", fastID)
				if agent.has("submitted", slowID) {
					t.Fatal("slow submitted before release")
				}
				<-fast.done
				stdout, stderr := fast.stdout.String(), fast.stderr.String()
				if code := fast.cmd.ProcessState.ExitCode(); code != 0 {
					t.Fatalf("fast exit %d %q %q", code, stdout, stderr)
				}
				const fastResponse = "mock-agent response: native fast overlap"
				if mode == "json" {
					doc := jsonValue(t, []byte(stdout)).(map[string]any)
					requireSubset(t, doc, map[string]any{"status": "completed", "requestId": fastID, "response": fastResponse})
				} else if want := "✓ Completed request " + fastID + " for " + agent.pane + " (" + agent.pane + ")\n" + fastResponse + "\n"; !strings.Contains(stdout, want) {
					t.Fatalf("fast stdout %q", stdout)
				}
				wantErr := ""
				if mode == "human" {
					wantErr = fmt.Sprintf("warning: Another recent request exists for '%s' (id: %s). Input processing is not serialized; durable results remain associated by request ID\n", agent.pane, slowID)
				}
				if stderr != wantErr {
					t.Fatalf("fast stderr %q, want %q", stderr, wantErr)
				}
				agent.release(slowID + ".release")
				agent.waitEvent("submitted", slowID)
				if code, doc := slow.wait(); code != 0 || doc["status"] != "completed" || doc["requestId"] != slowID ||
					doc["response"] != "mock-agent response: native slow overlap" {
					t.Fatalf("slow exit %d %v", code, doc)
				}
				for _, row := range w.talkAttempts() {
					if row["status"] != "sent" || row["wait_active"] != int64(0) {
						t.Fatalf("attempt %v", row)
					}
				}
			})
		})
	}

	// Ported: reports ambiguous paste without replaying talk input.
	t.Run("ambiguous paste", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const original = "ambiguous! send"
			caller, agent := talkWorld(t, w, map[string]string{"MOCK_MODE": "silent"})
			traced, trace := traceTmux(t, caller)
			traced.env = maps.Clone(traced.env)
			traced.env["TMT_TEST_TRANSPORT_FAULT"] = "paste"
			result := traced.run("talk", agent.pane, original, "--no-preamble", "--detach", "--json")
			doc := w.documentOf(result, nil)
			id, _ := doc["requestId"].(string)
			if result.ExitCode != 1 || len(result.Stderr) != 0 || field(doc, "error.code") != "DELIVERY_UNCERTAIN" || field(doc, "error.stage") != "paste" {
				t.Fatalf("talk %+v %v", result, doc)
			}
			waitForPrivateFake(t, w.ctx, func() (bool, error) { return agent.inputLines("ambiguous！ send") > 0, nil })
			if n := agent.inputLines("ambiguous！ send"); n != 1 {
				t.Fatalf("protected input seen %d times: %q", n, agent.file("input"))
			}
			var transport []string
			for _, line := range trace.invocations() {
				switch name, _, _ := strings.Cut(line, "\t"); name {
				case "set-buffer", "paste-buffer", "send-keys", "fault-after":
					transport = append(transport, name)
				}
			}
			if want := []string{"set-buffer", "paste-buffer", "fault-after"}; !reflect.DeepEqual(transport, want) {
				t.Fatalf("transport %q", transport)
			}
			if agent.has("submitted", "") || agent.file(id+".reply") != "" {
				t.Fatalf("events %q", agent.events())
			}
			requireSubset(t, w.talkAttempts()[0], map[string]any{"request_id": id, "status": "uncertain", "wait_active": int64(0), "message_text": original})
		})
	})
}
