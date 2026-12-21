package cli

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// Ported from typescript/test/native/api.test.ts: the public local extension
// API through `api` on the built executable of each arm, with every user
// table read back as an independent oracle.

type apiReply struct {
	status int
	body   map[string]any
}

func (w *cliProcessWorld) api(operation string, input any, identity string) apiReply {
	w.t.Helper()
	request := map[string]any{"version": 1, "operation": operation, "input": input}
	if identity != "" {
		request["identity"] = identity
	}
	data, _ := json.Marshal(request)
	result := w.must(w.start(w.sandbox, nil, data, "api"))
	var body map[string]any
	if len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &body) != nil {
		w.t.Fatalf("api %s: exit %d stdout %q stderr %q", operation, result.ExitCode, result.Stdout, result.Stderr)
	}
	return apiReply{result.ExitCode, body}
}

// everyTable reads every user table's rows without the implementation.
// Reuse one read-only connection so -race does not re-open SQLite and
// re-parse the whole schema once per table.
func (w *cliProcessWorld) everyTable() map[string][]map[string]any {
	w.t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(w.database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	names := storagetest.QueryRows(w.t, w.ctx, db, "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name")
	tables := make(map[string][]map[string]any, len(names))
	for _, row := range names {
		name := row["name"].(string)
		tables[name] = storagetest.QueryRows(w.t, w.ctx, db, `SELECT * FROM "`+strings.ReplaceAll(name, `"`, `""`)+`"`)
	}
	return tables
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func ndjsonFrames(t *testing.T, stdout []byte) []map[string]any {
	t.Helper()
	var frames []map[string]any
	for _, line := range strings.Split(strings.TrimRight(string(stdout), "\n"), "\n") {
		var frame map[string]any
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			t.Fatalf("frame %q: %v", line, err)
		}
		frames = append(frames, frame)
	}
	return frames
}

func apiLine(operation string, input any) string {
	data, _ := json.Marshal(map[string]any{"version": 1, "operation": operation, "input": input})
	return string(data)
}

func TestAPICommandProcess(t *testing.T) {
	// Ported: serves ordered session requests through errors and observes
	// writes before the next read.
	t.Run("ordered session", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			id := w.createdIdentity("Session Ada")["id"].(string)
			stdin := strings.Join([]string{
				apiLine("capabilities", map[string]any{}), "{}", apiLine("changes.cursor", map[string]any{}),
				apiLine("identity.rename", map[string]any{"identityId": id, "expectedName": "Session Ada", "name": "Session Grace"}),
				apiLine("references.resolve", map[string]any{"identityIds": []string{id}}), apiLine("changes.cursor", map[string]any{}),
			}, "\n") + "\n"
			result := w.must(w.start(w.sandbox, nil, []byte(stdin), "api", "--session"))
			if result.ExitCode != 0 || len(result.Stderr) != 0 {
				t.Fatalf("session %+v stderr %q", result, result.Stderr)
			}
			frames := ndjsonFrames(t, result.Stdout)
			if len(frames) != 6 || !reflect.DeepEqual(frames[0]["session"], map[string]any{"framing": "ndjson", "terminalCommandOutput": true}) ||
				field(frames[1], "error.code") != "API_INPUT_INVALID" || frames[3]["outcome"] != "applied" ||
				reflect.DeepEqual(frames[5]["cursor"], frames[2]["cursor"]) {
				t.Fatalf("frames %v", frames)
			}
			resolved := frames[4]["identities"].([]any)[0].(map[string]any)
			requireSubset(t, resolved, map[string]any{"id": id, "found": true, "name": "Session Grace"})
			if rows := w.rows("SELECT name FROM identities WHERE id = " + sqlText(id)); rows[0]["name"] != "Session Grace" {
				t.Fatalf("stored %v", rows)
			}
		})
	})
	// Ported: ends an incomplete session frame after publishing only the
	// preceding complete response.
	t.Run("incomplete session frame", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			result := w.must(w.start(w.sandbox, nil, []byte(apiLine("capabilities", map[string]any{})+"\n{"), "api", "--session"))
			if result.ExitCode != 1 || !strings.Contains(string(result.Stderr), "Incomplete stdio frame") {
				t.Fatalf("session %+v stderr %q", result, result.Stderr)
			}
			if frames := ndjsonFrames(t, result.Stdout); len(frames) != 1 || field(frames[0], "session.framing") != "ndjson" {
				t.Fatalf("frames %v", frames)
			}
			w.requireNoDatabase()
		})
	})
	// Ported: pages the committed conversation without sorting clocks or
	// acknowledging bodies.
	t.Run("response timeline", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			id := w.createdIdentity("Timeline")["id"].(string)
			operations, _ := w.api("capabilities", map[string]any{}, "").body["operations"].([]any)
			if !containsValue(operations, "responses.timeline") {
				t.Fatalf("operations %v", operations)
			}
			now := time.Now().UnixMilli()
			for _, entry := range []struct {
				text string
				time int64
			}{{"first", now}, {"second", now - 1}} {
				w.mutate("INSERT INTO recent_responses(identity_id, text, ended_ms, provider, truncated, session_id, expires_ms, original_bytes) VALUES("+
					sqlText(id)+", "+sqlText(entry.text)+", "+sqlInt(entry.time)+", 'claude', 0, NULL, "+sqlInt(now+dayMs)+", "+sqlInt(int64(len(entry.text)))+")",
					"INSERT INTO capture_entries(identity_id, kind, response_sequence, created_ms) VALUES("+sqlText(id)+", 'final', last_insert_rowid(), "+sqlInt(entry.time)+")")
			}
			before := w.everyTable()
			texts := func(reply apiReply) []string {
				var out []string
				for _, row := range reply.body["responses"].([]any) {
					out = append(out, row.(map[string]any)["text"].(string))
				}
				return out
			}
			newest := w.api("responses.timeline", map[string]any{"identityId": id, "limit": 1}, "")
			if newest.status != 0 || !reflect.DeepEqual(texts(newest), []string{"second"}) {
				t.Fatalf("newest %v", newest)
			}
			requireSubset(t, newest.body["entries"].([]any)[0].(map[string]any), map[string]any{"kind": "final", "availability": "retained",
				"acknowledgements": []any{}, "acknowledgementsTruncated": false})
			older := w.api("responses.timeline", map[string]any{"identityId": id, "limit": 1, "before": newest.body["nextBefore"]}, "")
			if _, more := older.body["nextBefore"]; !reflect.DeepEqual(texts(older), []string{"first"}) || more {
				t.Fatalf("older %v", older)
			}
			if !reflect.DeepEqual(w.everyTable(), before) {
				t.Fatal("timeline reads changed stored rows")
			}
			for _, input := range []map[string]any{{"limit": 0}, {"limit": 51}, {"before": nil}, {"before": "ce_01"}, {"before": 1}, {"after": "ce_1"}} {
				input["identityId"] = id
				if refused := w.api("responses.timeline", input, ""); refused.status != 1 || field(refused.body, "error.code") != "API_INPUT_INVALID" {
					t.Fatalf("%v: %v", input, refused)
				}
			}
			w.jsonCommand("rm", "Timeline", "--force")
			if empty := w.api("responses.timeline", map[string]any{"identityId": id}, ""); !reflect.DeepEqual(empty.body,
				map[string]any{"identityId": id, "entries": []any{}, "responses": []any{}, "coverage": map[string]any{"olderDropped": false}}) {
				t.Fatalf("after removal %v", empty.body)
			}
		})
	})
	// Ported: renames a previewed UUID atomically and shares the CLI rename
	// owner.
	t.Run("identity rename", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			id := w.createdIdentity("Alice")["id"].(string)
			w.createdIdentity("Bob")
			rename := func(expected, name, identityID string) apiReply {
				return w.api("identity.rename", map[string]any{"identityId": identityID, "expectedName": expected, "name": name}, "")
			}
			requireReply := func(reply apiReply, status int, body map[string]any) {
				t.Helper()
				if reply.status != status || !reflect.DeepEqual(reply.body, body) {
					t.Fatalf("got %d %v, want %d %v", reply.status, reply.body, status, body)
				}
			}
			requireReply(rename("Alice", "Ada", id), 0, map[string]any{"outcome": "applied", "identityId": id, "name": "Ada", "changed": true})
			before := w.everyTable()
			requireReply(rename("Alice", "Eve", id), 0, map[string]any{"outcome": "conflict", "identityId": id, "name": "Ada"})
			requireReply(rename("Ada", "Ada", id), 0, map[string]any{"outcome": "applied", "identityId": id, "name": "Ada", "changed": false})
			if taken := rename("Ada", "BOB", id); taken.status != 1 || field(taken.body, "error.code") != "NAME_ALREADY_ACTIVE" {
				t.Fatalf("taken %v", taken)
			}
			if !reflect.DeepEqual(w.everyTable(), before) {
				t.Fatal("refused renames changed stored rows")
			}
			requireSubset(t, w.jsonCommand("identity", "mv", "Ada", "Eve"), map[string]any{"renamed": true, "previousName": "Ada", "identity.id": id, "identity.name": "Eve"})
			requireReply(rename("Ada", "Other", id), 0, map[string]any{"outcome": "conflict", "identityId": id, "name": "Eve"})
			w.jsonCommand("rm", "Eve", "--force")
			if successor := w.createdIdentity(id)["id"]; successor == id {
				t.Fatal("the successor reused the UUID")
			}
			afterRetirement := w.everyTable()
			requireReply(rename("Eve", "Other", id), 0, map[string]any{"outcome": "not-found", "identityId": id})
			if !reflect.DeepEqual(w.everyTable(), afterRetirement) {
				t.Fatal("renaming a retired UUID changed stored rows")
			}
			if invalid := rename("Eve", "Other", "Alice"); invalid.status != 1 || field(invalid.body, "error.code") != "API_INPUT_INVALID" {
				t.Fatalf("invalid %v", invalid)
			}
			if operations, _ := w.api("capabilities", map[string]any{}, "").body["operations"].([]any); !containsValue(operations, "identity.rename") {
				t.Fatalf("operations %v", operations)
			}
		})
	})
	// Ported: shares room resources and rejects stale or unattributed writes
	// without mutation.
	t.Run("room resources", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			alice := w.createdIdentity("Alice")["id"].(string)
			roomID := newUUID()
			input := map[string]any{"roomId": roomID, "room": map[string]any{"expectedRevision": 0, "name": "Team", "memberIds": []string{alice}}}
			if unattributed := w.api("rooms.write", input, ""); unattributed.status != 1 {
				t.Fatalf("unattributed %v", unattributed)
			}
			if missing := w.api("rooms.write", input, "missing"); field(missing.body, "error.code") != "NAME_NOT_FOUND" {
				t.Fatalf("missing %v", missing)
			}
			created := w.api("rooms.write", input, "Alice")
			want := map[string]any{"id": roomID, "name": "Team", "revision": 1.0, "retired": false, "memberIds": []any{alice}}
			if created.status != 0 || !reflect.DeepEqual(created.body, want) {
				t.Fatalf("created %v", created)
			}
			stale := map[string]any{"roomId": roomID, "room": map[string]any{"expectedRevision": 0, "name": "Wrong", "memberIds": []string{alice}}}
			if refused := w.api("rooms.write", stale, alice); refused.status != 1 {
				t.Fatalf("stale %v", refused)
			}
			if shown := w.jsonCommand("room", "show", roomID)["room"]; !reflect.DeepEqual(shown, want) {
				t.Fatalf("shown %v", shown)
			}
		})
	})
	// Ported: records who made a request: a person by default, automation
	// only when an extension declares it.
	t.Run("request origin", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			sender := w.createdIdentity("Sender")["id"].(string)
			recipient := w.createdIdentity("Recipient")["id"].(string)
			// A person's message that looks like a scheduler notice stays a person's.
			const message = "▚ ⏱ product c1 · every 30m · added by Ben"
			base := func(operationID string, extra map[string]any) map[string]any {
				input := map[string]any{"recipientIds": []string{recipient}, "message": message, "operationId": operationID}
				for key, value := range extra {
					input[key] = value
				}
				return input
			}
			typed := w.api("dispatch.create", base(newUUID(), nil), sender)
			operationID := newUUID()
			automated := w.api("dispatch.create", base(operationID, map[string]any{"origin": "automation"}), sender)
			if typed.status != 0 || automated.status != 0 {
				t.Fatalf("dispatches %v %v", typed, automated)
			}
			// The origin is part of the intent: the other value conflicts, the same replays.
			if conflict := w.api("dispatch.create", base(operationID, nil), sender); conflict.status != 1 {
				t.Fatalf("conflict %v", conflict)
			}
			receipt := withoutKey(automated.body, "wake")
			if replay := w.api("dispatch.create", base(operationID, map[string]any{"origin": "automation"}), sender); !reflect.DeepEqual(replay.body, receipt) {
				t.Fatalf("replay %v, want %v", replay.body, receipt)
			}
			for _, origin := range []any{"person", "robot", "", true} {
				if rejected := w.api("dispatch.create", base(newUUID(), map[string]any{"origin": origin}), sender); rejected.status != 1 || field(rejected.body, "error.code") != "API_INPUT_INVALID" {
					t.Fatalf("origin %v: %v", origin, rejected)
				}
			}
			talked := w.jsonCommand("talk", "Recipient", message, "--detach", "--identity", "Sender")
			w.jsonCommand("rename", "Sender", "Renamed")
			listed := w.api("requests.list", map[string]any{"recipientId": recipient, "limit": 50}, "")
			if listed.status != 0 {
				t.Fatalf("list %v", listed)
			}
			origins := map[any]any{}
			for _, item := range listed.body["items"].([]any) {
				item := item.(map[string]any)
				origins[item["requestId"]] = item["origin"]
			}
			first := func(reply apiReply) any { return reply.body["items"].([]any)[0].(map[string]any)["requestId"] }
			if len(origins) != 3 || origins[first(typed)] != "person" || origins[first(automated)] != "automation" || origins[talked["requestId"]] != "person" {
				t.Fatalf("origins %v", origins)
			}
			if detail := w.api("requests.show", map[string]any{"requestId": first(automated)}, ""); detail.body["origin"] != "automation" {
				t.Fatalf("detail %v", detail.body)
			}
		})
	})
	// Ported: recovers immutable dispatches and pages concurrent history
	// without acknowledging work.
	t.Run("dispatch recovery", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			sender := w.createdIdentity("Sender")["id"].(string)
			recipient := w.createdIdentity("Recipient")["id"].(string)
			attempts := func() []map[string]any { return w.rows("SELECT * FROM request_attempts ORDER BY request_id") }
			input := func(operationID, message string) map[string]any {
				return map[string]any{"operationId": operationID, "recipientIds": []string{recipient}, "message": message}
			}
			operationID := newUUID()
			first := w.api("dispatch.create", input(operationID, "Exact\nmessage"), sender)
			requireSubset(t, first.body, map[string]any{"wake.status": "unavailable", "wake.paneAttempted": false, "wake.agentProcessed": nil})
			items := first.body["items"].([]any)
			if first.status != 0 || len(items) != 1 {
				t.Fatalf("first %v", first)
			}
			requestID, _ := items[0].(map[string]any)["requestId"].(string)
			if !reflect.DeepEqual(items[0], map[string]any{"recipientId": recipient, "requestId": requestID, "acceptance": "queued"}) || requestID == "" {
				t.Fatalf("item %v", items[0])
			}
			receipt := withoutKey(first.body, "wake")
			accepted := attempts()
			if replay := w.api("dispatch.create", input(operationID, "Exact\nmessage"), sender); replay.status != 0 || !reflect.DeepEqual(replay.body, receipt) {
				t.Fatalf("replay %v", replay)
			}
			if !reflect.DeepEqual(attempts(), accepted) {
				t.Fatal("the replay changed attempts")
			}
			if changed := w.api("dispatch.create", input(operationID, "Changed"), sender); changed.status != 1 {
				t.Fatalf("changed %v", changed)
			}
			if shown := w.api("dispatch.show", map[string]any{"operationId": operationID}, ""); !reflect.DeepEqual(shown.body, receipt) {
				t.Fatalf("shown %v", shown.body)
			}
			w.api("dispatch.create", input(newUUID(), "Second"), sender)
			page := w.api("requests.list", map[string]any{"recipientId": recipient, "limit": 1}, "")
			if page.status != 0 || len(page.body["items"].([]any)) != 1 || page.body["nextBefore"] == nil {
				t.Fatalf("page %v", page)
			}
			w.api("dispatch.create", input(newUUID(), "Newer"), sender)
			incoming := w.jsonCommand("x", "show", requestID, "--incoming", "--identity", recipient)
			w.jsonCommand("reply", requestID, "--receipt", field(incoming, "exchange.reply.receipt").(string), "--message", "Final after first page")
			before := attempts()
			next := w.api("requests.list", map[string]any{"recipientId": recipient, "limit": 1, "before": page.body["nextBefore"]}, "")
			if next.body["items"].([]any)[0].(map[string]any)["requestId"] != requestID {
				t.Fatalf("next %v", next)
			}
			detail := w.api("requests.show", map[string]any{"requestId": requestID}, "")
			requireSubset(t, detail.body, map[string]any{"prompt.status": "retained", "prompt.message": "Exact\nmessage", "sender.identityId": sender,
				"final.status": "retained", "final.response": "Final after first page"})
			if detail.status != 0 || !reflect.DeepEqual(attempts(), before) {
				t.Fatal("reads changed attempts")
			}
		})
	})
}

