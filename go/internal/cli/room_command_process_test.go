package cli

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Ported from typescript/test/native/room.test.ts: shared local rooms through
// the built executable of each arm, with no tmux call (forEachOfflineRuntime)
// and request rows read through SQL.

var roomUUID = regexp.MustCompile(`^[0-9a-f-]{36}$`)

// room runs `room <args> --json` and requires a room with exactly the public
// fields.
func (w *cliProcessWorld) room(args ...string) map[string]any {
	w.t.Helper()
	doc := w.jsonCommand(append([]string{"room"}, args...)...)
	room, _ := doc["room"].(map[string]any)
	id, _ := room["id"].(string)
	_, name := room["name"].(string)
	_, revision := room["revision"].(float64)
	_, retired := room["retired"].(bool)
	_, members := room["memberIds"].([]any)
	if len(room) != 5 || !roomUUID.MatchString(id) || !name || !revision || !retired || !members {
		w.t.Fatalf("room %q: %v", args, doc)
	}
	return room
}

func (w *cliProcessWorld) requireFailure(status int, part string, args ...string) {
	w.t.Helper()
	result := w.run(append(args, "--json")...)
	if result.ExitCode != status || !strings.Contains(string(result.Stdout), part) {
		w.t.Fatalf("%q: want exit %d with %s, got exit %d stdout %q stderr %q", args, status, part, result.ExitCode, result.Stdout, result.Stderr)
	}
}

func withField(value map[string]any, key string, replacement any) map[string]any {
	copied := map[string]any{}
	for k, v := range value {
		copied[k] = v
	}
	copied[key] = replacement
	return copied
}

type dispatchItem struct {
	RecipientID string `json:"recipientId"`
	RequestID   string `json:"requestId"`
	Acceptance  string `json:"acceptance"`
}

func (w *cliProcessWorld) dispatch(args ...string) (items []dispatchItem, raw map[string]any) {
	w.t.Helper()
	raw = w.jsonCommand(args...)
	data, _ := json.Marshal(raw["items"])
	if err := json.Unmarshal(data, &items); err != nil {
		w.t.Fatalf("%q: %v", args, raw)
	}
	return items, raw
}

