package cli

import (
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"reflect"
	"strings"
	"testing"
)

func TestBoardRoomsAndInboxMatchCLIWithoutAcknowledging(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		recipient := w.createdIdentity("Recipient")["id"].(string)
		sender := w.createdIdentity("Sender")["id"].(string)
		other := w.createdIdentity("Other")["id"].(string)
		for _, populated := range []bool{false, true} {
			wantRooms, wantItems := 0, 0
			if populated {
				wantRooms, wantItems = 1, 2
				w.jsonCommand("room", "create", "squad-test")
				w.jsonCommand("room", "join", "squad-test", "--identity", recipient)
				for _, message := range []string{"one", "two"} {
					w.jsonCommand("talk", "Recipient", message, "--detach", "--identity", "Sender")
				}
				wantItems++
				w.jsonCommand("talk", "Recipient", "three", "--detach", "--identity", "Other")
			}
			rooms := w.jsonCommand("room", "list")
			inbox := w.jsonCommand("inbox", "--identity", recipient)
			page := w.jsonCommand("inbox", "--identity", recipient, "--limit", "1")
			from := map[string]map[string]any{}
			for _, id := range []string{sender, other} {
				from[id] = w.jsonCommand("inbox", "--identity", recipient, "--from", id)
			}
			if populated && (len(from[sender]["items"].([]any)) != 2 || len(from[other]["items"].([]any)) != 1) {
				t.Fatalf("one sender's items: %v", from)
			}
			if page["more"] != populated || len(rooms["rooms"].([]any)) != wantRooms || len(inbox["items"].([]any)) != wantItems {
				t.Fatalf("unexpected fixture: %v %v", rooms, page)
			}
			before := w.everyTable()
			var requests strings.Builder
			var want []map[string]any
			for _, tc := range []struct {
				op    string
				input map[string]any
				doc   map[string]any
			}{
				{"board.rooms", map[string]any{}, rooms},
				{"board.inbox", map[string]any{"identityId": recipient}, inbox},
				{"board.inbox", map[string]any{"identityId": recipient, "limit": 1}, page},
				{"board.inbox", map[string]any{"identityId": recipient, "limit": 200}, inbox},
				{"board.inbox", map[string]any{"identityId": recipient, "originatorId": sender}, from[sender]},
				{"board.inbox", map[string]any{"identityId": recipient, "originatorId": other, "limit": 1}, from[other]},
			} {
				got := w.api(tc.op, tc.input, "")
				if got.status != 0 || !reflect.DeepEqual(got.body, tc.doc) {
					t.Fatalf("%s: %+v want %+v", tc.op, got, tc.doc)
				}
				requests.WriteString(apiLine(tc.op, tc.input) + "\n")
				want = append(want, tc.doc)
			}
			result := w.must(w.start(w.sandbox, nil, []byte(requests.String()), "api", "--session"))
			if got := ndjsonFrames(t, result.Stdout); result.ExitCode != 0 || len(result.Stderr) != 0 || !reflect.DeepEqual(got, want) {
				t.Fatalf("session %+v want %+v, stderr %q", got, want, result.Stderr)
			}
			missing := w.api("board.inbox", map[string]any{"identityId": newUUID()}, "")
			if missing.status != 1 || field(missing.body, "error.code") != "IDENTITY_NOT_FOUND" {
				t.Fatalf("missing recipient: %+v", missing)
			}
			if !reflect.DeepEqual(before, w.everyTable()) {
				t.Fatal("board read changed stored rows")
			}
		}
		w.requireNoTmux()
	})
}

// The board operations postdate the frozen native CLI. Use the ordinary
// commands of the same executable as the independent wire oracle.
func TestBoardSessionMatchesCLIWithoutChangingRecords(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		w.createdIdentity("Board Ada")
		storagetest.RecordUser(t, w.root, "Board Ada")
		listed := w.jsonCommand("ls")
		shown := w.jsonCommand("config", "show")
		flow := w.jsonCommand("x", "flow", "--since", "1h", "--bucket", "30m")
		before := w.everyTable()
		var stdin strings.Builder
		for _, op := range []string{"capabilities", "board.members", "board.config", "board.flow", "board.flow"} {
			stdin.WriteString(apiLine(op, map[string]any{}) + "\n")
		}
		result := w.must(w.start(w.sandbox, nil, []byte(stdin.String()), "api", "--session"))
		frames := ndjsonFrames(t, result.Stdout)
		if result.ExitCode != 0 || len(result.Stderr) != 0 || len(frames) != 5 {
			t.Fatalf("session %+v %q", frames, result.Stderr)
		}
		for _, op := range []string{"board.members", "board.config", "board.flow"} {
			if !containsValue(frames[0]["operations"].([]any), op) {
				t.Fatalf("unadvertised %s", op)
			}
		}
		if !reflect.DeepEqual(frames[1], listed) {
			t.Fatalf("members %+v want %+v", frames[1], listed)
		}
		config := map[string]any{
			"paths":      map[string]any{"global": field(shown, "paths.global")},
			"resolved":   map[string]any{"theme": field(shown, "resolved.theme"), "user": field(shown, "resolved.user")},
			"sources":    map[string]any{"user": field(shown, "sources.user")},
			"themeError": shown["themeError"],
		}
		if !reflect.DeepEqual(frames[2], config) {
			t.Fatalf("config %+v want %+v", frames[2], config)
		}
		for _, doc := range frames[3:] {
			if token, ok := doc["cursor"].(string); !ok || token == "" || doc["unchanged"] != false {
				t.Fatalf("missing full snapshot %+v", doc)
			}
			if !reflect.DeepEqual(doc["rows"], flow["rows"]) || doc["bucketMs"] != flow["bucketMs"] {
				t.Fatalf("flow %+v want %+v", doc, flow)
			}
		}
		if !reflect.DeepEqual(before, w.everyTable()) {
			t.Fatal("board reads changed stored rows")
		}
		w.requireNoTmux()
	})
}
