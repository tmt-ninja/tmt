//go:build darwin || linux

package cli

import (
	"database/sql"
	"encoding/json"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestBoardMembersMatchesCLILiveUnboundAndOfflineWithoutWrites(t *testing.T) {
	t.Parallel()
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		caller, liveServer := w.catCaller()
		livePane := caller.env["TMUX_PANE"]

		// Live tmux-bound member with a matching active remembered session.
		liveID := caller.jsonCommand("name", "Live Agent")["id"].(string)
		livePanePID, err := strconv.Atoi(strings.TrimSpace(liveServer.Run("display-message", "-p", "-t", livePane, "#{pane_pid}")))
		if err != nil {
			t.Fatal(err)
		}
		liveObs, err := (runtime.Observer{Process: process.Runner{}}).Observe(w.ctx, livePanePID)
		if err != nil || liveObs.State != runtime.Alive {
			t.Fatalf("observe pane pid %d: %+v (%v)", livePanePID, liveObs, err)
		}

		// Live tmux-bound member whose session is explicitly unbound (start refusal).
		unboundPane := strings.TrimSpace(liveServer.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/sh", "-c", "exec cat"))
		unboundCaller := *caller
		unboundCaller.env = maps.Clone(caller.env)
		unboundCaller.env["TMUX_PANE"] = unboundPane
		unboundID := unboundCaller.jsonCommand("name", "Unbound Agent")["id"].(string)

		// Live tmux-bound member with no remembered session at all.
		plainPane := strings.TrimSpace(liveServer.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/sh", "-c", "exec cat"))
		plainCaller := *caller
		plainCaller.env = maps.Clone(caller.env)
		plainCaller.env["TMUX_PANE"] = plainPane
		plainID := plainCaller.jsonCommand("name", "Plain Agent")["id"].(string)

		// Never-bound offline saved member.
		offlineID := w.savedIdentity("Offline Agent", "offline agent")["id"].(string)

		// Endpoint-lost saved and temporary members on a separate private server.
		lostServer := tmuxtest.Start(t)
		lostServerPID, err := strconv.Atoi(strings.TrimSpace(lostServer.Run("display-message", "-p", "#{pid}")))
		if err != nil {
			t.Fatal(err)
		}
		lostCaller, _ := w.paneCallerOn(lostServer)
		lostSavedID := lostCaller.jsonCommand("name", "Lost Saved")["id"].(string)
		lostSavedCaller := *lostCaller
		lostTempPane := strings.TrimSpace(lostServer.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/sh", "-c", "exec cat"))
		lostTempCaller := lostSavedCaller
		lostTempCaller.env = maps.Clone(lostSavedCaller.env)
		lostTempCaller.env["TMUX_PANE"] = lostTempPane
		lostTempID := lostTempCaller.jsonCommand("name", "Lost Temp")["id"].(string)

		// Seed saved lifetime, remembered session, activity, and start refusal.
		db, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		exec := func(query string, args ...any) {
			t.Helper()
			if _, err := db.ExecContext(w.ctx, query, args...); err != nil {
				t.Fatalf("%s: %v", query, err)
			}
		}
		const (
			liveSession    = "fa124b44-ab37-4ba9-afde-3efab8eb32af"
			unboundSession = "fb124b44-ab37-4ba9-afde-3efab8eb32af"
			oldVerifiedAt  = "2020-01-01T00:00:00.000Z"
			activityAt     = uint64(1700000000000)
		)
		exec(`UPDATE identities SET lifetime='saved' WHERE id IN (?, ?, ?)`, liveID, unboundID, lostSavedID)
		exec(`UPDATE bindings SET last_verified_at=? WHERE identity_id IN (?, ?, ?)`, oldVerifiedAt, liveID, unboundID, plainID)
		exec(`UPDATE bindings SET runtime_state='running', observed_provider_session_id=?,
			runtime_pid=?, runtime_start_identity=?, launch_owner_pid=?, launch_owner_start_identity=?
			WHERE identity_id=?`,
			liveSession, liveObs.Incarnation.PID, liveObs.Incarnation.Start, liveObs.Incarnation.PID, liveObs.Incarnation.Start, liveID)
		exec(`INSERT INTO identity_session_preferences
			(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id, driver_state_version, driver_state)
			VALUES (?, 'codex', 'codex', 'default', ?, 3, json_object('activity',
				json_object('session', ?, 'pid', ?, 'start', ?, 'state', 'idle', 'turn', NULL, 'sinceMs', ?, 'lastActivityMs', ?)))`,
			liveID, liveSession, liveSession, liveObs.Incarnation.PID, liveObs.Incarnation.Start, activityAt, activityAt)
		const refusalJSON = `{"reason":"session_not_admitted"}`
		exec(`UPDATE bindings SET runtime_start_refusal=? WHERE identity_id=?`, refusalJSON, unboundID)
		exec(`INSERT INTO identity_session_preferences
			(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id)
			VALUES (?, 'codex', 'codex', 'default', ?)`, unboundID, unboundSession)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		// Kill only the second private server we created, and wait for its PID to exit.
		lostServer.Run("kill-server")
		waitForPrivateFake(t, w.ctx, func() (bool, error) {
			found, err := (runtime.Observer{Process: process.Runner{}}).Observe(w.ctx, lostServerPID)
			return err == nil && found.State == runtime.Gone, nil
		})

		// Read board.members (once and in a session) from outside any tmux pane
		// (real tmux in PATH, no TMUX/TMUX_PANE) BEFORE ls --json so we prove
		// board.members performs zero writes while still matching ls --json.
		outside := *w
		outside.env = maps.Clone(w.env)
		outside.env["PATH"] = clitest.ToolPath
		before := w.everyTable()
		once := outside.api("board.members", map[string]any{}, "")
		if once.status != 0 {
			t.Fatalf("board.members api failed: %+v", once)
		}
		res := outside.must(outside.start(outside.sandbox, nil, []byte(apiLine("board.members", map[string]any{})+"\n"), "api", "--session"))
		frames := ndjsonFrames(t, res.Stdout)
		if res.ExitCode != 0 || len(res.Stderr) != 0 || len(frames) != 1 {
			t.Fatalf("board.members session: exit %d stderr %q frames %+v", res.ExitCode, res.Stderr, frames)
		}
		afterBoard := w.everyTable()
		if !reflect.DeepEqual(before, afterBoard) {
			t.Fatalf("board.members wrote to storage:\nbefore: %+v\nafter:  %+v", before["bindings"], afterBoard["bindings"])
		}

		listed := outside.jsonCommand("ls")
		if !reflect.DeepEqual(once.body, listed) {
			t.Fatalf("board.members once differs from ls --json:\nboard: %+v\nls:    %+v", once.body, listed)
		}
		if !reflect.DeepEqual(frames[0], listed) {
			t.Fatalf("board.members session differs from ls --json:\nboard: %+v\nls:    %+v", frames[0], listed)
		}

		// Confirm ls --json actually reconciled SQLite (touched live binding,
		// detached lost saved binding, retired lost temp identity) while
		// board.members left all of those rows untouched.
		bindingRows := func(rows map[string][]map[string]any) map[string]map[string]any {
			out := map[string]map[string]any{}
			for _, row := range rows["bindings"] {
				out[row["identity_id"].(string)] = row
			}
			return out
		}
		identityRows := func(rows map[string][]map[string]any) map[string]map[string]any {
			out := map[string]map[string]any{}
			for _, row := range rows["identities"] {
				out[row["id"].(string)] = row
			}
			return out
		}
		beforeBindings := bindingRows(afterBoard)
		if beforeBindings[liveID]["last_verified_at"] != oldVerifiedAt ||
			beforeBindings[lostSavedID] == nil || beforeBindings[lostTempID] == nil ||
			identityRows(afterBoard)[lostTempID]["retired_at_ms"] != nil {
			t.Fatalf("unexpected pre-ls state: bindings=%+v lostTemp=%+v", beforeBindings, identityRows(afterBoard)[lostTempID])
		}
		afterLS := w.everyTable()
		afterBindings := bindingRows(afterLS)
		if afterBindings[liveID]["last_verified_at"] == oldVerifiedAt ||
			afterBindings[lostSavedID] != nil || afterBindings[lostTempID] != nil ||
			identityRows(afterLS)[lostTempID]["retired_at_ms"] == nil {
			t.Fatalf("expected ls --json to reconcile bindings/identities: bindings=%+v lostTemp=%+v", afterBindings, identityRows(afterLS)[lostTempID])
		}

		byID := map[string]map[string]any{}
		for _, raw := range frames[0]["identities"].([]any) {
			row := raw.(map[string]any)
			byID[row["id"].(string)] = row
		}

		// Verify live member carries host + session evidence.
		live := byID[liveID]
		if live["presence"] != "active" || field(live, "location.host") != "tmux" ||
			field(live, "location.session") != "t" || field(live, "location.window") == "" ||
			live["pane"] != livePane || live["driverSupport"] != "full" ||
			live["runningDriver"] != "codex" || live["hue"] != "green" ||
			field(live, "resume.driver") != "codex" || field(live, "resume.session") != liveSession ||
			field(live, "session.unbound") != false || field(live, "session.activity.state") != "idle" {
			t.Fatalf("live member evidence: %+v", live)
		}

		// Verify unbound member carries host + unbound session evidence.
		unbound := byID[unboundID]
		if unbound["presence"] != "active" || field(unbound, "location.host") != "tmux" ||
			unbound["pane"] != unboundPane || unbound["driverSupport"] != "full" ||
			field(unbound, "resume.driver") != "codex" || field(unbound, "resume.session") != unboundSession ||
			field(unbound, "session.unbound") != true || field(unbound, "session.startRefusal") != refusalJSON {
			t.Fatalf("unbound member evidence: %+v", unbound)
		}
		if _, hasRunning := unbound["runningDriver"]; hasRunning {
			t.Fatalf("unbound member unexpectedly has runningDriver: %+v", unbound)
		}

		// Verify plain tmux-bound member carries host evidence with null unbound.
		plain := byID[plainID]
		if plain["presence"] != "active" || field(plain, "location.host") != "tmux" ||
			plain["pane"] != plainPane || field(plain, "session.unbound") != nil {
			t.Fatalf("plain member evidence: %+v", plain)
		}

		// Verify never-bound offline member has no host location.
		offline := byID[offlineID]
		if offline["presence"] != "offline" || offline["pane"] != nil || offline["location"] != nil ||
			offline["resume"] != nil || offline["driverSupport"] != nil {
			t.Fatalf("offline member evidence: %+v", offline)
		}

		// Verify lost saved member reports offline in board.members (matching ls)
		// without being detached before ls ran; lost temp is omitted without retirement.
		lostSaved := byID[lostSavedID]
		if lostSaved["presence"] != "offline" || lostSaved["pane"] != nil || lostSaved["location"] != nil {
			t.Fatalf("lost saved member evidence: %+v", lostSaved)
		}
		if _, present := byID[lostTempID]; present {
			t.Fatalf("lost temp member should be omitted like ls: %+v", byID[lostTempID])
		}

		// Confirm listBoardSnapshot keeps exact JSON keys Ops reads.
		var doc struct {
			Identities []map[string]any `json:"identities"`
		}
		raw, err := output.Marshal(frames[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Identities) != 5 {
			t.Fatalf("marshal/unmarshal board.members: len=%d err=%v", len(doc.Identities), err)
		}
	})
}
