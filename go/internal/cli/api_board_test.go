package cli

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestBoardRoomsAndInboxMatchCLIWithoutAcknowledging(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		recipient := w.createdIdentity("Recipient")["id"].(string)
		w.createdIdentity("Sender")
		for _, populated := range []bool{false, true} {
			wantRooms, wantItems := 0, 0
			if populated {
				wantRooms, wantItems = 1, 2
				w.jsonCommand("room", "create", "squad-test")
				w.jsonCommand("room", "join", "squad-test", "--identity", recipient)
				for _, message := range []string{"one", "two"} {
					w.jsonCommand("talk", "Recipient", message, "--detach", "--identity", "Sender")
				}
			}
			rooms := w.jsonCommand("room", "list")
			inbox := w.jsonCommand("inbox", "--identity", recipient)
			page := w.jsonCommand("inbox", "--identity", recipient, "--limit", "1")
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
		w.jsonCommand("config", "set", "user.name", "Board Ada", "--global")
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

func TestBoardMembersMatchesLSForLiveUnboundOfflineAndLostBindings(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, base *cliProcessWorld) {
		w, server := base.paneCaller()
		newPane := func() string {
			return strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "/bin/sh", "-c", "sleep 300"))
		}
		bindSaved := func(name, pane string) string {
			id := w.createdIdentity(name)["id"].(string)
			w.jsonCommand("add", pane, name)
			return id
		}

		// 1. Live tmux-bound member with an admitted remembered session, live runtime and activity.
		livePane := newPane()
		liveID := bindSaved("live-bound", livePane)
		bindingRows := w.rows(fmt.Sprintf("SELECT pane_pid, pane_incarnation FROM bindings WHERE identity_id = '%s'", liveID))
		if len(bindingRows) != 1 {
			t.Fatalf("expected 1 binding for live-bound, got %v", bindingRows)
		}
		livePID := bindingRows[0]["pane_pid"]
		liveStart := bindingRows[0]["pane_incarnation"].(string)
		liveState := fmt.Sprintf(
			`{"model":"claude-sonnet-4","usage":{"tokens":1234,"windowTokens":200000,"observedAtMs":1000},"activity":{"session":"claude-live-1","pid":%v,"start":%q,"state":"working","turn":null,"sinceMs":1000,"lastActivityMs":1500}}`,
			livePID, liveStart,
		)
		w.mutate(
			fmt.Sprintf(
				`UPDATE bindings SET runtime_state='running', runtime_pid=%v, runtime_start_identity='%s', observed_provider_session_id='claude-live-1', last_transition='started', last_verified_at=1 WHERE identity_id='%s'`,
				livePID, liveStart, liveID,
			),
			fmt.Sprintf(
				`INSERT INTO identity_session_preferences(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id, driver_state_version, driver_state) VALUES ('%s', 'claude', 'claude', 'default', 'claude-live-1', 3, '%s')`,
				liveID, liveState,
			),
		)

		// 2. Unbound live tmux-bound member with a remembered session and a start refusal.
		unboundRefusalPane := newPane()
		unboundRefusalID := bindSaved("unbound-refusal", unboundRefusalPane)
		w.mutate(
			fmt.Sprintf(
				`UPDATE bindings SET runtime_start_refusal='{"reason":"admission_refused","atMs":2000}', last_verified_at=1 WHERE identity_id='%s'`,
				unboundRefusalID,
			),
			fmt.Sprintf(
				`INSERT INTO identity_session_preferences(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id) VALUES ('%s', 'codex', 'codex', 'embedded', 'codex-unbound-1')`,
				unboundRefusalID,
			),
		)

		// 3. Unbound live tmux-bound member with no remembered session.
		unboundPlainPane := newPane()
		bindSaved("unbound-plain", unboundPlainPane)

		// 4. Offline saved members (with and without a remembered session).
		offlineRememberedID := w.createdIdentity("offline-remembered")["id"].(string)
		w.mutate(fmt.Sprintf(
			`INSERT INTO identity_session_preferences(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id) VALUES ('%s', 'codex', 'codex', 'embedded', 'codex-offline-1')`,
			offlineRememberedID,
		))
		w.createdIdentity("offline-bare")

		// 5. Lost bindings (saved and temporary) whose panes are killed before any read.
		lostSavedPane := newPane()
		lostSavedID := bindSaved("lost-saved", lostSavedPane)
		lostTempPane := newPane()
		w.jsonCommand("add", lostTempPane, "lost-temp")
		server.Run("kill-pane", "-t", lostSavedPane)
		server.Run("kill-pane", "-t", lostTempPane)

		before := w.everyTable()

		// Read board.members from outside tmux (no TMUX/TMUX_PANE, as Ops does)
		// both single-shot and over a persistent session before ls reconciles.
		outside := w.outside()
		once := outside.api("board.members", map[string]any{}, "")
		if once.status != 0 {
			t.Fatalf("board.members once failed: %+v", once)
		}
		sessionRes := outside.must(outside.start(outside.sandbox, nil, []byte(apiLine("board.members", map[string]any{})+"\n"), "api", "--session"))
		frames := ndjsonFrames(t, sessionRes.Stdout)
		if sessionRes.ExitCode != 0 || len(sessionRes.Stderr) != 0 || len(frames) != 1 {
			t.Fatalf("board.members session failed: %+v stderr=%q", frames, sessionRes.Stderr)
		}
		if !reflect.DeepEqual(before, w.everyTable()) {
			t.Fatal("board.members modified SQLite rows")
		}

		// Now run ls --json as the oracle (which also reconciles lost/active rows).
		listed := outside.jsonCommand("ls")
		if !reflect.DeepEqual(once.body, listed) {
			t.Fatalf("board.members (once) != ls --json\ngot:  %#v\nwant: %#v", once.body, listed)
		}
		if !reflect.DeepEqual(frames[0], listed) {
			t.Fatalf("board.members (session) != ls --json\ngot:  %#v\nwant: %#v", frames[0], listed)
		}

		// Verify ls actually reconciled what board.members left untouched.
		if got := w.rows(fmt.Sprintf("SELECT id FROM bindings WHERE identity_id = '%s'", lostSavedID)); len(got) != 0 {
			t.Fatalf("expected ls to detach lost-saved binding, still have %v", got)
		}
		if got := w.rows("SELECT id FROM identities WHERE name = 'lost-temp' AND retired_at_ms IS NULL"); len(got) != 0 {
			t.Fatalf("expected ls to retire lost-temp, still have %v", got)
		}

		// Verify concrete host and session evidence fields on each member kind.
		byName := map[string]map[string]any{}
		for _, item := range once.body["identities"].([]any) {
			row := item.(map[string]any)
			byName[row["name"].(string)] = row
		}
		if _, exists := byName["lost-temp"]; exists {
			t.Fatal("lost-temp should be omitted from board.members")
		}

		live := byName["live-bound"]
		if live["presence"] != "active" || field(live, "location.host") != "tmux" ||
			live["pane"] != livePane || live["runningDriver"] != "claude" ||
			live["hue"] != "amber" || live["driverSupport"] != "full" ||
			field(live, "resume.session") != "claude-live-1" ||
			field(live, "resume.model") != "claude-sonnet-4" ||
			field(live, "session.unbound") != false ||
			field(live, "session.activity.state") != "working" {
			t.Fatalf("unexpected live-bound evidence: %#v", live)
		}

		unboundRefusal := byName["unbound-refusal"]
		if unboundRefusal["presence"] != "active" || field(unboundRefusal, "location.host") != "tmux" ||
			unboundRefusal["pane"] != unboundRefusalPane || unboundRefusal["driverSupport"] != "full" ||
			field(unboundRefusal, "resume.session") != "codex-unbound-1" ||
			field(unboundRefusal, "session.unbound") != true ||
			field(unboundRefusal, "session.startRefusal") == nil {
			t.Fatalf("unexpected unbound-refusal evidence: %#v", unboundRefusal)
		}

		unboundPlain := byName["unbound-plain"]
		if unboundPlain["presence"] != "active" || field(unboundPlain, "location.host") != "tmux" ||
			unboundPlain["pane"] != unboundPlainPane || field(unboundPlain, "session.unbound") != nil {
			t.Fatalf("unexpected unbound-plain evidence: %#v", unboundPlain)
		}

		offlineRem := byName["offline-remembered"]
		if offlineRem["presence"] != "offline" || offlineRem["pane"] != nil ||
			offlineRem["driverSupport"] != "full" || offlineRem["driver"] != "codex" ||
			field(offlineRem, "resume.session") != "codex-offline-1" {
			t.Fatalf("unexpected offline-remembered evidence: %#v", offlineRem)
		}

		offlineBare := byName["offline-bare"]
		if offlineBare["presence"] != "offline" || offlineBare["pane"] != nil ||
			offlineBare["driver"] != nil || offlineBare["address"] != nil {
			t.Fatalf("unexpected offline-bare evidence: %#v", offlineBare)
		}

		lostSaved := byName["lost-saved"]
		if lostSaved["presence"] != "offline" || lostSaved["pane"] != nil {
			t.Fatalf("unexpected lost-saved evidence: %#v", lostSaved)
		}
	})
}
