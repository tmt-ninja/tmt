package cli

import (
	"os"
	"testing"
)

// Ported: frozen Exchange retention through the public CLI
// (exchange-retention.e2e): freezes preparation policy and accepts a gated
// final despite invalid current config.
func TestExchangeRetentionProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, self, _ := w.agentWorld(map[string]string{"MOCK_GATE": "1"})
		requireSubset(t, w.jsonCommand("config", "show"), map[string]any{
			"resolved.exchange.retentionDays": float64(90), "sources.exchange.retentionDays": "default"})
		w.jsonCommand("config", "set", "exchange.retentionDays", "1", "--global")
		global := string(mustRead(t, w.config))
		local := w.workspaceFile(w.sandbox)
		if _, err := os.Stat(local); !os.IsNotExist(err) {
			t.Fatalf("workspace settings exist before the write: %v", err)
		}
		if refused := caller.run("config", "set", "exchange.retentionDays", "2", "--json"); refused.ExitCode != 1 {
			t.Fatalf("local write %+v", refused)
		}
		if _, err := os.Stat(local); string(mustRead(t, w.config)) != global || !os.IsNotExist(err) {
			t.Fatalf("refused local write changed settings: %v", err)
		}
		attempt := func(id string) map[string]any {
			t.Helper()
			return attemptOf(t, w.rows("SELECT request_id, retention_days, retention_expires_at_ms FROM request_attempts"), id)
		}
		response := func(id string) map[string]any {
			t.Helper()
			for _, row := range w.rows("SELECT request_id, body, submitted_at_ms, response_expires_at_ms FROM request_responses") {
				if row["request_id"] == id {
					return row
				}
			}
			t.Fatalf("no response for %s", id)
			return nil
		}
		prepare := func(message string, days int64) string {
			t.Helper()
			id, _ := caller.jsonCommand("talk", self.pane, message, "--no-preamble", "--detach")["requestId"].(string)
			self.waitEvent("request", id)
			if got := attempt(id)["retention_days"]; got != days {
				t.Fatalf("%s retention %v, want %d", id, got, days)
			}
			return id
		}
		finish := func(id, message string, days int64) (map[string]any, map[string]any) {
			t.Helper()
			self.release(id + ".release")
			self.waitEvent("submitted", id)
			body := response(id)
			if body["response_expires_at_ms"].(int64)-body["submitted_at_ms"].(int64) != days*86_400_000 ||
				body["body"] != "mock-agent response: "+message || attempt(id)["retention_days"] != days {
				t.Fatalf("%s response %v", id, body)
			}
			return body, attempt(id)
		}

		first := prepare("one day frozen", 1)
		w.jsonCommand("config", "set", "exchange.retentionDays", "90", "--global")
		firstBody, firstMeta := finish(first, "one day frozen", 1)
		second := prepare("ninety days frozen", 90)
		// Only the disposable config is invalidated after preparation; the
		// mock peer must still submit through the public reply command.
		writeFixture(t, w.config, `{"exchange":{"retentionDays":0}}`+"\n")
		secondBody, secondMeta := finish(second, "ninety days frozen", 90)
		if self.file(second+".body") != secondBody["body"] {
			t.Fatalf("submitted %q", self.file(second+".body"))
		}
		requireSubset(t, w.jsonCommand("result", second), map[string]any{"status": "completed", "requestId": second,
			"response": secondBody["body"], "submittedAtMs": float64(secondBody["submitted_at_ms"].(int64))})
		requireJSONEqual(t, "first response", response(first), firstBody)
		requireJSONEqual(t, "second response", response(second), secondBody)
		requireJSONEqual(t, "first attempt", attempt(first), firstMeta)
		requireJSONEqual(t, "second attempt", attempt(second), secondMeta)
		for _, id := range []string{first, second} {
			if attempt(id)["retention_expires_at_ms"].(int64) < response(id)["response_expires_at_ms"].(int64) {
				t.Fatalf("%s attempt expires before its response", id)
			}
		}
		w.requireNoTmux()
	})
}
