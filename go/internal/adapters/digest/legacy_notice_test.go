package digest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func writeLegacyMarker(t *testing.T, path, body string, mode os.FileMode, modified time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyNoticeCleanupOnlyOnWinningClaim(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	root := home.Root{Dir: t.TempDir()}
	if claimed, err := ClaimLegacyNotice(ctx, root, core.DriverClaude, "existing"); err != nil || !claimed {
		t.Fatalf("initial claim = %t, %v", claimed, err)
	}
	dir := filepath.Join(root.Dir, "hook-notices")
	const suffix = "-0123456789abcdef0123456789abcdef"
	old := time.Now().Add(-31 * 24 * time.Hour)
	expired := filepath.Join(dir, "custom-driver_2"+suffix)
	writeLegacyMarker(t, expired, "", 0600, old)
	nonempty := filepath.Join(dir, "claude"+suffix)
	foreign := filepath.Join(dir, "Foreign"+suffix)
	public := filepath.Join(dir, "agy"+suffix)
	recent := filepath.Join(dir, "pi"+suffix)
	writeLegacyMarker(t, nonempty, "retained fixture bytes", 0600, old)
	writeLegacyMarker(t, foreign, "", 0600, old)
	writeLegacyMarker(t, public, "", 0644, old)
	writeLegacyMarker(t, recent, "", 0600, time.Now())
	target := filepath.Join(t.TempDir(), "target")
	writeLegacyMarker(t, target, "", 0600, old)
	link := filepath.Join(dir, "codex"+suffix)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(dir, "gemini"+suffix)
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(directory, old, old); err != nil {
		t.Fatal(err)
	}

	if claimed, err := ClaimLegacyNotice(ctx, root, core.DriverClaude, "existing"); err != nil || claimed {
		t.Fatalf("taken claim = %t, %v", claimed, err)
	}
	if _, err := os.Lstat(expired); err != nil {
		t.Fatalf("taken claim swept the directory: %v", err)
	}
	if claimed, err := ClaimLegacyNotice(ctx, root, core.DriverClaude, "fresh"); err != nil || !claimed {
		t.Fatalf("winning claim = %t, %v", claimed, err)
	}
	if _, err := os.Lstat(expired); !os.IsNotExist(err) {
		t.Fatalf("owned expired marker survived: %v", err)
	}
	for _, path := range []string{nonempty, foreign, public, recent, target, link, directory} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("cleanup changed protected entry %s: %v", filepath.Base(path), err)
		}
	}
}

func TestLegacyNoticeCleanupStrictCutoffAndDeadline(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "hook-notices")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	dir, err := base.Open("hook-notices")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	now := time.Unix(1800000000, 0)
	cutoff := now.Add(-30 * 24 * time.Hour)
	boundary := filepath.Join(path, "claude-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	older := filepath.Join(path, "claude-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	writeLegacyMarker(t, boundary, "", 0600, cutoff)
	writeLegacyMarker(t, older, "", 0600, cutoff.Add(-time.Second))
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	removeOldLegacyNoticeMarkers(expired, base, dir, now)
	if _, err := os.Lstat(older); err != nil {
		t.Fatalf("expired sweep removed a marker: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	removeOldLegacyNoticeMarkers(ctx, base, dir, now)
	if _, err := os.Lstat(older); !os.IsNotExist(err) {
		t.Fatalf("strictly older marker survived: %v", err)
	}
	if _, err := os.Lstat(boundary); err != nil {
		t.Fatalf("marker at cutoff did not survive: %v", err)
	}
}