func containsValue(values []any, want any) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func withoutKey(value map[string]any, key string) map[string]any {
	copied := map[string]any{}
	for k, v := range value {
		if k != key {
			copied[k] = v
		}
	}
	return copied
}

func TestAPICommandProcessAttention(t *testing.T) {
	// Ported: acknowledges an answered request at its revision through
	// requests.ack and the answers view.
	t.Run("answered acknowledgement", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			sender := w.createdIdentity("Ack Sender")["id"].(string)
			recipient := w.createdIdentity("Ack Recipient")["id"].(string)
			sent := w.api("dispatch.create", map[string]any{"operationId": newUUID(), "recipientIds": []string{recipient}, "message": "Question"}, sender)
			if sent.status != 0 {
				t.Fatalf("dispatch %v", sent)
			}
			requestID := sent.body["items"].([]any)[0].(map[string]any)["requestId"].(string)
			shown := w.jsonCommand("x", "show", requestID, "--incoming", "--identity", recipient)
			w.jsonCommand("reply", requestID, "--receipt", field(shown, "exchange.reply.receipt").(string), "--message", "Answer")
			answer := func() map[string]any {
				return w.api("requests.list", map[string]any{"originatorId": sender, "view": "answers"}, "").body["items"].([]any)[0].(map[string]any)
			}
			unread := answer()
			requireSubset(t, unread, map[string]any{"requestId": requestID, "answer": "final", "acknowledged": false})
			revision := unread["revision"].(float64)
			ack := func(revision float64, caller string) map[string]any {
				return w.api("requests.ack", map[string]any{"items": []any{map[string]any{"requestId": requestID, "revision": revision}}}, caller).body["items"].([]any)[0].(map[string]any)
			}
			// A stale revision leaves it unread and names the current one.
			requireSubset(t, ack(revision-1, sender), map[string]any{"status": "conflict", "current": revision})
			if answer()["acknowledged"] != false {
				t.Fatal("a stale ack read the answer")
			}
			// Only the originator's own request is found.
			if got := ack(revision, recipient)["status"]; got != "notFound" {
				t.Fatalf("recipient ack %v", got)
			}
			// The exact revision reads it once, and x agrees nothing is left.
			for _, want := range []string{"acknowledged", "already"} {
				if got := ack(revision, sender)["status"]; got != want {
					t.Fatalf("ack %v, want %s", got, want)
				}
			}
			if answer()["acknowledged"] != true {
				t.Fatal("the answer stayed unread")
			}
			if items := w.jsonCommand("x", "--identity", sender)["items"].([]any); len(items) != 0 {
				t.Fatalf("x items %v", items)
			}
		})
	})
	// Ported: scopes identity-retirement hooks to their consumer through the
	// public API.
	t.Run("retirement hooks", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			ada := w.createdIdentity("Ada")["id"].(string)
			hook := func(consumer string) map[string]any {
				return map[string]any{"consumer": consumer, "identityId": ada, "reference": "scope-a"}
			}
			requireBody := func(reply apiReply, want map[string]any) {
				t.Helper()
				if !reflect.DeepEqual(reply.body, want) {
					t.Fatalf("got %v, want %v", reply.body, want)
				}
			}
			requireBody(w.api("identityHooks.register", hook("tmt-office"), ""), map[string]any{"state": "registered"})
			requireBody(w.api("identityHooks.pending", map[string]any{"consumer": "tmt-office", "limit": 16}, ""), map[string]any{"hooks": []any{}, "pending": 0.0})
			if early := w.api("identityHooks.attempt", hook("tmt-office"), ""); early.status != 1 || field(early.body, "error.code") != "HOOK_NOT_PENDING" {
				t.Fatalf("early %v", early)
			}
			w.jsonCommand("rm", "Ada", "--force")
			// Registration after retirement is pending at once.
			requireBody(w.api("identityHooks.register", hook("other"), ""), map[string]any{"state": "pending"})
			requireBody(w.api("identityHooks.pending", map[string]any{"consumer": "tmt-office", "limit": 16}, ""),
				map[string]any{"hooks": []any{map[string]any{"identityId": ada, "reference": "scope-a", "attemptCount": 0.0}}, "pending": 1.0})
			if foreign := w.api("identityHooks.ack", hook("third"), ""); field(foreign.body, "error.code") != "HOOK_NOT_FOUND" {
				t.Fatalf("foreign %v", foreign)
			}
			requireBody(w.api("identityHooks.attempt", hook("tmt-office"), ""), map[string]any{"recorded": true})
			requireBody(w.api("identityHooks.ack", hook("tmt-office"), ""), map[string]any{"acknowledged": true})
			requireBody(w.api("identityHooks.ack", hook("tmt-office"), ""), map[string]any{"acknowledged": false})
			if pending := w.api("identityHooks.pending", map[string]any{"consumer": "other", "limit": 16}, "").body["pending"]; pending != 1.0 {
				t.Fatalf("other pending %v", pending)
			}
		})
	})
}

