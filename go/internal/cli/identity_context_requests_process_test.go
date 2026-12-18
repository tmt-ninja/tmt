package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// contextRequestState is the e2e oracles' durable identity and request state
// (identity-state-oracle.ts durableState, request-state-oracle.ts) and the
// attention tables, read independently of the CLI.
func (w *cliProcessWorld) contextRequestState() map[string]any {
	w.t.Helper()
	return map[string]any{
		"identities":  w.rows("SELECT * FROM identities ORDER BY canonical_name"),
		"bindings":    w.rows("SELECT * FROM bindings ORDER BY identity_id"),
		"profiles":    w.rows("SELECT * FROM role_profiles ORDER BY identity_id"),
		"metadata":    w.rows("SELECT * FROM identity_metadata ORDER BY identity_id, key"),
		"attempts":    w.rows("SELECT * FROM request_attempts ORDER BY request_id"),
		"responses":   w.rows("SELECT * FROM request_responses ORDER BY request_id"),
		"originators": w.rows("SELECT * FROM request_attention_identities ORDER BY identity_id"),
		"recipients":  w.rows("SELECT * FROM request_recipient_attention_identities ORDER BY identity_id"),
	}
}

// Ported: counts unacknowledged X items without consuming attention or
// exposing message content.
func TestIdentityContextRequestsProcessCounts(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		// A bound recipient is notified live and keeps no incoming attention, so
		// Reader receives while it has no pane and a pane takes the name afterwards.
		reader := w.jsonCommand("identity", "create", "Reader")["identity"].(map[string]any)["id"].(string)
		w.jsonCommand("identity", "create", "Peer")
		queue := func(sender, recipient, body string) string {
			return w.jsonCommand("talk", recipient, body, "--identity", sender, "--detach")["requestId"].(string)
		}
		pending := queue("Reader", "Peer", "private pending body")
		w.jsonCommand("x", "ackall", "--identity", "Reader")
		completed := queue("Reader", "Peer", "private completed body")
		receipt := field(w.jsonCommand("x", "show", completed, "--incoming", "--identity", "Peer"), "exchange.reply.receipt").(string)
		w.jsonCommand("reply", completed, "--receipt", receipt, "--message", "private final body")
		incoming := queue("Peer", "Reader", "private incoming body")
		caller, _ := w.paneCaller()
		caller.jsonCommand("name", "Reader", "-s")
		before := w.contextRequestState()
		result := caller.run("whoami", "--context", "--json")
		if result.ExitCode != 0 || len(result.Stderr) != 0 {
			t.Fatalf("whoami --context %+v", result)
		}
		program := filepath.Base(w.executable)
		requireSubset(t, jsonObject(t, string(result.Stdout)), map[string]any{
			"bound": true, "id": reader,
			"originated": map[string]any{"count": 1.0, "inspect": program + " x --identity '" + reader + "' --json"},
			"incoming":   map[string]any{"count": 1.0, "inspect": program + " inbox --identity '" + reader + "' --json"},
		})
		text := string(result.Stdout)
		for _, secret := range []string{"private ", receipt, pending, completed, incoming} {
			if strings.Contains(text, secret) {
				t.Fatalf("context exposes %q: %s", secret, text)
			}
		}
		if len(text) > 4096 {
			t.Fatalf("context is %d bytes", len(text))
		}
		if after := w.contextRequestState(); !reflect.DeepEqual(after, before) {
			t.Fatalf("whoami --context changed state:\n%v\n%v", after, before)
		}
	})
}

