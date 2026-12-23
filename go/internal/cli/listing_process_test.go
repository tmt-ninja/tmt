package cli

import (
	"database/sql"
	"maps"
	"strings"
	"testing"
)

func (w *cliProcessWorld) savedIdentity(name, canonical string) map[string]any {
	w.t.Helper()
	identity := w.jsonCommand("identity", "create", name)["identity"].(map[string]any)
	requireJSONEqual(w.t, "public identity", identity, map[string]any{"id": identity["id"].(string), "name": name, "canonicalName": canonical, "lifetime": "saved"})
	return identity
}

func offlineListing(identity map[string]any) map[string]any {
	row := maps.Clone(identity)
	row["presence"] = "offline"
	row["pane"], row["address"], row["driver"], row["command"] = nil, nil, nil, ""
	row["session"] = map[string]any{"unbound": nil, "learning": nil, "startRefusal": nil, "activity": map[string]any{"state": "unknown", "sinceMs": nil, "lastActivityMs": nil, "providers": map[string]any{}}}
	return row
}

func TestOfflineListingProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		identity := w.savedIdentity("Offline Agent", "offline agent")
		row := offlineListing(identity)
		requireJSONEqual(t, "global listing", w.jsonCommand("ls"), map[string]any{"identities": []any{row}})
		requireJSONEqual(t, "named listing", w.jsonCommand("list", "offline agent"), map[string]any{
			"target": "offline agent", "identity": identity, "presence": "offline", "pane": nil, "address": nil, "driver": nil, "session": row["session"],
		})
		w.preflightError(3, "NAME_NOT_FOUND", "list", "missing")
		w.requireText("SAVED 1\n    offline: Offline Agent\n", "ls")
		w.requireText("SAVED 1\n  ○  Offline Agent  -\n", "ls", "--all")
		w.requireText("Offline Agent\n  lifetime  saved\n  state     ○ offline\n  address   -\n  pane      -\n  target    -\n  cwd       -\n  command   -\n", "ls", "offline agent")
	})
}

func TestLifetimeListingProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.createIdentity("Keeper")
		w.requireText("SAVED 1\n  ○  Keeper  -\n", "ls", "--saved", "--all")
		w.requireText("No identities found.\nhint: "+w.binary+" name <name>\n", "ls", "--temp")
		here := w.run("ls", "--here")
		if here.ExitCode != 3 || len(here.Stdout) != 0 || !strings.Contains(string(here.Stderr), "needs a tmux pane") {
			t.Fatalf("--here: exit %d stdout %q stderr %q", here.ExitCode, here.Stdout, here.Stderr)
		}
		requireJSONEqual(t, "temp", w.jsonCommand("ls", "--temp"), map[string]any{"identities": []any{}})
	})
}

// The listing marks the person by the stored user=true entry alone: an agent
// that holds the wanted name first, or carries another user value, is no person.
func TestListingMarksThePersonProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		const login = "Ada"
		w.jsonCommand("config", "set", "user.name", login, "--global")
		caller, _ := w.paneCaller()
		caller.jsonCommand("name", login)
		w.createIdentity("Helper")
		w.jsonCommand("identity", "meta", "set", "user", "false", "--identity", "Helper")
		listed := func(document map[string]any) map[string]any {
			t.Helper()
			marks := map[string]any{}
			for _, item := range document["identities"].([]any) {
				row := item.(map[string]any)
				marks[row["name"].(string)] = row["person"]
			}
			return marks
		}
		requireJSONEqual(t, "before the person", listed(w.jsonCommand("ls")), map[string]any{login: nil, "Helper": nil})

		person := w.api("user.identity", map[string]any{}, "").body
		if person["name"] != login+"-user" || person["renamedFrom"] != login {
			t.Fatalf("user.identity = %v", person)
		}
		want := map[string]any{login: nil, "Helper": nil, login + "-user": true}
		requireJSONEqual(t, "ls --json", listed(w.jsonCommand("ls")), want)
		requireJSONEqual(t, "board.members", listed(w.api("board.members", map[string]any{}, "").body), want)
		// People still see the person, and a named result keeps its shape.
		w.requireOutput([]string{"ls"}, login+"-user")
		if _, has := w.jsonCommand("ls", login+"-user")["person"]; has {
			t.Fatal("a named result gained person")
		}

		// A rename keeps the mark; it never follows the name.
		w.jsonCommand("rename", login+"-user", "Someone")
		requireJSONEqual(t, "renamed", listed(w.jsonCommand("ls")), map[string]any{login: nil, "Helper": nil, "Someone": true})
	})
}

func TestUnicodeListingProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		// Fullwidth and decomposed names retain display bytes while canonical forms sort.
		var rows []any
		for _, pair := range [][2]string{{"A", "a"}, {"ＡＢ", "ab"}, {"Longest identity name", "longest identity name"}, {"e\u0301", "é"}} {
			rows = append(rows, offlineListing(w.savedIdentity(pair[0], pair[1])))
		}
		w.requireText("SAVED 4\n  ○  A                      -\n  ○  ＡＢ                   -\n  ○  Longest identity name  -\n  ○  e\u0301                      -\n", "ls", "--all")
		w.requireText("SAVED 4\n    offline: A · ＡＢ · Longest identity name · e\u0301\n", "ls")
		requireJSONEqual(t, "sorted listing", w.jsonCommand("ls"), map[string]any{"identities": rows})
	})
}

func TestForceRetirementProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		identity := w.savedIdentity("Retained Exchange", "retained exchange")
		id := identity["id"].(string)
		db, err := sql.Open("sqlite", w.database+"?_pragma=foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.ExecContext(w.ctx, `INSERT INTO request_attempts (
 attempt_id, request_id, identity_id, server_id, socket_path, server_pid,
 server_start_time, pane_id, pane_pid, wait_active, status,
 inject_preamble, cadence_reserved, prepared_at_ms, expires_at_ms,
 originator_kind, originator_identity_id, attention_revision
 ) VALUES (
 'attempt-retained', 'request-retained', ?, 'server-retained',
 '/tmp/retained.sock', 101, 'start-retained', '%12', 202, 0, 'sent',
 0, 0, 1700000000000, 1700000010000, 'explicit', ?, 1)`, id, id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(w.ctx, `INSERT INTO request_responses (
 request_id, attempt_id, server_id, socket_path, server_pid,
 server_start_time, pane_id, pane_pid, body, body_bytes, submitted_at_ms
 ) VALUES (
 'request-retained', 'attempt-retained', 'server-retained', '/tmp/retained.sock',
 101, 'start-retained', '%12', 202, 'retained exchange', 17, 1700000000200)`); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		check := func(retired bool) {
			t.Helper()
			owners := w.storedRows("SELECT id,retired_at_ms FROM identities")
			if len(owners) != 1 || owners[0]["id"] != id {
				t.Fatalf("owners %v", owners)
			}
			stamp := owners[0]["retired_at_ms"]
			if _, ok := stamp.(int64); retired && !ok || !retired && stamp != nil {
				t.Fatalf("retired %t, timestamp %v", retired, stamp)
			}
			requireJSONEqual(t, "attempt", w.storedRows("SELECT identity_id,originator_identity_id,status FROM request_attempts WHERE attempt_id='attempt-retained'"), []map[string]any{{"identity_id": id, "originator_identity_id": id, "status": "sent"}})
			requireJSONEqual(t, "response", w.storedRows("SELECT body,body_bytes FROM request_responses WHERE request_id='request-retained'"), []map[string]any{{"body": "retained exchange", "body_bytes": int64(17)}})
		}
		check(false)
		if got := w.preflightError(5, "CONFIRMATION_REQUIRED", "rm", "retained exchange"); got != "Saved identity removal requires --force. Its role and preamble will be removed; exchanges are retained." {
			t.Fatalf("confirmation: %q", got)
		}
		check(false)
		requireJSONEqual(t, "removed", w.jsonCommand("remove", "retained exchange", "--force"), map[string]any{"removed": true, "identity": identity})
		w.preflightError(3, "NAME_NOT_FOUND", "identity", "show", "retained exchange")
		check(true)
	})
}
