package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Ported from typescript/test/native/response.test.ts: reply and result
// through the built executable of each arm against attempts seeded by the
// response fixture, with every refusal checked against unchanged rows.

func (w *cliProcessWorld) initializeSchema() {
	w.t.Helper()
	w.requireJSONOf(`{"identities":[]}`, "identity", "list")
}

func (w *cliProcessWorld) must(result ports.Bounded, err error) ports.Bounded {
	w.t.Helper()
	if err != nil || result.Truncated || result.Signal != 0 {
		w.t.Fatalf("%+v (%v)", result, err)
	}
	return result
}

func (w *cliProcessWorld) reply(seeded seededResponse, receipt string, source ...string) ports.Bounded {
	w.t.Helper()
	return w.run(append(append([]string{"reply", seeded.requestID, "--receipt", receipt}, source...), "--json")...)
}

func (w *cliProcessWorld) replyStdin(requestID, receipt string, stdin []byte) ports.Bounded {
	w.t.Helper()
	return w.must(w.start(w.sandbox, nil, stdin, "reply", requestID, "--receipt", receipt, "--stdin", "--json"))
}

func documentKeys(doc map[string]any) []string {
	keys := make([]string, 0, len(doc))
	for key := range doc {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// submitted is assertSubmitted: exit 0, empty stderr and exactly the four
// submission fields. bodyBytes < 0 skips the size check.
func (w *cliProcessWorld) submitted(result ports.Bounded, seeded seededResponse, bodyBytes int) float64 {
	w.t.Helper()
	var doc map[string]any
	if result.ExitCode != 0 || len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &doc) != nil ||
		doc["status"] != "submitted" || doc["requestId"] != seeded.requestID ||
		!slices.Equal(documentKeys(doc), []string{"bodyBytes", "requestId", "status", "submittedAtMs"}) {
		w.t.Fatalf("submission exit %d stdout %q stderr %q", result.ExitCode, result.Stdout, result.Stderr)
	}
	if _, ok := doc["submittedAtMs"].(float64); !ok {
		w.t.Fatalf("submission %v", doc)
	}
	if bodyBytes >= 0 && doc["bodyBytes"] != float64(bodyBytes) {
		w.t.Fatalf("bodyBytes %v, want %d", doc["bodyBytes"], bodyBytes)
	}
	return doc["submittedAtMs"].(float64)
}

// completed is assertCompleted with the exact document.
func (w *cliProcessWorld) completed(result ports.Bounded, seeded seededResponse, body string, submittedAtMs float64) {
	w.t.Helper()
	if len(result.Stderr) != 0 {
		w.t.Fatalf("stderr %q", result.Stderr)
	}
	w.requireJSONResult(result, encode(map[string]any{"status": "completed", "requestId": seeded.requestID,
		"response": body, "bodyBytes": len(body), "submittedAtMs": submittedAtMs}))
}

func (w *cliProcessWorld) result(requestID string) ports.Bounded {
	w.t.Helper()
	return w.must(w.start(w.sandbox, nil, nil, "result", requestID, "--json"))
}

func (w *cliProcessWorld) requireSnapshot(requestID string, want responseRows, what string) {
	w.t.Helper()
	if got := w.responseSnapshot(requestID); !reflect.DeepEqual(got, want) {
		w.t.Fatalf("%s changed rows:\n got %v\nwant %v", what, got, want)
	}
}

func TestResponseCommandProcessAuthorization(t *testing.T) {
	// Ported: preserves the immutable final for an identical or a different
	// reply through the output owner.
	for _, tc := range []struct {
		label, body string
		status      int
	}{{"identical reply", "first final", 0}, {"different reply", "another final", 5}} {
		t.Run(tc.label, func(t *testing.T) {
			forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				w.initializeSchema()
				seeded := w.seedResponse("owner-retry", seedOptions{})
				first := w.submitted(w.reply(seeded, seeded.compact, "--message", "first final"), seeded, -1)
				before := w.responseSnapshot(seeded.requestID)
				again := w.reply(seeded, seeded.compact, "--message", tc.body)
				if tc.status == 0 {
					if at := w.submitted(again, seeded, -1); at != first {
						t.Fatalf("submittedAtMs %v, first %v", at, first)
					}
				} else {
					w.errorOf(again, 5, "RESPONSE_CONFLICT")
				}
				w.requireSnapshot(seeded.requestID, before, "the retry")
			})
		})
	}
	// Ported: identifies an unwritable data directory before reply, result,
	// or talk effects.
	t.Run("unwritable data directory", func(t *testing.T) {
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			seeded := w.seedResponse("permission-retry", seedOptions{})
			before := w.responseSnapshot(seeded.requestID)
			reply := []string{"reply", seeded.requestID, "--receipt", seeded.compact, "--message", "exact retry body", "--json"}
			if err := os.Chmod(w.root, 0500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(w.root, 0700) })
			for _, args := range [][]string{reply, {"result", seeded.requestID, "--json"}, {"talk", "%14", "must not send", "--json"}} {
				message, _ := w.errorOf(w.run(args...), 1, "STORAGE_NOT_WRITABLE")["message"].(string)
				if !strings.Contains(message, w.root) || !strings.Contains(message, "sandbox") ||
					args[0] == "reply" && !strings.Contains(message, "Nothing was stored") ||
					args[0] == "talk" && !strings.Contains(message, "No message was sent") {
					t.Fatalf("%q: %q", args, message)
				}
			}
			if err := os.Chmod(w.root, 0700); err != nil {
				t.Fatal(err)
			}
			w.requireSnapshot(seeded.requestID, before, "the refused commands")
			if result := w.run(reply...); result.ExitCode != 0 {
				t.Fatalf("reply %+v %q", result, result.Stdout)
			}
			if response := w.responseSnapshot(seeded.requestID).response; len(response) != 1 || response[0]["body"] != "exact retry body" {
				t.Fatalf("response %v", response)
			}
		})
	})
	// Ported: keeps non-permission storage errors on the existing response code.
	t.Run("corrupt storage", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			writeFixture(t, w.database, "not a SQLite database")
			w.errorOf(w.run("result", "missing-request", "--json"), 1, "RESPONSE_ERROR")
			if readFixture(t, w.database) != "not a SQLite database" {
				t.Fatal("result rewrote the store")
			}
		})
	})
	// Ported: rejects every v1 and v2 request/attempt/endpoint mismatch
	// without mutation.
	for _, version := range []string{"v1", "v2"} {
		t.Run(version+" mismatches", func(t *testing.T) {
			forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				w.initializeSchema()
				seeded := w.seedResponse("all-fences", seedOptions{})
				before := w.responseSnapshot(seeded.requestID)
				receipt := compactReceipt
				if version == "v1" {
					receipt = v1Receipt
				}
				type candidate struct {
					field, request, attempt, v1Error string
					endpoint                         func(*responseEndpoint)
				}
				cases := []candidate{
					{field: "request", request: "other-request", v1Error: "RESPONSE_RECEIPT_MISMATCH"},
					{field: "attempt", attempt: "other-attempt", v1Error: "RESPONSE_ATTEMPT_MISMATCH"},
				}
				for name, change := range map[string]func(*responseEndpoint){
					"serverId":        func(e *responseEndpoint) { e.ServerID = "other-server" },
					"socketPath":      func(e *responseEndpoint) { e.SocketPath = "/tmp/other.sock" },
					"serverPid":       func(e *responseEndpoint) { e.ServerPid = 1235 },
					"serverStartTime": func(e *responseEndpoint) { e.ServerStartTime = "other-start" },
					"paneId":          func(e *responseEndpoint) { e.PaneID = "%2" },
					"panePid":         func(e *responseEndpoint) { e.PanePid = 5679 },
				} {
					cases = append(cases, candidate{field: name, endpoint: change, v1Error: "RESPONSE_RECIPIENT_MISMATCH"})
				}
				for _, c := range cases {
					request, attempt, endpoint := seeded.requestID, seeded.attemptID, responseServer
					if c.request != "" {
						request = c.request
					}
					if c.attempt != "" {
						attempt = c.attempt
					}
					if c.endpoint != nil {
						c.endpoint(&endpoint)
					}
					code := "RESPONSE_RECEIPT_MISMATCH"
					if version == "v1" {
						code = c.v1Error
					}
					w.errorOf(w.reply(seeded, receipt(request, attempt, endpoint), "--message", "must not commit"), 1, code)
					w.requireSnapshot(seeded.requestID, before, c.field)
				}
				if accepted := w.reply(seeded, receipt(seeded.requestID, seeded.attemptID, responseServer), "--message", "authorized"); accepted.ExitCode != 0 {
					t.Fatalf("accepted %+v %q", accepted, accepted.Stdout)
				}
				if response := w.responseSnapshot(seeded.requestID).response; len(response) != 1 || response[0]["body"] != "authorized" || response[0]["body_bytes"] != int64(10) {
					t.Fatalf("response %v", response)
				}
			})
		})
	}
	// Ported: prunes an expired retained body while keeping the acceptance
	// marker against resurrection.
	t.Run("expired retained body", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			prepared := time.Now().UnixMilli() - 2*dayMs
			seeded := w.seedResponse("expired-retained-body", seedOptions{nowMs: prepared})
			w.submitted(w.reply(seeded, seeded.compact, "--message", "retained but expired"), seeded, -1)
			w.mutate("UPDATE request_attempts SET retention_days = 1, response_submitted_at_ms = "+sqlInt(prepared+1)+", message_expires_at_ms = "+sqlInt(prepared+dayMs)+" WHERE request_id = "+sqlText(seeded.requestID),
				"UPDATE request_responses SET submitted_at_ms = "+sqlInt(prepared+1)+", response_expires_at_ms = "+sqlInt(prepared+dayMs+1)+" WHERE request_id = "+sqlText(seeded.requestID))
			before := w.responseSnapshot(seeded.requestID)
			result := w.result(seeded.requestID)
			w.errorOf(result, 3, "RESPONSE_NOT_AVAILABLE")
			if bytes.Contains(result.Stdout, []byte("retained but expired")) {
				t.Fatalf("result leaked %q", result.Stdout)
			}
			after := w.responseSnapshot(seeded.requestID)
			want := responseRows{attempt: []map[string]any{withField(withField(before.attempt[0], "message_text", nil), "message_bytes", nil)}, response: []map[string]any{}}
			if !reflect.DeepEqual(after.attempt, want.attempt) || len(after.response) != 0 {
				t.Fatalf("after %v, want %v", after, want)
			}
			w.errorOf(w.replyStdin(seeded.requestID, seeded.compact, []byte("retained but expired")), 1, "RESPONSE_EXPIRED")
			w.requireSnapshot(seeded.requestID, after, "the resurrection attempt")
		})
	})
	// Ported: rejects a well-formed compact proof for another request without
	// mutations.
	t.Run("another request's proof", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			target := w.seedResponse("target", seedOptions{})
			other := w.seedResponse("other", seedOptions{})
			before := w.responseSnapshot(target.requestID)
			w.errorOf(w.reply(target, other.compact, "--message", "not authorized by this receipt"), 1, "RESPONSE_RECEIPT_MISMATCH")
			w.requireSnapshot(target.requestID, before, "the foreign proof")
		})
	})
}