func requestIDs(reply apiReply) []any {
	var ids []any
	for _, row := range reply.body["items"].([]any) {
		ids = append(ids, row.(map[string]any)["requestId"])
	}
	return ids
}

// Ported: reads bounded originator results across recipients without
// mutating durable state.
func TestAPICommandProcessOriginatorResults(t *testing.T) {
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		sender := w.createdIdentity("Results Sender")["id"].(string)
		outsider := w.createdIdentity("Other Sender")["id"].(string)
		recipients := []string{w.createdIdentity("One")["id"].(string), w.createdIdentity("Two")["id"].(string)}
		// Direction controls are neutralized without altering RTL, script or emoji data.
		const controls = "؜‎‏‪‫‬‭‮⁦⁧⁨⁩"
		const language = "עברית العربية می‌روم 👩‍💻 ✈️"
		hostile := "Reply 0" + controls + language + "\r\nSecond line"
		send := func(from, to, message string) string {
			t.Helper()
			sent := w.api("dispatch.create", map[string]any{"operationId": newUUID(), "recipientIds": []string{to}, "message": message}, from)
			if sent.status != 0 {
				t.Fatalf("dispatch %v", sent)
			}
			return sent.body["items"].([]any)[0].(map[string]any)["requestId"].(string)
		}
		answer := func(requestID, recipient, body string) {
			t.Helper()
			shown := w.jsonCommand("x", "show", requestID, "--incoming", "--identity", recipient)
			w.jsonCommand("reply", requestID, "--receipt", field(shown, "exchange.reply.receipt").(string), "--message", body)
		}
		var ids []string
		for i := range 10 {
			recipient := recipients[i%2]
			id := send(sender, recipient, fmt.Sprintf("Prompt %d", i))
			ids = append(ids, id)
			body := fmt.Sprintf("Reply %d\tdata\r\nSecond line", i)
			if i == 0 {
				body = hostile
			}
			answer(id, recipient, body)
		}
		send(sender, recipients[0], "Not a result")
		answer(send(outsider, recipients[0], "Other originator"), recipients[0], "Foreign final")
		// Make submission order deterministic, including a late final on the oldest request.
		now := time.Now().UnixMilli()
		for i, id := range ids {
			at := now - 1000 + int64(i)
			if i == 0 {
				at = now - 1000 + 11
			}
			w.mutate("UPDATE request_attempts SET response_submitted_at_ms = "+sqlInt(at)+" WHERE request_id = "+sqlText(id),
				"UPDATE request_responses SET submitted_at_ms = "+sqlInt(at)+" WHERE request_id = "+sqlText(id))
		}
		w.jsonCommand("x", "ackall", "--identity", sender)
		before := w.everyTable()
		list := func(input map[string]any) apiReply {
			t.Helper()
			return w.api("requests.list", input, "")
		}
		with := func(base map[string]any, extra map[string]any) map[string]any {
			out := map[string]any{}
			for k, v := range base {
				out[k] = v
			}
			for k, v := range extra {
				out[k] = v
			}
			return out
		}
		input := map[string]any{"originatorId": sender, "view": "results"}
		first := list(input)
		want := []any{ids[0]}
		for i := 9; i >= 3; i-- {
			want = append(want, ids[i])
		}
		if first.status != 0 || !reflect.DeepEqual(requestIDs(first), want) {
			t.Fatalf("first page %v", requestIDs(first))
		}
		top := first.body["items"].([]any)[0].(map[string]any)
		requireSubset(t, top, map[string]any{"recipientId": recipients[0], "kind": "request", "preview": "Prompt 0",
			"responsePreview": "Reply 0            " + language, "previewTruncated": true,
			"final.status": "retained", "final.submittedAtMs": float64(now - 989)})
		if _, leaked := top["final"].(map[string]any)["response"]; leaked {
			t.Fatalf("list carried the body %v", top)
		}
		if !reflect.DeepEqual(first.body["nextBefore"], map[string]any{"submittedAtMs": float64(now - 997), "requestId": ids[3]}) {
			t.Fatalf("nextBefore %v", first.body["nextBefore"])
		}
		next := list(with(input, map[string]any{"before": first.body["nextBefore"]}))
		if !reflect.DeepEqual(requestIDs(next), []any{ids[2], ids[1]}) || next.body["nextBefore"] != nil {
			t.Fatalf("next page %v", next.body)
		}
		all := list(with(input, map[string]any{"limit": 50}))
		if len(all.body["items"].([]any)) != 10 {
			t.Fatalf("all %v", requestIDs(all))
		}
		// The answers view lists the same finals as metadata under its own cursor.
		answers := map[string]any{"originatorId": sender, "view": "answers"}
		answered := list(with(answers, map[string]any{"limit": 50}))
		if answered.status != 0 || !reflect.DeepEqual(requestIDs(answered), requestIDs(all)) || answered.body["nextBefore"] != nil {
			t.Fatalf("answers %v", answered.body)
		}
		head := answered.body["items"].([]any)[0].(map[string]any)
		if _, ok := head["revision"].(float64); !ok || !reflect.DeepEqual(withoutKey(head, "revision"), map[string]any{"requestId": ids[0], "kind": "request",
			"sender": map[string]any{"kind": "explicit", "identityId": sender}, "recipientId": recipients[0],
			"answeredAtMs": float64(now - 989), "answer": "final", "acknowledged": true}) {
			t.Fatalf("answer row %v", head)
		}
		answerFirst := list(with(answers, map[string]any{"limit": 3}))
		if !reflect.DeepEqual(answerFirst.body["nextBefore"], map[string]any{"answeredAtMs": float64(now - 992), "requestId": ids[8]}) {
			t.Fatalf("answers cursor %v", answerFirst.body["nextBefore"])
		}
		answerNext := list(with(answers, map[string]any{"limit": 50, "before": answerFirst.body["nextBefore"]}))
		if !reflect.DeepEqual(append(requestIDs(answerFirst), requestIDs(answerNext)...), requestIDs(answered)) {
			t.Fatal("answer pages differ from the whole list")
		}
		refuse := func(inputs ...map[string]any) {
			t.Helper()
			for _, invalid := range inputs {
				if rejected := list(invalid); rejected.status != 1 || field(rejected.body, "error.code") != "API_INPUT_INVALID" {
					t.Fatalf("%v: %v", invalid, rejected)
				}
			}
		}
		refuse(with(answers, map[string]any{"recipientId": recipients[0]}), with(answers, map[string]any{"roomId": newUUID()}),
			with(answers, map[string]any{"limit": 51}), with(answers, map[string]any{"before": map[string]any{"submittedAtMs": now, "requestId": ids[0]}}))
		// One recipient's finals, paged by the same submission cursor.
		one := with(input, map[string]any{"recipientId": recipients[1]})
		forOne := list(with(one, map[string]any{"limit": 50}))
		ordered := requestIDs(forOne)
		if forOne.status != 0 || len(ordered) != 5 {
			t.Fatalf("one recipient %v", ordered)
		}
		for _, row := range forOne.body["items"].([]any) {
			if row.(map[string]any)["recipientId"] != recipients[1] {
				t.Fatalf("row %v", row)
			}
		}
		var paged []any
		var cursor any
		for {
			request := with(one, map[string]any{"limit": 2})
			if cursor != nil {
				request["before"] = cursor
			}
			page := list(request)
			if page.status != 0 {
				t.Fatalf("page %v", page)
			}
			paged = append(paged, requestIDs(page)...)
			if cursor = page.body["nextBefore"]; cursor == nil {
				break
			}
		}
		if !reflect.DeepEqual(paged, ordered) {
			t.Fatalf("paged %v, want %v", paged, ordered)
		}
		refuse(with(input, map[string]any{"roomId": newUUID()}), with(input, map[string]any{"recipientId": "not-a-uuid"}),
			with(input, map[string]any{"recipientId": recipients[0], "roomId": newUUID()}),
			with(input, map[string]any{"recipientId": recipients[0], "before": map[string]any{"preparedAtMs": now, "requestId": ids[0]}}),
			with(input, map[string]any{"limit": 51}), with(input, map[string]any{"before": map[string]any{"preparedAtMs": now, "requestId": ids[0]}}))
		detail := w.api("requests.show", map[string]any{"requestId": ids[0]}, "")
		requireSubset(t, detail.body, map[string]any{"final.status": "retained", "final.response": hostile})
		if detail.status != 0 || !reflect.DeepEqual(w.everyTable(), before) {
			t.Fatal("result reads changed stored rows")
		}
		// Expired or missing bodies keep truthful headers and are not cleaned by this read.
		w.mutate("UPDATE request_responses SET submitted_at_ms = "+sqlInt(now-dayMs)+", response_expires_at_ms = "+sqlInt(now-1)+" WHERE request_id = "+sqlText(ids[1]),
			"UPDATE request_attempts SET response_submitted_at_ms = "+sqlInt(now-dayMs)+" WHERE request_id = "+sqlText(ids[1]),
			"DELETE FROM request_responses WHERE request_id = "+sqlText(ids[2]))
		expiredBefore := w.everyTable()
		expired := list(with(input, map[string]any{"limit": 50}))
		rows := map[any]map[string]any{}
		for _, row := range expired.body["items"].([]any) {
			rows[row.(map[string]any)["requestId"]] = row.(map[string]any)
		}
		requireSubset(t, rows[ids[1]], map[string]any{"final.status": "expired", "responsePreview": nil, "previewTruncated": false})
		requireSubset(t, rows[ids[2]], map[string]any{"final.status": "unavailable", "responsePreview": nil, "previewTruncated": false})
		if expired.status != 0 || !reflect.DeepEqual(w.everyTable(), expiredBefore) {
			t.Fatal("listing expired results changed stored rows")
		}
	})
}
