package cli

import (
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Ported from typescript/test/native/exchange.test.ts: exchange attention
// through the built executable of each arm, seeded with the response fixture
// and read back through SQL.

func TestExchangeCommandProcess(t *testing.T) {
	// Ported: reads whole-team content-free flow without selecting or
	// acknowledging a reader.
	t.Run("flow", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			sender := w.createdIdentity("Sender")["id"].(string)
			recipient := w.createdIdentity("Recipient")["id"].(string)
			w.createdIdentity("Unrelated reader")
			seeded := w.attentionFixture(sender, "flow-secret-request")
			w.mutate("UPDATE request_attempts SET recipient_identity_id = " + sqlText(recipient) + " WHERE request_id = " + sqlText(seeded.requestID))
			const body = "private final é"
			for range 2 {
				w.jsonCommand("reply", seeded.requestID, "--receipt", seeded.compact, "--message", body)
			}
			for range 2 {
				w.jsonCommand("result", seeded.requestID)
			}
			for range 2 {
				w.jsonCommand("x", "ackall", "--identity", "Sender")
			}
			before := w.responseSnapshot(seeded.requestID)
			flow := w.jsonCommand("x", "flow")
			if flow["bucketMs"] != 1_800_000.0 {
				t.Fatalf("flow %v", flow)
			}
			rows := map[string]map[string]any{}
			var kinds []string
			for _, row := range flow["rows"].([]any) {
				row := row.(map[string]any)
				kinds = append(kinds, row["kind"].(string))
				rows[row["kind"].(string)] = row
				keys := slices.Sorted(func(yield func(string) bool) {
					for key := range row {
						if !yield(key) {
							return
						}
					}
				})
				if !slices.Equal(keys, []string{"bucketStartMs", "bytes", "count", "kind", "recipientIdentityId", "senderIdentityId"}) {
					t.Fatalf("row keys %v", keys)
				}
			}
			slices.Sort(kinds)
			if !slices.Equal(kinds, []string{"ack", "reply", "result"}) {
				t.Fatalf("kinds %v", kinds)
			}
			requireSubset(t, rows["reply"], map[string]any{"senderIdentityId": recipient, "recipientIdentityId": sender, "count": 1.0, "bytes": float64(len(body))})
			requireSubset(t, rows["result"], map[string]any{"senderIdentityId": recipient, "recipientIdentityId": sender, "count": 2.0, "bytes": 0.0})
			requireSubset(t, rows["ack"], map[string]any{"senderIdentityId": sender, "recipientIdentityId": recipient, "count": 1.0, "bytes": 0.0})
			if text := encode(flow); strings.Contains(text, body) || strings.Contains(text, seeded.requestID) || strings.Contains(text, seeded.compact) {
				t.Fatalf("flow leaked %s", text)
			}
			if again := w.jsonCommand("x", "flow"); !reflect.DeepEqual(again["rows"], flow["rows"]) {
				t.Fatalf("flow changed %v", again)
			}
			if !reflect.DeepEqual(w.responseSnapshot(seeded.requestID), before) {
				t.Fatal("flow changed the exchange rows")
			}
			for _, args := range [][]string{{"x", "flow", "--identity", "Unrelated reader", "--json"}, {"x", "flow", "--since", "31d", "--json"}} {
				refused := w.run(args...)
				w.errorOf(refused, refused.ExitCode, "USAGE_ERROR")
			}
			human := w.run("x", "flow")
			out := string(human.Stdout)
			if human.ExitCode != 0 || !strings.Contains(out, "SENDER") || !strings.Contains(out, "Sender") || !strings.Contains(out, "Recipient") ||
				strings.Contains(out, sender) || strings.Contains(out, recipient) || strings.Contains(out, body) ||
				!regexp.MustCompile(`^Exchange flow since \d{4}-\d{2}-\d{2} \d{2}:\d{2} UTC \(24h\)`).MatchString(out) {
				t.Fatalf("human flow %q", out)
			}
		})
	})
	// Ported: renders human attention and reply results without confusing
	// acknowledgment with completion.
	t.Run("human attention", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			owner := w.createdIdentity("Reader")["id"].(string)
			seeded := w.attentionFixture(owner, "human-exchange")
			before := w.responseSnapshot(seeded.requestID)
			w.requireText("EXCHANGES 1\n  human-exchange  -  delivered  not_submitted  r1\n", "x", "--identity", "Reader")
			if !reflect.DeepEqual(w.responseSnapshot(seeded.requestID), before) {
				t.Fatal("listing changed the exchange rows")
			}
			w.requireText("✓ Acknowledged human-exchange at revision 1\n", "x", "ack", seeded.requestID, "--revision", "1", "--identity", "Reader")
			requireSubset(t, w.jsonCommand("x", "show", seeded.requestID, "--identity", "Reader"),
				map[string]any{"exchange.acknowledged": true, "exchange.settled": false, "exchange.final.status": "not_submitted"})
			w.requireText("No unacknowledged exchanges.\n", "x", "--identity", "Reader")
			body := "  final\tresult\r\nsecond line \u001b[31mred\u001b[0m  "
			w.requireText("✓ Submitted response for request human-exchange ("+strconv.Itoa(len(body))+" bytes)\n",
				"reply", seeded.requestID, "--receipt", seeded.compact, "--message", body)
			if response := w.responseSnapshot(seeded.requestID).response; len(response) != 1 || response[0]["body"] != body || response[0]["body_bytes"] != int64(len(body)) {
				t.Fatalf("response %v", response)
			}
			w.requireText("Response for request 'human-exchange':\n"+body+"\n", "result", seeded.requestID)
			w.requireText("human-exchange\n"+
				"  message       answered\n"+
				"  urgent        false\n"+
				"  digest kind   fyi\n"+
				"  final         retained\n"+
				"  revision      2\n"+
				"  acknowledged  false\n"+
				"  settled       false\n"+
				"PROMPT retained\nprompt for human-exchange\nFINAL\n  final\tresult\r\nsecond line \u001b&#91;31mred\u001b&#91;0m  \n", "x", "show", seeded.requestID, "--identity", "Reader")
			w.requireText("✓ Acknowledged 'Reader' through revision 2; later revisions remain unacknowledged\n", "x", "ackall", "--identity", "Reader")
			requireSubset(t, w.jsonCommand("x", "show", seeded.requestID, "--identity", "Reader"),
				map[string]any{"exchange.acknowledged": true, "exchange.settled": true})
		})
	})
	// Ported: keeps retired-name history with its original UUID rather than
	// the replacement identity.
	t.Run("retired name history", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			owner := w.createdIdentity("Reusable")["id"].(string)
			w.attentionFixture(owner, "old-owner-request")
			before := w.responseSnapshot("old-owner-request")
			w.jsonCommand("rm", "Reusable", "--force")
			if replacement := w.createdIdentity("Reusable")["id"]; replacement == owner {
				t.Fatal("the replacement reused the UUID")
			}
			if items := w.jsonCommand("x", "--identity", "Reusable")["items"].([]any); len(items) != 0 {
				t.Fatalf("items %v", items)
			}
			requireSubset(t, w.jsonCommand("x", "ackall", "--identity", "Reusable"), map[string]any{"acknowledgedThrough": 0.0})
			w.errorOf(w.run("x", "show", "old-owner-request", "--identity", "Reusable", "--json"), 3, "X_NOT_FOUND")
			if !reflect.DeepEqual(w.responseSnapshot("old-owner-request"), before) {
				t.Fatal("the replacement changed the old exchange")
			}
			if rows := w.rows("SELECT originator_identity_id FROM request_attempts"); !reflect.DeepEqual(rows, []map[string]any{{"originator_identity_id": owner}}) {
				t.Fatalf("originators %v", rows)
			}
			if rows := w.rows("SELECT identity_id, acknowledged_through FROM request_attention_identities"); !reflect.DeepEqual(rows,
				[]map[string]any{{"identity_id": owner, "acknowledged_through": int64(0)}}) {
				t.Fatalf("attention %v", rows)
			}
		})
	})
	// Ported: rejects an unverified implicit caller before request
	// housekeeping. Both arms may probe tmux for the caller first.
	t.Run("implicit caller", func(t *testing.T) {
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.createdIdentity("Offline")
			w.seedResponse("unread-expired-prompt", seedOptions{})
			w.mutate("UPDATE request_attempts SET message_expires_at_ms = " + sqlInt(time.Now().UnixMilli()-1000) + " WHERE request_id = 'unread-expired-prompt'")
			before := w.responseSnapshot("unread-expired-prompt")
			for _, operation := range [][]string{{}, {"show", "unread-expired-prompt"}, {"ackall"}} {
				w.errorOf(w.run(append(append([]string{"x"}, operation...), "--json")...), 1, "IDENTITY_REQUIRED")
				if !reflect.DeepEqual(w.responseSnapshot("unread-expired-prompt"), before) {
					t.Fatalf("%q changed the exchange rows", operation)
				}
			}
			// Calibrate the housekeeping oracle: explicit access scrubs it.
			w.jsonCommand("x", "--identity", "Offline")
			if attempt := w.responseSnapshot("unread-expired-prompt").attempt; attempt[0]["message_text"] != nil {
				t.Fatalf("attempt %v", attempt)
			}
		})
	})
	// Ported: uses explicit offline identity without config or tmux and keeps
	// reads separate from acknowledgment.
	t.Run("explicit offline identity", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			identity := w.createdIdentity("Owner")
			if identity["name"] != "Owner" || identity["canonicalName"] != "owner" || identity["lifetime"] != "saved" {
				t.Fatalf("identity %v", identity)
			}
			seeded := w.attentionFixture(identity["id"].(string), "native-attention")
			writeFixture(t, w.config, "{ invalid config")
			writeFixture(t, w.workspaceFile(w.sandbox), "{ invalid config")
			listed := w.jsonCommand("x", "--identity", "OWNER")
			requireSubset(t, listed, map[string]any{"identity": identity, "nextAfter": nil})
			requireSubset(t, onlyItem(t, listed), map[string]any{"requestId": seeded.requestID, "revision": 1.0, "delivery": "sent",
				"messageState.state": "delivered", "messageState.canSendNow": false, "final.status": "not_submitted",
				"acknowledged": false, "settled": false})
			requireSubset(t, w.jsonCommand("x", "show", seeded.requestID, "--identity", "Owner"), map[string]any{"identity": identity,
				"exchange.revision": 1.0, "exchange.prompt.status": "retained", "exchange.prompt.message": "prompt for " + seeded.requestID})
			if again := w.jsonCommand("x", "--identity", "Owner"); !reflect.DeepEqual(again, listed) {
				t.Fatalf("listing changed %v", again)
			}
			w.requireJSONOf(encode(map[string]any{"identity": identity, "acknowledgedThrough": 1}), "x", "ackall", "--identity", "Owner")
			w.requireJSONOf(encode(map[string]any{"identity": identity, "items": []any{}, "nextAfter": nil}), "x", "--identity", "Owner")
			body := "\uFEFF exact final\r\n日本語  "
			w.jsonCommand("reply", seeded.requestID, "--receipt", seeded.compact, "--message", body)
			after := w.jsonCommand("x", "list", "--identity", "Owner")
			requireSubset(t, onlyItem(t, after), map[string]any{"revision": 2.0, "acknowledged": false, "settled": false,
				"final.status": "retained", "final.bodyBytes": float64(len(body))})
			if text := encode(after); strings.Contains(text, "exact final") || strings.Contains(text, "prompt for") || strings.Contains(text, "receipt") {
				t.Fatalf("listing leaked %s", text)
			}
			w.errorOf(w.run("x", "ack", seeded.requestID, "--revision", "1", "--identity", "Owner", "--json"), 5, "X_REVISION_CONFLICT")
			w.requireJSONOf(encode(map[string]any{"identity": identity, "requestId": seeded.requestID, "revision": 2, "acknowledged": true, "changed": true}),
				"x", "ack", seeded.requestID, "--revision", "2", "--identity", "Owner")
			requireSubset(t, w.jsonCommand("x", "ack", seeded.requestID, "--revision", "2", "--identity", "Owner"), map[string]any{"changed": false})
			requireSubset(t, w.jsonCommand("x", "show", seeded.requestID, "--identity", "Owner"), map[string]any{"exchange.acknowledged": true,
				"exchange.settled": true, "exchange.final.status": "retained", "exchange.final.response": body})
			if rows := w.rows("SELECT latest_revision, acknowledged_through FROM request_attention_identities"); !reflect.DeepEqual(rows,
				[]map[string]any{{"latest_revision": int64(2), "acknowledged_through": int64(1)}}) {
				t.Fatalf("attention %v", rows)
			}
			if rows := w.rows("SELECT attention_revision, attention_acknowledged_revision FROM request_attempts"); !reflect.DeepEqual(rows,
				[]map[string]any{{"attention_revision": int64(2), "attention_acknowledged_revision": int64(2)}}) {
				t.Fatalf("attempt attention %v", rows)
			}
		})
	})
	// Ported: rejects unknown and foreign selectors without creating
	// identities or acknowledging another owner.
	t.Run("foreign selectors", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			owner := w.createdIdentity("Owner")["id"].(string)
			w.createdIdentity("Foreign")
			w.attentionFixture(owner, "private-exchange")
			identities := w.jsonCommand("identity", "list")
			before := w.responseSnapshot("private-exchange")
			for _, operation := range [][]string{{"show", "private-exchange"}, {"ack", "private-exchange", "--revision", "1"}} {
				w.errorOf(w.run(append(append([]string{"x"}, operation...), "--identity", "Foreign", "--json")...), 3, "X_NOT_FOUND")
			}
			w.errorOf(w.run("x", "ackall", "--identity", "NeverCreated", "--json"), 3, "NAME_NOT_FOUND")
			requireSubset(t, w.jsonCommand("x", "ackall", "--identity", "Foreign"), map[string]any{"acknowledgedThrough": 0.0})
			if !reflect.DeepEqual(w.responseSnapshot("private-exchange"), before) {
				t.Fatal("foreign selectors changed the exchange")
			}
			if again := w.jsonCommand("identity", "list"); !reflect.DeepEqual(again, identities) {
				t.Fatalf("identities changed %v", again)
			}
		})
	})
}
