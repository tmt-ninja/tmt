//go:build darwin || linux

package process

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Maps native only_stale_generated_log_files_are_pruned_and_each_pass_is_bounded.
func TestPruneDetachedLogsKeepsForeignAndFreshEntries(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	isLog := func(name string) bool { return strings.HasPrefix(name, "req_") && strings.HasSuffix(name, ".log") }
	PruneDetachedLogs(root, "logs", isLog)
	const name = "logs"
	logs := filepath.Join(dir, name)
	if err := os.Mkdir(logs, 0700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-detachedLogRetention - time.Minute)
	write := func(path string, stale bool) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if stale {
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(filepath.Join(logs, "req_stale.log"), true)
	write(filepath.Join(logs, "req_fresh.log"), false)
	write(filepath.Join(logs, "notes.md"), true)
	target := filepath.Join(dir, "outside.log")
	write(target, true)
	if err := os.Symlink(target, filepath.Join(logs, "req_link.log")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(logs, "req_folder.log"), 0700); err != nil {
		t.Fatal(err)
	}
	PruneDetachedLogs(root, name, isLog)
	if _, err := root.Lstat("logs/req_stale.log"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale generated log survived: %v", err)
	}
	for _, path := range []string{"logs/req_fresh.log", "logs/notes.md", "logs/req_link.log", "logs/req_folder.log", "outside.log"} {
		if _, err := root.Lstat(path); err != nil {
			t.Fatalf("protected %s: %v", path, err)
		}
	}
	for i := range detachedLogPruneLimit + 3 {
		write(filepath.Join(logs, fmt.Sprintf("req_%d.log", i)), true)
	}
	for _, want := range []int{3, 0} {
		PruneDetachedLogs(root, name, isLog)
		entries, err := os.ReadDir(logs)
		if err != nil {
			t.Fatal(err)
		}
		remaining := 0
		for _, entry := range entries {
			if entry.Type().IsRegular() && isLog(entry.Name()) && entry.Name() != "req_fresh.log" {
				remaining++
			}
		}
		if remaining != want {
			t.Fatalf("%d stale generated logs remain, want %d", remaining, want)
		}
	}
}
