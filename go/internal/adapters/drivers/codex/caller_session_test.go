package codex_test

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// The captured Codex 0.160.0 thread ID (native
// runtime/fixtures/codex-caller-session.json).
const codexCallerThread = "01234567-89ab-7cde-8fab-0123456789ab"

type codexCallerFixture struct {
	dir, home, database, rollout string
	header                       map[string]any
	env                          runtime.ProviderEnvironment
}

func newCodexCallerFixture(t *testing.T) codexCallerFixture {
	t.Helper()
	dir := t.TempDir()
	f := codexCallerFixture{dir: dir, home: filepath.Join(dir, ".codex")}
	f.database = filepath.Join(f.home, "state_5.sqlite")
	f.rollout = filepath.Join(f.home, "sessions/2026/10/09/root.jsonl")
	if err := os.MkdirAll(filepath.Dir(f.rollout), 0o700); err != nil {
		t.Fatal(err)
	}
	f.header = map[string]any{"type": "session_meta", "payload": map[string]any{
		"id": codexCallerThread, "session_id": codexCallerThread, "source": "cli",
	}}
	f.writeHeader(t)
	db, err := sql.Open("sqlite", f.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		"CREATE TABLE threads (id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL, created_at INTEGER NOT NULL DEFAULT 0, source TEXT NOT NULL)",
		"INSERT INTO threads(id, rollout_path, source) VALUES('" + codexCallerThread + "', '" + f.rollout + "', 'cli')",
	} {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	f.env = runtime.ProviderEnvironment{Cwd: dir, Home: dir, Lookup: func(string) (string, bool) { return "", false }}
	return f
}

func (f codexCallerFixture) writeHeader(t *testing.T) {
	t.Helper()
	line, err := json.Marshal(f.header)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.rollout, append(line, []byte("\nnot a header; never read\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f codexCallerFixture) admit(t *testing.T) error {
	t.Helper()
	return codex.VerifyCallerSessionRoot(t.Context(), core.CallerSession{Session: codexCallerThread}, f.env,
		time.Now().Add(5*time.Second), storage.ReadCodexThreadRollout)
}

func wantCallerRefusal(t *testing.T, got error, want core.CallerSessionRefusal, label string) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("%s: got %v, want %s", label, got, want)
	}
}

// Native drivers/codex/caller_session/tests.rs
// captured_current_version_root_is_read_only_and_exact_id and
// unknown_headers_and_same_process_subagents_degrade_to_not_recorded.
func TestCodexCallerSessionAdmitsOnlyTheExactRootHeader(t *testing.T) {
	f := newCodexCallerFixture(t)
	if err := f.admit(t); err != nil {
		t.Fatalf("captured root: %v", err)
	}
	for _, tc := range []struct {
		path  string
		value any
		want  core.CallerSessionRefusal
	}{
		{"type", "changed_record", core.CallerSessionHeaderShape},
		{"id", "different-thread", core.CallerSessionNotRoot},
		{"session_id", "parent-thread", core.CallerSessionNotRoot},
		{"source", map[string]any{"subagent": map[string]any{"parent_thread_id": "parent"}}, core.CallerSessionNotRoot},
		{"source", "unknown", core.CallerSessionNotRoot},
		{"parent_thread_id", "parent", core.CallerSessionNotRoot},
	} {
		changed := newCodexCallerFixture(t)
		if tc.path == "type" {
			changed.header["type"] = tc.value
		} else {
			changed.header["payload"].(map[string]any)[tc.path] = tc.value
		}
		changed.writeHeader(t)
		wantCallerRefusal(t, changed.admit(t), tc.want, tc.path)
	}
	for _, key := range []string{"id", "session_id", "source"} {
		changed := newCodexCallerFixture(t)
		delete(changed.header["payload"].(map[string]any), key)
		changed.writeHeader(t)
		wantCallerRefusal(t, changed.admit(t), core.CallerSessionHeaderShape, "missing "+key)
	}
	db, err := sql.Open("sqlite", f.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, source := range []string{"subagent", "mcp", "unknown"} {
		if _, err := db.ExecContext(t.Context(), "UPDATE threads SET source = ?", source); err != nil {
			t.Fatal(err)
		}
		wantCallerRefusal(t, f.admit(t), core.CallerSessionNotRoot, "index source "+source)
	}
}

// Native missing_partial_oversized_outside_or_linked_headers_refuse.
func TestCodexCallerSessionRefusesUnavailableHeaders(t *testing.T) {
	for _, body := range [][]byte{[]byte("incomplete"), make([]byte, 64*1024+1)} {
		f := newCodexCallerFixture(t)
		if err := os.WriteFile(f.rollout, body, 0o600); err != nil {
			t.Fatal(err)
		}
		wantCallerRefusal(t, f.admit(t), core.CallerSessionHeaderUnavailable, "partial header")
	}
	f := newCodexCallerFixture(t)
	if err := os.Remove(f.rollout); err != nil {
		t.Fatal(err)
	}
	wantCallerRefusal(t, f.admit(t), core.CallerSessionHeaderUnavailable, "missing header")
	outside := filepath.Join(f.dir, "outside.jsonl")
	line, _ := json.Marshal(f.header)
	if err := os.WriteFile(outside, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.rollout); err != nil {
		t.Fatal(err)
	}
	wantCallerRefusal(t, f.admit(t), core.CallerSessionHeaderUnavailable, "linked header")
}

// Native configured_sqlite_home_precedes_environment_and_unsupported_shapes_refuse
// and sqlite_config_read_is_bounded_regular_and_no_follow.
func TestCodexCallerSessionConfigurationShapes(t *testing.T) {
	f := newCodexCallerFixture(t)
	config := filepath.Join(f.home, "config.toml")
	relative := filepath.Join(f.dir, "relative-index")
	if err := os.MkdirAll(relative, 0o700); err != nil {
		t.Fatal(err)
	}
	f.env.Lookup = func(name string) (string, bool) {
		switch name {
		case "CODEX_HOME":
			return f.home, true
		case "CODEX_SQLITE_HOME":
			return "  relative-index  ", true
		}
		return "", false
	}
	// CODEX_SQLITE_HOME names an empty directory: the index is unavailable there.
	wantCallerRefusal(t, f.admit(t), core.CallerSessionIndexUnavailable, "environment sqlite home")
	if err := os.WriteFile(config, []byte("sqlite_home = "+string(mustJSON(t, f.home))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.admit(t); err != nil {
		t.Fatalf("configured sqlite home: %v", err)
	}
	exact := []byte("# bounded configuration\nsqlite_home = " + string(mustJSON(t, f.home)) + "\n")
	for len(exact) < 64*1024 {
		exact = append(exact, ' ')
	}
	if err := os.WriteFile(config, exact, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.admit(t); err != nil {
		t.Fatalf("exactly bounded config: %v", err)
	}
	for _, text := range []string{
		"sqlite_home = 42", "sqlite_home = 'relative'", "[profiles.custom]\nmodel='custom'", "broken = [",
		string(append(exact, ' ')),
	} {
		if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		wantCallerRefusal(t, f.admit(t), core.CallerSessionConfiguration, "config")
	}
	_ = os.Remove(config)
	target := filepath.Join(f.dir, "target.toml")
	if err := os.WriteFile(target, []byte("# readable config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, config); err != nil {
		t.Fatal(err)
	}
	wantCallerRefusal(t, f.admit(t), core.CallerSessionConfiguration, "linked config")
	_ = os.Remove(config)
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	wantCallerRefusal(t, f.admit(t), core.CallerSessionConfiguration, "directory config")
}

func mustJSON(t *testing.T, value string) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestCodexCallerSessionMarkerNeedsACanonicalThreadID(t *testing.T) {
	lookup := func(value string, present bool) func(string) (string, bool) {
		return func(string) (string, bool) { return value, present }
	}
	if marker := codex.CallerSessionMarker(lookup(codexCallerThread, true)); marker.State != core.CallerSessionValid ||
		marker.Session.Session != codexCallerThread || marker.Session.RuntimePID != nil {
		t.Fatalf("captured thread = %+v", marker)
	}
	for _, value := range []string{"", "thread", "01234567-89AB-7CDE-8FAB-0123456789AB", "0123456789ab7cde8fab0123456789ab"} {
		if marker := codex.CallerSessionMarker(lookup(value, true)); marker.State != core.CallerSessionInvalid {
			t.Fatalf("%q = %+v", value, marker)
		}
	}
	if marker := codex.CallerSessionMarker(lookup("", false)); marker.State != core.CallerSessionAbsent {
		t.Fatalf("absent = %+v", marker)
	}
}
