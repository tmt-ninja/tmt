package pi

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const piCallerSession = "11111111-1111-4111-8111-111111111111"

// Native drivers/pi/caller_session.rs coordinates_reject_empty_dot_and_path_separators.
func TestPiCallerSessionMarkerRejectsPaths(t *testing.T) {
	for _, bad := range []string{"", "   ", ".", "..", "a/b", `a\b`} {
		if marker := CallerSessionMarker(func(string) (string, bool) { return bad, true }); marker.State != core.CallerSessionInvalid {
			t.Fatalf("%q = %+v", bad, marker)
		}
	}
	for _, good := range []string{piCallerSession, "custom-session-1"} {
		marker := CallerSessionMarker(func(string) (string, bool) { return good, true })
		if marker.State != core.CallerSessionValid || marker.Session.Session != good || marker.Session.RuntimePID != nil {
			t.Fatalf("%q = %+v", good, marker)
		}
	}
	if marker := CallerSessionMarker(func(string) (string, bool) { return "", false }); marker.State != core.CallerSessionAbsent {
		t.Fatalf("absent = %+v", marker)
	}
}

// Native caller_session_observation_validates_headers_and_allows_ephemeral_absent_files.
func TestPiCallerSessionHeaderAllowsEphemeralAndRefusesMismatch(t *testing.T) {
	dir := t.TempDir()
	agent := filepath.Join(dir, "pi-agent")
	env := runtime.ProviderEnvironment{Cwd: dir, Home: dir, Lookup: func(name string) (string, bool) {
		return agent, name == "PI_CODING_AGENT_DIR"
	}}
	session := core.CallerSession{Session: piCallerSession}
	deadline := time.Now().Add(2 * time.Second)
	if err := VerifyCallerSessionHeader(session, env, deadline); err != nil {
		t.Fatalf("ephemeral absence: %v", err)
	}
	project := filepath.Join(agent, "sessions", "--repo--")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(project, "2026-11-17T00-00-00_"+piCallerSession+".jsonl")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(file, `{"type":"session","version":3,"id":"`+piCallerSession+`","timestamp":"2026-11-17T00:00:00.000Z","cwd":"/tmp"}`+"\n")
	if err := VerifyCallerSessionHeader(session, env, deadline); err != nil {
		t.Fatalf("matching header: %v", err)
	}
	write(file, `{"type":"session","version":3,"id":"other"}`+"\n")
	if err := VerifyCallerSessionHeader(session, env, deadline); !errors.Is(err, core.CallerSessionHeaderShape) {
		t.Fatalf("mismatched header: %v", err)
	}
	_ = os.Remove(file)
	outside := filepath.Join(dir, "outside.jsonl")
	write(outside, `{"type":"session","id":"`+piCallerSession+`"}`+"\n")
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	if err := VerifyCallerSessionHeader(session, env, deadline); !errors.Is(err, core.CallerSessionHeaderUnavailable) {
		t.Fatalf("linked header: %v", err)
	}
}
