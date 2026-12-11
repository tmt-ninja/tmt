package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestRememberedClaudeStartInBuiltInTerminalMatchesNative pins native
// provider_hook_command.rs bind_remembered for a caller in a built-in
// terminal (CLI-29b2): a Claude started by hand in the terminal's shell
// sends SessionStart. A session nobody remembers gets the unbound hint
// (Caller::Unbound{marked: false}); the session saved Worker remembers
// binds Worker to the terminal's pane on the pty host. A third row starts
// Worker with run --host pty, unbinds it from inside its own pane and
// hands that pane to a Claude with Worker's remembered session. Rows: each
// start's hint and Worker's listing, on both runtimes.
func TestRememberedClaudeStartInBuiltInTerminalMatchesNative(t *testing.T) {
	const remembered = "22222222-2222-4222-8222-222222222222"
	const other = "33333333-3333-4333-8333-333333333333"
	bin := t.TempDir()
	fixture := filepath.Join(bin, "claude")
	if out, err := clitest.FixtureBuild(t.Context(), "-o", fixture, "../../../test/fixtures/fakehookcaller").CombinedOutput(); err != nil {
		t.Fatalf("build hook caller fixture: %v\n%s", err, out)
	}
	answers := map[string][]string{}
	// Not compared: each arm's session preference and binding rows after
	// the member-pane start, logged by the parent (run 47671883578: Go gave
	// the unbound hint where native rebound Worker).
	dumps := map[string]string{}
	defer func() {
		for name, dump := range dumps {
			t.Logf("%s state after the member-pane start:\n%s", name, dump)
		}
	}()
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var got []string
		created := w.run(w.outside, nil, "identity", "create", "Worker", "--json")
		var worker struct{ Identity struct{ ID string } }
		if created.ExitCode != 0 || json.Unmarshal(created.Stdout, &worker) != nil || worker.Identity.ID == "" {
			t.Fatalf("%s identity create Worker = %d %s", w.rt.name, created.ExitCode, created.Stdout)
		}
		db, err := sql.Open("sqlite", filepath.Join(w.root, w.rt.database))
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []string{
			`UPDATE identities SET lifetime='saved' WHERE id=?1`,
			`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
				VALUES (?1,'claude','claude','default','` + remembered + `')`,
		} {
			if _, err := db.ExecContext(w.ctx, stmt, worker.Identity.ID); err != nil {
				t.Fatalf("%s seed Worker: %v", w.rt.name, err)
			}
		}
		_ = db.Close()

		_, opened := w.api("terminal.open", `{"identityId":"`+w.memberID+`"}`)
		terminal := liveTerminalID.FindString(opened)
		if terminal == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		deadline := time.Now().Add(30 * time.Second)
		waitFor := func(what string, done func() bool) {
			t.Helper()
			for !done() {
				if time.Now().After(deadline) {
					t.Fatalf("%s: %s never happened", w.rt.name, what)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
		waitFor("idle terminal", func() bool {
			_, listed := w.api("terminal.list", `{"identityId":"`+w.memberID+`"}`)
			return regexp.MustCompile(`"terminalId":"` + terminal + `"[^}]*"busy":false`).MatchString(listed)
		})
		dir := filepath.Join(w.sandbox, "caller")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf("TMT_HOOK_CALLER_DIR=%q TMT_EXECUTABLE=%q %q", dir, w.rt.executable, fixture)
		run, _ := json.Marshal(map[string]string{"identityId": w.memberID, "terminalId": terminal, "command": line})
		if status, answer := w.api("terminal.run", string(run)); status != 0 {
			t.Fatalf("%s terminal.run claude = %d %s", w.rt.name, status, answer)
		}
		exists := func(name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }
		waitFor("hand-started claude", func() bool { return exists("ready") })
		defer func() { _ = os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600) }()
		for i, session := range []string{other, remembered} {
			event := fmt.Sprintf("event-%d", i+1)
			payload := `{"hook_event_name":"SessionStart","source":"startup","session_id":"` + session + `"}`
			if err := os.WriteFile(filepath.Join(dir, event+".tmp"), []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(dir, event+".tmp"), filepath.Join(dir, event)); err != nil {
				t.Fatal(err)
			}
			waitFor(event, func() bool { return exists(event + ".done") })
			stdout, _ := os.ReadFile(filepath.Join(dir, event+".out"))
			stderr, _ := os.ReadFile(filepath.Join(dir, event+".err"))
			listed := w.run(w.outside, nil, "ls", "Worker", "--json")
			var listing struct {
				Identities []struct {
					Name, Presence string
					Pane           *struct{ Location struct{ Host string } }
				}
			}
			_ = json.Unmarshal(listed.Stdout, &listing)
			worker := "none"
			for _, row := range listing.Identities {
				if row.Name == "Worker" {
					worker = row.Presence
					if row.Pane != nil {
						worker += "@" + row.Pane.Location.Host
					}
				}
			}
			got = append(got, fmt.Sprintf("%s hint=%t stderr=%t worker=%s", map[int]string{0: "other", 1: "remembered"}[i],
				strings.Contains(string(stdout), "this pane has no identity"), len(stderr) != 0, worker))
			t.Logf("%s %s: stdout=%q stderr=%q ls=%s", w.rt.name, event, stdout, stderr, listed.Stdout)
		}
		_ = os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600)

		// A member pane on the built-in host, unbound from inside: Worker
		// starts with run --host pty, its shell runs tmt unbind in that pane,
		// then hands the pane to a Claude started by hand with Worker's
		// remembered session (native bind_remembered on the pty host).
		memberDir := filepath.Join(w.sandbox, "member-caller")
		if err := os.Mkdir(memberDir, 0o700); err != nil {
			t.Fatal(err)
		}
		unbound := filepath.Join(w.sandbox, "member-unbind")
		// The shell unbinds only after run has confirmed the launch: native
		// confirms through the binding marker, which an earlier unbind
		// removes (run 47662122829: native 'launch was not confirmed').
		proceed := filepath.Join(memberDir, "proceed")
		script := fmt.Sprintf("while [ ! -e %q ]; do sleep 0.05; done; %q unbind --json > %q 2>&1; printf '%%s' \"$?\" > %q.status; TMT_HOOK_CALLER_DIR=%q TMT_EXECUTABLE=%q exec %q",
			proceed, w.rt.executable, unbound, unbound, memberDir, w.rt.executable, fixture)
		w.startBuiltInMember("Worker", "sh", "-c", script)
		if err := os.WriteFile(proceed, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.WriteFile(filepath.Join(memberDir, "stop"), nil, 0o600) }()
		memberExists := func(name string) bool { _, err := os.Stat(filepath.Join(memberDir, name)); return err == nil }
		waitFor("member-pane claude", func() bool { return memberExists("ready") })
		unbindStatus, _ := os.ReadFile(unbound + ".status")
		unbindOut, _ := os.ReadFile(unbound)
		payload := `{"hook_event_name":"SessionStart","source":"startup","session_id":"` + remembered + `"}`
		if err := os.WriteFile(filepath.Join(memberDir, "event-1.tmp"), []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(memberDir, "event-1.tmp"), filepath.Join(memberDir, "event-1")); err != nil {
			t.Fatal(err)
		}
		waitFor("member-pane event", func() bool { return memberExists("event-1.done") })
		stdout, _ := os.ReadFile(filepath.Join(memberDir, "event-1.out"))
		stderr, _ := os.ReadFile(filepath.Join(memberDir, "event-1.err"))
		listed := w.run(w.outside, nil, "ls", "Worker", "--json")
		// ls of one target answers that identity's row.
		var listing struct {
			Presence string
			Pane     json.RawMessage
		}
		presence := "none"
		if json.Unmarshal(listed.Stdout, &listing) == nil && listing.Presence != "" {
			presence = fmt.Sprintf("%s pane=%t", listing.Presence, len(listing.Pane) != 0 && string(listing.Pane) != "null")
		}
		unbindLine := regexp.MustCompile(`"id":"[^"]*"`).ReplaceAllString(strings.TrimSpace(string(unbindOut)), `"id":"<id>"`)
		unbindLine = builtInPane.ReplaceAllString(unbindLine, "<pty-pane>")
		got = append(got, fmt.Sprintf("member pane unbind=%s %s", unbindStatus, unbindLine),
			fmt.Sprintf("member pane remembered hint=%t stderr=%t worker=%s",
				strings.Contains(string(stdout), "this pane has no identity"), len(stderr) != 0, presence))
		t.Logf("%s member pane: unbind=%s %s stdout=%q stderr=%q ls=%s", w.rt.name, unbindStatus, unbindOut, stdout, stderr, listed.Stdout)
		dumps[w.rt.name] = dumpTables(w, "identity_session_preferences", "bindings")
		answers[w.rt.name] = got
	})
	t.Logf("go: %q", answers["go"])
	// Run 47657265044: native gives an auxiliary terminal's hand-started
	// Claude neither the hint nor a rebind (the terminal is not a caller
	// pane native resolves); native's rows are the oracle.
	if rows := answers["go"]; len(rows) != 4 {
		t.Errorf("Go remembered start in a built-in terminal = %q; want four rows", rows)
	}
	if native, ok := answers["native"]; ok && strings.Join(native, "\n") != strings.Join(answers["go"], "\n") {
		t.Fatalf("remembered start in a built-in terminal\n    go: %q\nnative: %q", answers["go"], native)
	}
}

// dumpTables renders every row of the named tables, read-only, for logs.
func dumpTables(w *liveAPIWorld, tables ...string) string {
	db, err := sql.Open("sqlite", readOnlyOracleDSN(filepath.Join(w.root, w.rt.database)))
	if err != nil {
		return err.Error()
	}
	defer db.Close()
	var out strings.Builder
	for _, table := range tables {
		rows, err := db.QueryContext(w.ctx, "SELECT * FROM "+table)
		if err != nil {
			fmt.Fprintf(&out, "%s: %v\n", table, err)
			continue
		}
		columns, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if rows.Scan(pointers...) != nil {
				continue
			}
			fields := make([]string, len(columns))
			for i, column := range columns {
				value := values[i]
				if bytes, ok := value.([]byte); ok {
					value = string(bytes)
				}
				fields[i] = fmt.Sprintf("%s=%v", column, value)
			}
			fmt.Fprintf(&out, "%s: %s\n", table, strings.Join(fields, " "))
		}
		_ = rows.Close()
	}
	return out.String()
}