func TestResponseCommandProcessBodies(t *testing.T) {
	// Ported: submits exact file, stdin, and empty inline bodies and
	// retrieves each result.
	t.Run("file, stdin and empty bodies", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			fileBody := "\ufefffile\r\n\x00日本語 😀\r\nRESPONSE-END-fake\n  "
			file := filepath.Join(w.sandbox, "response.txt")
			writeFixture(t, file, fileBody)
			fileSeed := w.seedResponse("native-file", seedOptions{})
			at := w.submitted(w.reply(fileSeed, fileSeed.v1Receipt, "--file", file), fileSeed, len(fileBody))
			w.completed(w.result(fileSeed.requestID), fileSeed, fileBody, at)
			stdinBody := "\ufeffstdin\r\n\x00日本語 😀\n"
			stdinSeed := w.seedResponse("native-stdin", seedOptions{})
			at = w.submitted(w.replyStdin(stdinSeed.requestID, stdinSeed.compact, []byte(stdinBody)), stdinSeed, len(stdinBody))
			w.completed(w.result(stdinSeed.requestID), stdinSeed, stdinBody, at)
			emptySeed := w.seedResponse("native-empty", seedOptions{})
			at = w.submitted(w.reply(emptySeed, emptySeed.compact, "--message", ""), emptySeed, -1)
			w.completed(w.result(emptySeed.requestID), emptySeed, "", at)
		})
	})
	// Ported: accepts the one-megabyte stdin boundary without truncation.
	t.Run("one megabyte", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			seeded := w.seedResponse("native-one-megabyte", seedOptions{})
			body := strings.Repeat("a", maxResponseBytes)
			at := w.submitted(w.replyStdin(seeded.requestID, seeded.compact, []byte(body)), seeded, maxResponseBytes)
			w.completed(w.result(seeded.requestID), seeded, body, at)
		})
	})
	// Ported: keeps identical retries immutable and rejects conflicting
	// bodies without mutation.
	t.Run("immutable retries", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			seeded := w.seedResponse("native-retry", seedOptions{})
			const body = "original\r\n日本語"
			first := w.submitted(w.reply(seeded, seeded.v1Receipt, "--message", body), seeded, -1)
			before := w.responseSnapshot(seeded.requestID)
			if at := w.submitted(w.reply(seeded, seeded.compact, "--message", body), seeded, len(body)); at != first {
				t.Fatalf("retry submittedAtMs %v, first %v", at, first)
			}
			w.errorOf(w.reply(seeded, seeded.compact, "--message", "different body"), 5, "RESPONSE_CONFLICT")
			w.requireSnapshot(seeded.requestID, before, "the conflict")
			w.mutate("DELETE FROM request_attempts WHERE request_id = " + sqlText(seeded.requestID))
			if at := w.submitted(w.reply(seeded, seeded.compact, "--message", body), seeded, -1); at != first {
				t.Fatalf("orphan retry submittedAtMs %v, first %v", at, first)
			}
			if orphan := w.responseSnapshot(seeded.requestID); len(orphan.attempt) != 0 || !reflect.DeepEqual(orphan.response, before.response) {
				t.Fatalf("orphan retry rows %v, want no attempt and %v", orphan, before.response)
			}
			w.completed(w.result(seeded.requestID), seeded, body, first)
		})
	})
	// Ported: keeps storage-only reply/result independent from malformed
	// config and tmux. forEachOfflineRuntime fails on any tmux call.
	t.Run("storage only", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			const global, local = "{ malformed global config", "{ malformed local config"
			writeFixture(t, w.config, global)
			writeFixture(t, w.workspaceFile(w.sandbox), local)
			seeded := w.seedResponse("native-storage-only", seedOptions{})
			const body = "storage-only exact result"
			at := w.submitted(w.reply(seeded, seeded.compact, "--message", body), seeded, -1)
			w.completed(w.result(seeded.requestID), seeded, body, at)
			if readFixture(t, w.config) != global || readFixture(t, w.workspaceFile(w.sandbox)) != local {
				t.Fatal("reply or result changed configuration files")
			}
		})
	})
	// Ported: reports unavailable results and sanitized errors for unknown,
	// pending, and expired requests.
	t.Run("unavailable results", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			pending := w.seedResponse("native-pending", seedOptions{prepared: true})
			expired := w.seedResponse("native-expired", seedOptions{expired: true})
			for _, requestID := range []string{pending.requestID, expired.requestID, "native-unknown"} {
				result := w.result(requestID)
				message, _ := w.errorOf(result, 3, "RESPONSE_NOT_AVAILABLE")["message"].(string)
				w.requireJSONResult(ports.Bounded{Stdout: result.Stdout}, encode(map[string]any{"status": "unavailable", "requestId": requestID,
					"error": map[string]any{"code": "RESPONSE_NOT_AVAILABLE", "message": message}}))
			}
			unknown := w.seedResponse("native-unknown-reply", seedOptions{})
			w.errorOf(w.run("reply", "unknown-request", "--receipt", v1Receipt("unknown-request", unknown.attemptID, responseServer), "--message", "body", "--json"),
				3, "RESPONSE_REQUEST_NOT_FOUND")
			w.errorOf(w.reply(expired, expired.compact, "--message", "too late"), 1, "RESPONSE_EXPIRED")
			w.errorOf(w.run("result", strings.Repeat("x", 257), "--json"), 1, "USAGE_ERROR")
		})
	})
	// Ported: rejects invalid file and stdin sources before finalization.
	t.Run("invalid sources", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.initializeSchema()
			seeded := w.seedResponse("native-invalid-input", seedOptions{})
			before := w.responseSnapshot(seeded.requestID)
			w.errorOf(w.reply(seeded, "not-a-receipt", "--file", filepath.Join(w.sandbox, "missing.txt")), 1, "RESPONSE_RECEIPT_INVALID")
			w.requireSnapshot(seeded.requestID, before, "the malformed receipt")
			malformed, oversized := filepath.Join(w.sandbox, "malformed.txt"), filepath.Join(w.sandbox, "oversized.txt")
			writeFixture(t, malformed, "\xc3\x28")
			writeFixture(t, oversized, strings.Repeat("a", maxResponseBytes)+"x")
			for _, tc := range [][2]string{{malformed, "RESPONSE_INPUT_INVALID"}, {oversized, "RESPONSE_INPUT_TOO_LARGE"}} {
				w.errorOf(w.reply(seeded, seeded.v1Receipt, "--file", tc[0]), 1, tc[1])
				w.requireSnapshot(seeded.requestID, before, tc[1])
			}
			w.errorOf(w.reply(seeded, seeded.v1Receipt, "--file", w.sandbox), 1, "RESPONSE_FILE_ERROR")
			fifo := filepath.Join(w.sandbox, "response.fifo")
			maker := *w
			maker.executable = "/usr/bin/mkfifo"
			if got := maker.run(fifo); got.ExitCode != 0 {
				t.Fatalf("mkfifo: %q", got.Stderr)
			}
			w.errorOf(w.reply(seeded, seeded.v1Receipt, "--file", fifo), 1, "RESPONSE_FILE_ERROR")
			for _, tc := range []struct {
				input []byte
				code  string
			}{{[]byte("\xc3\x28"), "RESPONSE_INPUT_INVALID"}, {[]byte(strings.Repeat("a", maxResponseBytes) + "x"), "RESPONSE_INPUT_TOO_LARGE"}} {
				w.errorOf(w.replyStdin(seeded.requestID, seeded.v1Receipt, tc.input), 1, tc.code)
				w.requireSnapshot(seeded.requestID, before, tc.code)
			}
		})
	})
}
