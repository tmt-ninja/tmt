package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// TestAPIRemoveKeptBuiltinMemberMatchesNative pins native api/identities.rs
// remove (verified_stop remove_by_id) for a built-in member: identity.remove
// observes the member through its supervisor, removes an ended member and
// closes its kept terminal (close_kept_terminal), and refuses a running one
// with its identity, binding and terminal intact. It reuses
// removeBuiltinOutcomeVia with the API as the removal.
func TestAPIRemoveKeptBuiltinMemberMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-ar-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	modes := []string{"claude-ended", "claude-running", "claude-marker-cleared-ended"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			results[rt.name][mode] = removeBuiltinOutcomeVia(t, ctx, rt.executable, rt.rootKey, bin, mode, removeByAPI(t))
			t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
		}
	}
	removed := `api=0 {"outcome":"removed","identityId":"<id>","name":"Member"} identities=0 bindings=0 socket=gone`
	want := map[string]string{
		"claude-ended":                removed,
		"claude-running":              "identities=1 bindings=1 socket=kept",
		"claude-marker-cleared-ended": `api=0 {"outcome":"removed","identityId":"<id>","name":"Member"} identities=0 bindings=0 socket=kept`,
	}
	for _, mode := range modes {
		if !strings.Contains(results["go"][mode], want[mode]) {
			t.Fatalf("Go identity.remove %s = %s; missing %q", mode, results["go"][mode], want[mode])
		}
	}
	if !strings.Contains(results["go"]["claude-running"], `"code":"AGENT_RUNNING"`) {
		t.Fatalf("Go identity.remove of a running member = %s", results["go"]["claude-running"])
	}
	if native, ok := results["native"]; ok {
		for _, mode := range modes {
			if native[mode] != results["go"][mode] {
				t.Fatalf("identity.remove %s\nGo:     %s\nnative: %s", mode, results["go"][mode], native[mode])
			}
		}
	}
}

// removeByAPI removes the member by its exact UUID through one api frame.
func removeByAPI(t *testing.T) builtinRemoval {
	return func(ctx context.Context, root home.Root, runInput func(context.Context, []byte, ...string) (int, string)) (string, int, string) {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		var id string
		err = db.QueryRowContext(ctx, `SELECT id FROM identities WHERE name='Member' AND retired_at_ms IS NULL`).Scan(&id)
		_ = db.Close()
		if err != nil {
			t.Fatalf("member id: %v", err)
		}
		frame, _ := json.Marshal(map[string]any{"version": 1, "operation": "identity.remove",
			"input": map[string]any{"identityId": id, "expectedName": "Member"}})
		status, out := runInput(ctx, append(frame, '\n'), "api")
		return "api", status, strings.ReplaceAll(out, id, "<id>")
	}
}

// The board's Close and delete: identity.stop closes the ended member's
// terminal, so its supervisor is gone when identity.remove follows. That is a
// lost endpoint, and the remove applies without waiting for a reconcile.
func TestAPIRemoveRightAfterStopClosedTheBuiltinTerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-as-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	var stopped string
	remove := removeByAPI(t)
	result := removeBuiltinOutcomeVia(t, ctx, launcher, flavor.EnvHome, bin, "claude-session-ended",
		func(ctx context.Context, root home.Root, runInput func(context.Context, []byte, ...string) (int, string)) (string, int, string) {
			db, err := sql.Open("sqlite", piSnapshotDSN(root))
			if err != nil {
				t.Fatal(err)
			}
			var id string
			err = db.QueryRowContext(ctx, `SELECT id FROM identities WHERE name='Member' AND retired_at_ms IS NULL`).Scan(&id)
			_ = db.Close()
			if err != nil {
				t.Fatalf("member id: %v", err)
			}
			frame, _ := json.Marshal(map[string]any{"version": 1, "operation": "identity.stop",
				"input": map[string]any{"identityId": id, "expectedName": "Member", "close": true}})
			_, stopped = runInput(ctx, append(frame, '\n'), "api")
			return remove(ctx, root, runInput)
		})
	if !strings.Contains(stopped, `"outcome":"already-ended"`) || !strings.Contains(stopped, `"pane":"closed"`) {
		t.Fatalf("identity.stop = %s", stopped)
	}
	want := `api=0 {"outcome":"removed","identityId":"<id>","name":"Member"} identities=0 bindings=0 socket=gone`
	if !strings.Contains(result, want) {
		t.Fatalf("identity.remove after stop = %s; missing %q", result, want)
	}
}
