package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Ported: stays put across repeated reads of bound, running and remembered
// state, and moves on real transitions. `changes.cursor` is read through the
// public API, as an extension would: `tmt cursor` runs tmt-cursor on PATH.
func TestChangeCursorProcessLiveHost(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		bin := filepath.Join(w.sandbox, "cursor-bin")
		input := filepath.Join(w.sandbox, "cursor.json")
		writeFixture(t, input, `{"version":1,"operation":"changes.cursor","input":{}}`)
		linkFixtureScript(t, filepath.Join(bin, "tmt-cursor"), "#!/bin/sh\nexec \"$TMT_EXECUTABLE\" api < "+shellWord(input)+"\n")
		ready := filepath.Join(w.sandbox, "runner-ready")
		fake := filepath.Join(bin, "cursor-harness")
		linkFixtureScript(t, fake, "#!/bin/sh\nprintf '%s' \"$$\" > "+shellWord(ready+".tmp")+" && mv "+shellWord(ready+".tmp")+" "+shellWord(ready)+"\nwhile :; do sleep 1; done\n")
		caller := scenario.owner()
		caller.env["PATH"] = bin + string(os.PathListSeparator) + caller.env["PATH"]
		cursor := func() float64 {
			t.Helper()
			result := caller.run("cursor")
			var doc struct {
				Cursor *float64 `json:"cursor"`
			}
			if result.ExitCode != 0 || json.Unmarshal(result.Stdout, &doc) != nil || doc.Cursor == nil {
				t.Fatalf("changes.cursor %+v", result)
			}
			return *doc.Cursor
		}
		// A bound pane that the reads below reconcile every time.
		caller.jsonCommand("name", "Ada")
		// Seed the remembered session before the foreground owner can write.
		const sessionID = "12345678-1234-4234-8234-123456789abc"
		w.createdIdentity("Bob")
		w.mutate(`INSERT INTO identity_session_preferences (identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id)
			SELECT id, 'claude', 'claude', 'default', ` + sqlText(sessionID) + ` FROM identities WHERE name = 'Bob'`)
		// A second pane with a running foreground session.
		shell := scenario.shell()
		scenario.typeCommand(shell, scenario.paneEnv(filepath.Join(w.sandbox, "cursor home")), filepath.Join(w.sandbox, "runner.log"),
			w.executable, "run", "-s", "Bob", fake)
		wait := func(what string, done func() bool) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Second)
			for !done() {
				if time.Now().After(deadline) {
					t.Fatalf("%s: timed out", what)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
		var child int64
		wait("runner start", func() bool {
			data, err := os.ReadFile(ready)
			if err == nil {
				_, err = fmt.Sscan(string(data), &child)
			}
			return err == nil && child > 0
		})
		runtime := func() any {
			rows := w.rows("SELECT runtime_state FROM bindings WHERE pane_id = " + sqlText(shell))
			if len(rows) == 0 {
				return nil
			}
			return rows[0]["runtime_state"]
		}
		wait("running admission", func() bool { return runtime() == "running" })

		rows := w.rows(`SELECT provider_session_id FROM identity_session_preferences
			JOIN identities ON identity_id = identities.id WHERE name = 'Bob'`)
		if len(rows) != 1 || rows[0]["provider_session_id"] != sessionID {
			t.Fatalf("running Bob lost remembered session: %v", rows)
		}
		settled := cursor()
		for round := range 3 {
			for _, args := range [][]string{{"ls"}, {"ls", "--here"}, {"inbox", "--identity", "Ada"}, {"inbox", "--identity", "Bob"}} {
				caller.jsonCommand(args...)
				if got := cursor(); got != settled {
					t.Fatalf("%s (round %d) moved the cursor %v -> %v", strings.Join(args, " "), round, settled, got)
				}
			}
			if checked := caller.run("check", "Bob", "5"); checked.ExitCode != 0 {
				t.Fatalf("check %+v", checked)
			}
			if got := cursor(); got != settled {
				t.Fatalf("check (round %d) moved the cursor %v -> %v", round, settled, got)
			}
		}
		// The runtime ends: a real transition.
		w.signal(child, "TERM")
		wait("runtime end", func() bool { return runtime() == "ended" })
		ended := cursor()
		if ended == settled {
			t.Fatal("runtime end did not move the cursor")
		}
		// The pane goes away: the next reconcile detaches it, and that moves it too.
		scenario.server.Run("kill-pane", "-t", shell)
		caller.jsonCommand("ls")
		if rows := w.rows("SELECT pane_id FROM bindings WHERE pane_id = " + sqlText(shell)); len(rows) != 0 {
			t.Fatalf("killed pane still bound %v", rows)
		}
		detached := cursor()
		if detached == ended {
			t.Fatal("detaching the pane did not move the cursor")
		}
		caller.jsonCommand("ls")
		if got := cursor(); got != detached {
			t.Fatalf("a settled ls moved the cursor %v -> %v", detached, got)
		}
	})
}
