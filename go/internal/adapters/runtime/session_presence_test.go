//go:build darwin || linux

package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const presenceSession = "11111111-1111-4111-8111-111111111111"

func TestSessionPresenceUsesOnlyExactProviderNames(t *testing.T) {
	home := t.TempDir()
	claude := filepath.Join(home, "claude", "projects", "project")
	codex := filepath.Join(home, ".codex", "sessions", "2026", "10", "23")
	archive := filepath.Join(home, ".codex", "archived_sessions")
	values := map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, "claude")}
	probe := func(driver core.DriverName, expected SessionPresence) {
		t.Helper()
		got := ProbeSessionPresence(t.Context(), driver, presenceSession, func(key string) (string, bool) {
			value, ok := values[key]
			return value, ok
		})
		if got != expected {
			t.Fatalf("%s presence = %v, want %v", driver, got, expected)
		}
	}
	probe(core.DriverClaude, SessionUnknown)
	probe(core.DriverCodex, SessionUnknown)
	for _, dir := range []string{claude, codex, archive} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	plain := presenceSession + ".jsonl"
	rollout := "rollout-2026-10-23T00-00-00-" + plain
	presenceFixtureWrite(t, filepath.Join(claude, rollout))
	presenceFixtureWrite(t, filepath.Join(codex, plain))
	probe(core.DriverClaude, SessionMissing)
	probe(core.DriverCodex, SessionMissing)
	presenceFixtureWrite(t, filepath.Join(claude, plain))
	presenceFixtureWrite(t, filepath.Join(archive, rollout))
	probe(core.DriverClaude, SessionPresent)
	probe(core.DriverCodex, SessionUnknown)
	presenceFixtureWrite(t, filepath.Join(codex, rollout))
	probe(core.DriverCodex, SessionPresent)
	probe(core.DriverGemini, SessionUnknown)
}

func TestSessionPresenceDistinguishesUntrustedEntriesAndBounds(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	const name = presenceSession + ".jsonl"
	outside := filepath.Join(t.TempDir(), name)
	presenceFixtureWrite(t, outside)
	target := filepath.Join(project, name)
	if err := os.Symlink(outside, target); err != nil {
		t.Fatal(err)
	}
	probe := func(ctx context.Context, limit int, expected SessionPresence) {
		t.Helper()
		if got := probeSessionTree(ctx, root, 1, limit, func(file string) bool { return file == name }); got != expected {
			t.Fatalf("presence = %v, want %v", got, expected)
		}
	}
	probe(t.Context(), sessionPresenceEntries, SessionUnreadable)
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(root, "linked")
	if err := os.Symlink(filepath.Dir(outside), linked); err != nil {
		t.Fatal(err)
	}
	probe(t.Context(), sessionPresenceEntries, SessionUnknown)
	if err := os.Remove(linked); err != nil {
		t.Fatal(err)
	}
	presenceFixtureWrite(t, target)
	probe(t.Context(), 1, SessionUnknown)
	probe(t.Context(), 2, SessionPresent)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	probe(ctx, sessionPresenceEntries, SessionUnknown)
}

func presenceFixtureWrite(t *testing.T, path string) {
	t.Helper()
	// Deliberately not JSONL. The probe only checks the file admission.
	if err := os.WriteFile(path, []byte("metadata-only fixture"), 0600); err != nil {
		t.Fatal(err)
	}
}
