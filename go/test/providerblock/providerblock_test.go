package providerblock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeBin(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestGuardBlocksOnlyProvidersALaterEntryWouldResolve(t *testing.T) {
	privateRoot := t.TempDir()
	t.Cleanup(OverridePrivateRoots(privateRoot))

	fixture := filepath.Join(privateRoot, "fixture")
	if err := os.Mkdir(fixture, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "pi"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	system := fakeBin(t, "claude", "codex") // outside privateRoot: counts as host
	got, err := Guard(fixture + ":" + system)
	if err != nil {
		t.Fatal(err)
	}
	entries := filepath.SplitList(got)
	if len(entries) != 3 || entries[0] != fixture || entries[2] != system {
		t.Fatalf("Guard = %q, want fixture, blocker, system", got)
	}
	block := entries[1]
	for name, want := range map[string]string{"pi": fixture, "claude": block, "codex": block} {
		if resolved := lookup(entries, name); resolved != filepath.Join(want, name) {
			t.Fatalf("%s resolves to %q, want in %q", name, resolved, want)
		}
	}
	if resolved := lookup(entries, "gemini"); resolved != "" {
		t.Fatalf("gemini resolves to %q, want not installed", resolved)
	}
	if again, err := Guard(got); err != nil || again != got {
		t.Fatalf("Guard is not idempotent: %q, %v", again, err)
	}
}

func lookup(entries []string, name string) string {
	for _, entry := range entries {
		if executable(filepath.Join(entry, name)) {
			return filepath.Join(entry, name)
		}
	}
	return ""
}

func TestGuardInsertsBeforeTheFirstNonPrivateEntry(t *testing.T) {
	fixture := fakeBin(t, "pi")
	// /bin and /usr/bin hold no provider CLIs, so nothing is inserted there.
	path := fixture + ":/usr/bin:/bin"
	got, err := Guard(path)
	if err != nil || got != path {
		t.Fatalf("Guard(%q) = %q, %v; want unchanged", path, got, err)
	}
}

func TestStubReportsTheBlockAndExits97(t *testing.T) {
	dir, err := stubDir([]string{"claude"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(dir, "claude")
	data, err := os.ReadFile(stub)
	if err != nil || !executable(stub) || !strings.Contains(string(data), "blocked real provider claude") ||
		!strings.Contains(string(data), "exit 97") {
		t.Fatalf("stub %q = %q, %v", stub, data, err)
	}
}

func TestPrivateIsTheProcessTempTree(t *testing.T) {
	if !private(t.TempDir()) {
		t.Fatal("t.TempDir is not private")
	}
	for _, entry := range []string{"/usr/bin", "/opt/homebrew/bin", "relative/bin", ""} {
		if private(entry) {
			t.Fatalf("%q counted as private", entry)
		}
	}
}

func TestChildReusesInheritedBlockerAndCleanupRemovesOnlyOwnDirs(t *testing.T) {
	privateRoot := t.TempDir()
	t.Cleanup(OverridePrivateRoots(privateRoot))
	system := fakeBin(t, "codex") // outside privateRoot: counts as host
	parent, err := Guard(system)
	if err != nil {
		t.Fatal(err)
	}
	block := filepath.SplitList(parent)[0]
	// A child process starts with an empty cache and the parent's PATH.
	mu.Lock()
	clear(stubs)
	ownedBefore := created
	created = nil
	mu.Unlock()
	child, err := Guard(parent)
	if err != nil || child != parent {
		t.Fatalf("child Guard = %q, %v; want the inherited %q", child, err, parent)
	}
	if err := Cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(block); err != nil {
		t.Fatalf("child cleanup removed the inherited blocker: %v", err)
	}
	mu.Lock()
	created = ownedBefore
	mu.Unlock()
	if err := Cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(block); !os.IsNotExist(err) {
		t.Fatalf("owner cleanup left %s: %v", block, err)
	}
}