// Ported: <provider> prompt context offers nonzero incoming attention across
// a verified session change without consuming it.
func TestIdentityContextRequestsProcessPromptAttention(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				if w.executable == os.Getenv("TMT_GO_PARITY_NATIVE") {
					// The e2e case ran only against go/bin/tmt. The frozen native
					// binary admits no prompt from another session, so it has no
					// context to follow across the change this case is about.
					t.Skip("Go behavior: prompt context across a verified session change")
				}
				scenario := w.providerScenario()
				// Publish the private server's TMT metadata before probing an unbound runtime pane.
				scenario.owner().jsonCommand("name", "Fixture Owner", "-s")
				scenario.owner().jsonCommand("identity", "create", "Sender")
				const session, other = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
				hook := func(event, id string) map[string]any {
					return map[string]any{"args": []string{"__hook", provider}, "input": map[string]any{
						"hook_event_name": event, "session_id": id, "source": "startup", "reason": "other", "turn_id": "same-turn"}}
				}
				beforePrompt := filepath.Join(w.sandbox, "before-prompt")
				afterPrompt := filepath.Join(w.sandbox, "after-prompt")
				held := hook("UserPromptSubmit", session)
				held["checkpoint"] = beforePrompt
				after := hook("UserPromptSubmit", session)
				after["checkpoint"] = afterPrompt
				steps := []map[string]any{
					hook("UserPromptSubmit", session), // unbound
					{"args": []string{"name", "Prompt Inbox", "-s", "--json"}},
					hook("UserPromptSubmit", session), // bound but unadmitted
					hook("SessionStart", session),
					hook("UserPromptSubmit", session), // admitted, zero attention and zero extensions
					// A bound recipient is notified live and keeps no incoming attention, so the
					// request is queued while the identity has no pane and the pane is admitted again.
					{"args": []string{"unbind", "--json"}},
					{"args": []string{"talk", "Prompt Inbox", "private queued body", "--identity", "Sender", "--detach", "--json"}},
					{"args": []string{"name", "Prompt Inbox", "-s", "--json"}},
					hook("SessionStart", session),
					hook("UserPromptSubmit", other),
					held, after,
					{"args": []string{"x", "ackall", "--incoming", "--identity", "Prompt Inbox", "--json"}},
					hook("UserPromptSubmit", session), // attention acknowledged, request remains open
					hook("SessionEnd", session),
					hook("UserPromptSubmit", session), // same provider, attention already acknowledged
				}
				var before map[string]any
				var request string
				results := scenario.run(provider, filepath.Join(w.sandbox, "prompt home"), steps, map[string]func(){
					beforePrompt: func() {
						before = w.contextRequestState()
						for _, row := range before["attempts"].([]map[string]any) {
							if row["message_text"] == "private queued body" {
								request, _ = row["request_id"].(string)
								requireSubset(t, row, map[string]any{"status": "queued", "wake_state": "not_attempted"})
							}
						}
						if request == "" {
							t.Fatalf("no queued attempt in %v", before["attempts"])
						}
					},
					afterPrompt: func() {
						// Observe independently: no service read, retention cleanup or
						// acknowledgement. The verified caller switched back; only its
						// observed session may change.
						var reader string
						for _, row := range before["identities"].([]map[string]any) {
							if row["name"] == "Prompt Inbox" {
								reader, _ = row["id"].(string)
							}
						}
						want := map[string]any{}
						for key, value := range before {
							want[key] = value
						}
						var bindings []map[string]any
						for _, row := range before["bindings"].([]map[string]any) {
							copied := map[string]any{}
							for key, value := range row {
								copied[key] = value
							}
							if row["identity_id"] == reader {
								if row["observed_provider_session_id"] != other {
									t.Fatalf("bound before %v", row)
								}
								copied["observed_provider_session_id"] = session
							}
							bindings = append(bindings, copied)
						}
						want["bindings"] = bindings
						if got := w.contextRequestState(); !reflect.DeepEqual(got, want) {
							t.Fatalf("prompt changed state:\n%v\nwant\n%v", got, want)
						}
					},
				})
				requireCleanResults(t, results, len(steps))
				for _, index := range []int{0, 2, 4, 14} {
					if results[index].Stdout != "" {
						t.Fatalf("step %d printed %q", index, results[index].Stdout)
					}
				}
				id := jsonObject(t, results[1].Stdout)["id"].(string)
				line := "Waiting for your reply: 1 request, oldest " + request + " from Sender; pull with " + filepath.Base(w.executable) + " inbox --identity '" + id + "' --json\n"
				if got := hookContext(t, results[10].Stdout); got != line || field(jsonObject(t, results[10].Stdout), "hookSpecificOutput.hookEventName") != "UserPromptSubmit" {
					t.Fatalf("prompt context %q, want %q", results[10].Stdout, line)
				}
				// The line survives step 12, which acknowledges the request without answering it.
				if results[9].Stdout != results[10].Stdout || results[11].Stdout != results[10].Stdout ||
					results[13].Stdout != results[10].Stdout || results[15].Stdout != results[10].Stdout {
					t.Fatalf("contexts differ: %q %q %q %q", results[9].Stdout, results[10].Stdout, results[11].Stdout, results[13].Stdout)
				}
				for _, secret := range []string{"private queued body", "receipt", "TMT identity:"} {
					if strings.Contains(results[10].Stdout, secret) {
						t.Fatalf("context exposes %q", secret)
					}
				}
				// Attention is distinct from unanswered: ack removes neither the line nor the request.
				open := false
				for _, item := range w.jsonCommand("inbox", "--identity", id)["items"].([]any) {
					if item.(map[string]any)["requestId"] == request {
						open = true
					}
				}
				if !open {
					t.Fatalf("request %s left the inbox", request)
				}
			})
		})
	}
}
