package cli

import (
	"path/filepath"
	"reflect"
	"testing"
)

func (w *cliProcessWorld) attentionAttempt(requestID string) map[string]any {
	w.t.Helper()
	return attemptOf(w.t, w.rows(`SELECT request_id, originator_kind, originator_identity_id, message_text, message_bytes,
		attention_revision, attention_acknowledged_revision FROM request_attempts`), requestID)
}

// requireNumbers checks that each listed field of doc is a JSON number.
func requireNumbers(t *testing.T, label string, doc map[string]any, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, ok := field(doc, path).(float64); !ok {
			t.Fatalf("%s %s = %#v in %v", label, path, field(doc, path), doc)
		}
	}
}

// Ported: exchange attention watermarks and revision fencing
// (exchange-watermarks.e2e): keeps implicit attribution, explicit offline
// attention, watermark cutoffs, and late revisions causal.
func TestExchangeWatermarksProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		const original = "native attention original prompt"
		const text = "\uFEFFlate native final\r\n日本語🙂  "
		body := filepath.Join(w.sandbox, "body")
		writeFixture(t, body, text)
		caller, self, _ := w.agentWorld(map[string]string{"MOCK_GATE": "1", "MOCK_BODY": body})
		created := w.jsonCommand("identity", "create", "AttentionOwner")
		identity := created["identity"].(map[string]any)
		ownerID := identity["id"].(string)
		requireSubset(t, created, map[string]any{"created": true, "identity.name": "AttentionOwner",
			"identity.canonicalName": "attentionowner", "identity.lifetime": "saved"})
		requireSubset(t, caller.jsonCommand("name", "AttentionOwner"), map[string]any{"bound": true, "name": "AttentionOwner", "pane": self.pane})

		detached := caller.jsonCommand("talk", self.pane, original, "--no-preamble", "--detach")
		id, _ := detached["requestId"].(string)
		if detached["status"] != "sent" || !requestIDShape.MatchString(id) {
			t.Fatalf("detach %v", detached)
		}
		self.waitEvent("request", id)
		if self.file(id+".message") != original || self.file(id+".reply") != "" {
			t.Fatalf("delivered %q; reply started early", self.file(id+".message"))
		}
		requireSubset(t, w.attentionAttempt(id), map[string]any{"originator_kind": "verified", "originator_identity_id": ownerID,
			"message_text": original, "message_bytes": int64(len(original)), "attention_revision": int64(1), "attention_acknowledged_revision": int64(0)})
		if rows := w.rows("SELECT request_id FROM request_responses"); len(rows) != 0 {
			t.Fatalf("responses %v", rows)
		}

		// Remove the caller binding before every attention read: explicit
		// saved identity selection is storage-only and works offline.
		requireSubset(t, caller.jsonCommand("unbind"), map[string]any{"unbound": true, "name": "AttentionOwner"})
		if rows := w.rows("SELECT id FROM bindings"); len(rows) != 0 {
			t.Fatalf("bindings %v", rows)
		}
		// Deliberately the first x operation: ackall uses its identity
		// watermark. The same identity owns originator revision 1 and
		// recipient revision 2; live delivery settles only the latter.
		requireJSONEqual(t, "ackall", w.jsonCommand("x", "ackall", "--identity", "attentionowner"),
			map[string]any{"identity": identity, "acknowledgedThrough": float64(2)})
		if got := w.attentionAttempt(id)["attention_acknowledged_revision"]; got != int64(0) {
			t.Fatalf("acknowledged %v", got)
		}
		requireJSONEqual(t, "list before final", w.jsonCommand("x", "list", "--identity", "AttentionOwner"),
			map[string]any{"identity": identity, "items": []any{}, "nextAfter": nil})

		self.release(id + ".release")
		self.waitEvent("submitted", id)
		reply := self.replyDocument(id + ".reply")
		responses := w.rows("SELECT request_id, body, submitted_at_ms FROM request_responses")
		if len(responses) != 1 || responses[0]["request_id"] != id || responses[0]["body"] != text ||
			float64(responses[0]["submitted_at_ms"].(int64)) != reply["submittedAtMs"] || reply["bodyBytes"] != float64(len(text)) {
			t.Fatalf("responses %v reply %v", responses, reply)
		}

		reopened := w.jsonCommand("x", "list", "--identity", "AttentionOwner")
		items, _ := reopened["items"].([]any)
		if !reflect.DeepEqual(reopened["identity"], identity) || reopened["nextAfter"] != nil || len(items) != 1 {
			t.Fatalf("reopened %v", reopened)
		}
		item := items[0].(map[string]any)
		requireSubset(t, item, map[string]any{"requestId": id, "delivery": "queued", "urgent": false, "digestKind": "fyi",
			"final.status": "retained", "final.bodyBytes": float64(len(text)), "revision": float64(3), "acknowledged": false, "settled": false})
		requireNumbers(t, "item", item, "preparedAtMs", "final.submittedAtMs", "final.expiresAtMs", "retentionExpiresAtMs")
		if _, has := item["final"].(map[string]any)["response"]; has {
			t.Fatalf("list exposes the response: %v", item)
		}
		if _, has := item["prompt"]; has || len(item["final"].(map[string]any)) != 4 {
			t.Fatalf("list item %v", item)
		}
		requireSubset(t, w.attentionAttempt(id), map[string]any{"attention_revision": int64(3), "attention_acknowledged_revision": int64(0)})

		w.preflightError(5, "X_REVISION_CONFLICT", "x", "ack", id, "--identity", "AttentionOwner", "--revision", "1")
		if got := w.attentionAttempt(id)["attention_acknowledged_revision"]; got != int64(0) {
			t.Fatalf("stale ack changed %v", got)
		}
		requireJSONEqual(t, "ack", w.jsonCommand("x", "ack", id, "--identity", "AttentionOwner", "--revision", "3"),
			map[string]any{"identity": identity, "requestId": id, "revision": float64(3), "acknowledged": true, "changed": true})
		if got := w.attentionAttempt(id)["attention_acknowledged_revision"]; got != int64(3) {
			t.Fatalf("acknowledged %v", got)
		}

		shown := w.jsonCommand("x", "show", id, "--identity", "AttentionOwner")
		exchange, _ := shown["exchange"].(map[string]any)
		requireSubset(t, shown, map[string]any{"identity": identity})
		requireNumbers(t, "exchange", exchange, "preparedAtMs", "final.expiresAtMs", "retentionExpiresAtMs", "prompt.expiresAtMs")
		if state, _ := exchange["messageState"].(map[string]any); state["state"] != "answered" {
			t.Fatalf("message state %v", exchange["messageState"])
		}
		want := map[string]any{"requestId": id, "recipientIdentityId": ownerID, "preparedAtMs": exchange["preparedAtMs"],
			"delivery": "queued", "messageState": exchange["messageState"], "urgent": false, "digestKind": "fyi", "mode": "request",
			"final": map[string]any{"status": "retained", "response": text, "bodyBytes": float64(len(text)),
				"submittedAtMs": reply["submittedAtMs"], "expiresAtMs": field(exchange, "final.expiresAtMs")},
			"revision": float64(3), "acknowledged": true, "settled": true, "retentionExpiresAtMs": exchange["retentionExpiresAtMs"],
			"prompt": map[string]any{"status": "retained", "message": original, "messageBytes": float64(len(original)),
				"expiresAtMs": field(exchange, "prompt.expiresAtMs")}}
		requireJSONEqual(t, "show", exchange, want)
		// Rebinding the same saved UUID restores implicit access to the same
		// retained exchange.
		caller.jsonCommand("name", "AttentionOwner")
		requireJSONEqual(t, "implicit show", caller.jsonCommand("x", "show", id), shown)
		if self.count("request", id) != 1 || self.count("submitted", id) != 1 {
			t.Fatalf("events %q", self.events())
		}
		w.requireNoTmux()
	})
}