func TestRoomCommandProcess(t *testing.T) {
	// Ported: retires without deleting the roster and rejects new routing or
	// reusing the old UUID.
	t.Run("retire", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.jsonCommand("identity", "create", "Alice")
			original := w.room("create", "Design")
			id := original["id"].(string)
			joined := w.room("join", id, "--identity", "Alice")
			retired := w.room("retire", id)
			if want := withField(withField(joined, "retired", true), "revision", joined["revision"].(float64)+1); !reflect.DeepEqual(retired, want) {
				t.Fatalf("retired %v, want %v", retired, want)
			}
			for _, args := range [][]string{{"retire", id}, {"show", id}} {
				if got := w.room(args...); !reflect.DeepEqual(got, retired) {
					t.Fatalf("%q: %v", args, got)
				}
			}
			w.requireJSONOf(`{"rooms":[]}`, "room", "ls")
			for _, args := range [][]string{
				{"room", "show", "Design"},
				{"room", "send", id, "No new request", "--identity", "Alice"},
				{"room", "broadcast", id, "No new notice", "--identity", "Alice"},
				{"room", "join", id, "--identity", "Alice"},
				{"ls", "--room", id},
			} {
				w.requireFailure(3, "ROOM_NOT_FOUND", args...)
			}
			replacement := w.room("create", "Design")
			if replacement["id"] == id || len(replacement["memberIds"].([]any)) != 0 {
				t.Fatalf("replacement %v", replacement)
			}
			if got := w.room("show", "Design"); !reflect.DeepEqual(got, replacement) {
				t.Fatalf("show %v", got)
			}
		})
	})
	// Ported: scopes direct talk to one member and rejects outsiders without
	// fan-out.
	t.Run("direct talk", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			for _, name := range []string{"Sender", "Alice", "Bob", "Outside"} {
				w.jsonCommand("identity", "create", name)
			}
			design := w.room("create", "Design")["id"].(string)
			for _, name := range []string{"Alice", "Bob"} {
				w.room("join", design, "--identity", name)
			}
			options := []string{"--room", design, "--detach", "--identity", "Sender"}
			accepted := w.jsonCommand(append([]string{"talk", "Alice", "Only Alice should receive this"}, options...)...)
			w.errorOf(w.run(append(append([]string{"talk", "Outside", "No work for outsiders"}, options...), "--json")...), 1, "ROOM_RECIPIENT_NOT_MEMBER")
			received := w.jsonCommand("x", "show", accepted["requestId"].(string), "--incoming", "--identity", "Alice")
			if field(received, "exchange.roomId") != design || field(received, "exchange.prompt.message") != "Only Alice should receive this" {
				t.Fatalf("received %v", received)
			}
			if rows := w.rows("SELECT room_id FROM request_attempts"); !reflect.DeepEqual(rows, []map[string]any{{"room_id": design}}) {
				t.Fatalf("attempts %v", rows)
			}
		})
	})
	// Ported: listens and replies to historical room context after leave or
	// retire, without consuming another room.
	for _, change := range []string{"leave", "retire"} {
		t.Run("historical context after "+change, func(t *testing.T) {
			forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				w.calibrateTripwire()
				w.jsonCommand("identity", "create", "Alice")
				w.jsonCommand("identity", "create", "Sender")
				design := w.room("create", "Design")["id"].(string)
				review := w.room("create", "Review")["id"].(string)
				w.room("join", design, "--identity", "Alice")
				w.room("join", review, "--identity", "Alice")
				sentA, _ := w.dispatch("room", "send", design, "Design question", "--identity", "Sender")
				sentB, _ := w.dispatch("room", "send", review, "Review question", "--identity", "Sender")
				if len(sentA) != 1 || len(sentB) != 1 {
					t.Fatalf("sends %v %v", sentA, sentB)
				}
				a, b := sentA[0].RequestID, sentB[0].RequestID
				if change == "leave" {
					w.room("leave", design, "--identity", "Alice")
				} else {
					w.room("retire", design)
				}
				listen := []string{"x", "listen", "--identity", "Alice", "--timeout", "100ms", "--debounce", "1ms"}
				requireItems := func(doc map[string]any, reason string, want ...[2]string) {
					t.Helper()
					items, _ := doc["items"].([]any)
					if doc["reason"] != reason || len(items) != len(want) {
						t.Fatalf("listen %v", doc)
					}
					for i, pair := range want {
						item := items[i].(map[string]any)
						if item["requestId"] != pair[0] || item["roomId"] != pair[1] {
							t.Fatalf("listen item %v", item)
						}
					}
				}
				requireItems(w.jsonCommand(append(listen, "--room", design)...), "messages", [2]string{a, design})
				detail := w.jsonCommand("x", "show", a, "--incoming", "--identity", "Alice")
				if field(detail, "exchange.roomId") != design {
					t.Fatalf("detail %v", detail)
				}
				w.jsonCommand("reply", a, "--receipt", field(detail, "exchange.reply.receipt").(string), "--message", "Done after leaving")
				if result := w.jsonCommand("result", a); result["response"] != "Done after leaving" {
					t.Fatalf("result %v", result)
				}
				attention := w.jsonCommand("x", "--identity", "Sender")
				found := false
				for _, item := range attention["items"].([]any) {
					found = found || item.(map[string]any)["requestId"] == a
				}
				if !found {
					t.Fatalf("sender attention %v", attention)
				}
				w.jsonCommand("x", "ack", a, "--incoming", "--identity", "Alice", "--revision", encode(field(detail, "exchange.revision")))
				label := "Design"
				if change == "retire" {
					label = design
				}
				requireItems(w.jsonCommand(append(listen, "--room", label)...), "timeout")
				requireItems(w.jsonCommand(append(listen, "--room", "Review")...), "messages", [2]string{b, review})
			})
		})
	}
	// Ported: queues a frozen audience, safely replays, and distinguishes
	// no-reply broadcasts.
	t.Run("frozen audience and broadcasts", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			for _, name := range []string{"Sender", "Alice", "Bob"} {
				w.jsonCommand("identity", "create", name)
			}
			design := w.room("create", "Design")["id"].(string)
			send := []string{"room", "send", design, "Review together", "--identity", "Sender", "--operation-id", "11111111-1111-4111-8111-111111111111"}
			w.errorOf(w.run(append(send, "--json")...), 1, "ROOM_EMPTY")
			for _, name := range []string{"Alice", "Bob"} {
				w.room("join", design, "--identity", name)
			}
			items, accepted := w.dispatch(send...)
			if len(items) != 2 || items[0].Acceptance != "queued" || items[1].Acceptance != "queued" {
				t.Fatalf("accepted %v", accepted)
			}
			if _, replay := w.dispatch(send...); !reflect.DeepEqual(replay, accepted) {
				t.Fatalf("replay %v, want %v", replay, accepted)
			}
			w.room("leave", design, "--identity", "Bob")
			w.errorOf(w.run(append(send, "--json")...), 1, "DISPATCH_IDEMPOTENCY_CONFLICT")
			announcement, _ := w.dispatch("room", "broadcast", design, "Review starts now", "--identity", "Sender")
			if len(announcement) != 1 {
				t.Fatalf("broadcast %v", announcement)
			}
			id := announcement[0].RequestID
			if result := w.jsonCommand("result", id); result["status"] != "not_required" {
				t.Fatalf("result %v", result)
			}
			received := w.jsonCommand("x", "show", id, "--incoming", "--identity", "Alice")
			exchange := received["exchange"].(map[string]any)
			if _, reply := exchange["reply"]; reply || exchange["roomId"] != design || field(received, "exchange.final.status") != "not_required" {
				t.Fatalf("received %v", received)
			}
			activity := w.jsonCommand("x", "listen", "--identity", "Alice", "--room", design, "--timeout", "100ms", "--debounce", "1ms")
			found := false
			for _, item := range activity["items"].([]any) {
				item := item.(map[string]any)
				found = found || item["requestId"] == id && item["roomId"] == design && item["kind"] == "announcement"
			}
			if !found {
				t.Fatalf("activity %v", activity)
			}
			if rows := w.rows("SELECT count(*) AS count FROM request_attempts"); rows[0]["count"] != int64(3) {
				t.Fatalf("attempts %v", rows)
			}
			if rows := w.rows("SELECT DISTINCT room_id FROM request_attempts"); !reflect.DeepEqual(rows, []map[string]any{{"room_id": design}}) {
				t.Fatalf("rooms %v", rows)
			}
			if rows := w.rows("SELECT DISTINCT originator_kind FROM request_attempts"); !reflect.DeepEqual(rows, []map[string]any{{"originator_kind": "explicit"}}) {
				t.Fatalf("originators %v", rows)
			}
		})
	})
	// Ported: persists independent memberships and filters the existing
	// identity listing.
	t.Run("memberships", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			alice := w.createdIdentity("Alice")["id"].(string)
			bob := w.createdIdentity("Bob")["id"].(string)
			design := w.room("create", "Design")
			review := w.room("create", "Review")["id"].(string)
			if design["name"] != "Design" || design["revision"] != 1.0 || len(design["memberIds"].([]any)) != 0 {
				t.Fatalf("design %v", design)
			}
			joined := w.room("join", "Design", "--identity", "Alice")
			if joined["revision"] != 2.0 || !reflect.DeepEqual(joined["memberIds"], []any{alice}) {
				t.Fatalf("joined %v", joined)
			}
			if again := w.room("join", design["id"].(string), "--identity", "Alice"); !reflect.DeepEqual(again, joined) {
				t.Fatalf("repeat join %v", again)
			}
			w.room("join", review, "--identity", "Alice")
			w.room("join", review, "--identity", "Bob")
			listed := func(args ...string) []any {
				t.Helper()
				return w.jsonCommand(append([]string{"ls"}, args...)...)["identities"].([]any)
			}
			if got := listed("--room", design["id"].(string)); len(got) != 1 || got[0].(map[string]any)["id"] != alice || got[0].(map[string]any)["presence"] != "offline" {
				t.Fatalf("design listing %v", got)
			}
			if got := listed("--room", review); len(got) != 2 {
				t.Fatalf("review listing %v", got)
			}
			left := w.room("leave", "Design", "--identity", "Alice")
			if left["revision"] != 3.0 || len(left["memberIds"].([]any)) != 0 {
				t.Fatalf("left %v", left)
			}
			if again := w.room("leave", design["id"].(string), "--identity", "Alice"); !reflect.DeepEqual(again, left) {
				t.Fatalf("repeat leave %v", again)
			}
			members := []string{alice, bob}
			slices.Sort(members)
			if got := w.room("show", "Review")["memberIds"]; !reflect.DeepEqual(got, []any{members[0], members[1]}) {
				t.Fatalf("review members %v", got)
			}
			if got := listed("--room", "Design"); len(got) != 0 {
				t.Fatalf("design listing %v", got)
			}
			if got := listed(); len(got) != 2 {
				t.Fatalf("listing %v", got)
			}
			want := []map[string]any{{"room_id": review, "identity_id": members[0]}, {"room_id": review, "identity_id": members[1]}}
			if rows := w.rows("SELECT room_id, identity_id FROM office_meeting_members ORDER BY identity_id"); !reflect.DeepEqual(rows, want) {
				t.Fatalf("members %v", rows)
			}
		})
	})
	// Ported: rejects ambiguous labels, missing identities and malformed
	// commands without roster changes.
	t.Run("refusals", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			first, second := w.room("create", "Design"), w.room("create", "Design")
			ambiguous := w.run("room", "show", "Design", "--json")
			if ambiguous.ExitCode != 1 || !strings.Contains(string(ambiguous.Stdout), "ROOM_AMBIGUOUS") ||
				!strings.Contains(string(ambiguous.Stdout), first["id"].(string)) || !strings.Contains(string(ambiguous.Stdout), second["id"].(string)) {
				t.Fatalf("ambiguous %+v %q", ambiguous, ambiguous.Stdout)
			}
			w.requireFailure(3, "NAME_NOT_FOUND", "room", "join", first["id"].(string), "--identity", "Missing")
			w.requireFailure(1, "USAGE_ERROR", "ls", "Alice", "--room", first["id"].(string))
			for _, room := range []map[string]any{first, second} {
				if got := w.room("show", room["id"].(string)); !reflect.DeepEqual(got, room) {
					t.Fatalf("show %v, want %v", got, room)
				}
			}
		})
	})
}
