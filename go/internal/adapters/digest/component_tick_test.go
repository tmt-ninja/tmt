package digest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestComponentTickKeepsOnePrivateLockAndBoundedLiveness(t *testing.T) {
	root := t.TempDir()
	if at := ReadComponentTick(root); at != nil {
		t.Fatalf("missing tick read as %d", *at)
	}
	first, err := AcquireComponentTick(root)
	if err != nil || first == nil {
		t.Fatalf("first tick: %v", err)
	}
	defer first.Close()
	if second, err := AcquireComponentTick(root); err != nil || second != nil {
		t.Fatalf("contending tick acquired state: %v, %v", second, err)
	}
	first.Record(42)
	first.Record(43)
	if at := ReadComponentTick(root); at == nil || *at != 43 {
		t.Fatalf("liveness did not retain newest record: %v", at)
	}
	path := filepath.Join(root, "digest", "tick.json")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("liveness mode: %v, %v", info, err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if at := ReadComponentTick(root); at != nil {
		t.Fatalf("non-private tick read as %d", *at)
	}
	first.Record(44)
	if at := ReadComponentTick(root); at == nil || *at != 44 {
		t.Fatalf("replacement did not restore private evidence: %v", at)
	}
}

func TestComponentTickRefusesALinkedStateDirectory(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "digest")); err != nil {
		t.Fatal(err)
	}
	if lease, err := AcquireComponentTick(root); lease != nil || !errors.Is(err, ErrTickDirectory) {
		t.Fatalf("linked Digest directory = %v, %v", lease, err)
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatalf("linked target changed: %v, %v", entries, err)
	}
}
