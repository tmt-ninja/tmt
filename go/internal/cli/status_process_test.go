package cli

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func (w *cliProcessWorld) storedRows(statement string) []map[string]any {
	w.t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(w.database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	return storagetest.QueryRows(w.t, w.ctx, db, statement)
}

func (w *cliProcessWorld) statusSnapshot() map[string][]map[string]any {
	w.t.Helper()
	return map[string][]map[string]any{
		"identities": w.storedRows("SELECT * FROM identities ORDER BY id"),
		"status":     w.storedRows("SELECT * FROM identity_status ORDER BY identity_id"),
		"requests":   w.storedRows("SELECT count(*) FROM request_attempts"),
		"profiles":   w.storedRows("SELECT count(*) FROM office_local_profiles"),
	}
}

func (w *cliProcessWorld) requireOutput(args []string, parts ...string) {
	w.t.Helper()
	result := w.run(args...)
	for _, part := range parts {
		if result.ExitCode != 0 || !strings.Contains(string(result.Stdout), part) {
			w.t.Fatalf("%q: expected %q, got exit %d %q %q", args, part, result.ExitCode, result.Stdout, result.Stderr)
		}
	}
}

func TestExplicitStatusProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		id := w.createIdentity("Alice")
		status := func(args ...string) map[string]any {
			t.Helper()
			return w.jsonCommand(append(append([]string{"identity", "status"}, args...), "--identity", "Alice")...)
		}
		empty := map[string]any{"identityId": id, "status": nil}
		requireJSONEqual(t, "before set", status("show"), empty)
		before := w.statusSnapshot()
		const activity = "Reviewing the renderer"
		first := status("set", activity, "--mood", "focused")
		fields := first["status"].(map[string]any)
		updated := fields["updatedAtMs"].(float64)
		requireJSONEqual(t, "set", first, map[string]any{"identityId": id, "status": map[string]any{
			"activity": activity, "mood": "focused", "updatedAtMs": updated, "expiresAtMs": updated + 3600000, "stale": false,
		}})
		requireJSONEqual(t, "show", status("show"), first)
		before["status"] = []map[string]any{{"identity_id": id, "activity": activity, "mood": "focused", "updated_at_ms": int64(updated), "expires_at_ms": int64(updated) + 3600000}}
		requireJSONEqual(t, "only status changed", w.statusSnapshot(), before)
		for _, bad := range []struct {
			code string
			args []string
		}{
			{"IDENTITY_STATUS_INVALID", []string{"Bad\ntext"}},
			{"IDENTITY_STATUS_INVALID", []string{"ok", "--mood", strings.Repeat("x", 33)}},
			{"USAGE_ERROR", []string{"ok", "--for", "999ms"}},
		} {
			args := append([]string{"identity", "status", "set"}, bad.args...)
			w.preflightError(1, bad.code, append(args, "--identity", "Alice")...)
			requireJSONEqual(t, "invalid set", w.statusSnapshot(), before)
		}
		renewed := status("set", activity, "--for", "90s")["status"].(map[string]any)
		start := renewed["updatedAtMs"].(float64)
		if mood, ok := renewed["mood"]; !ok || mood != nil || start < updated || renewed["expiresAtMs"] != start+90000 {
			t.Fatalf("renewal %v", renewed)
		}
		w.requireOutput([]string{"identity", "status", "show", "--identity", "Alice"}, "Self-reported status: "+activity, "expires:")
		for _, removed := range []bool{true, false} {
			requireJSONEqual(t, "clear", status("clear"), map[string]any{"identityId": id, "removed": removed})
		}
		requireJSONEqual(t, "after clear", status("show"), empty)
		w.preflightError(3, "NAME_NOT_FOUND", "identity", "status", "show", "--identity", "Unknown")
	})
}

func TestExpiredStatusProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.createIdentity("Alice")
		w.jsonCommand("identity", "status", "set", "Finished earlier", "--identity", "Alice")
		db, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(w.ctx, "UPDATE identity_status SET updated_at_ms = 1000, expires_at_ms = 2000")
		if closeErr := db.Close(); err != nil || closeErr != nil {
			t.Fatalf("expire fixture: %v, close: %v", err, closeErr)
		}
		before := w.statusSnapshot()
		show := []string{"identity", "status", "show", "--identity", "Alice"}
		requireJSONEqual(t, "expired status", w.jsonCommand(show...)["status"], map[string]any{
			"activity": "Finished earlier", "mood": nil, "updatedAtMs": float64(1000), "expiresAtMs": float64(2000), "stale": true,
		})
		w.requireOutput(show, "Stale status: Finished earlier")
		requireJSONEqual(t, "read", w.statusSnapshot(), before)
		w.preflightError(1, "IDENTITY_REQUIRED", "identity", "status", "set", "Not mine")
		requireJSONEqual(t, "implicit write", w.statusSnapshot(), before)
		for _, flag := range []string{"--help", "-h"} {
			w.requireOutput([]string{"identity", "status", "set", flag}, "--identity", "--mood", "--for")
		}
	})
}
