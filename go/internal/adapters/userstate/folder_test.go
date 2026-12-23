package userstate

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestARunFolderIsPrivateAndGoesWithItsRun(t *testing.T) {
	root, dir := world(t)
	first, done, err := RunFolder(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(first); err != nil || info.Mode().Perm() != 0700 || !strings.HasPrefix(first, filepath.Join(dir, ".local/state/tmt/clock")+"/") {
		t.Fatalf("folder %s = %v, %v", first, info, err)
	}
	// What a killed run left: nobody holds its lock.
	runs := filepath.Dir(first)
	left := filepath.Join(runs, "left")
	if err := os.MkdirAll(filepath.Join(left, "deep"), 0700); err != nil {
		t.Fatal(err)
	}
	second, secondDone, err := RunFolder(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatalf("the folder of an ended run stays: %v", err)
	}
	if _, err := os.Stat(first); err != nil || first == second {
		t.Fatalf("a second run removed the folder of the first: %v", err)
	}
	done()
	secondDone()
	if entries, err := os.ReadDir(runs); err != nil || len(entries) != 0 {
		t.Fatalf("folders stay after their runs: %v, %v", entries, err)
	}
}

func TestRunsAtTheSameTimeKeepTheirFolders(t *testing.T) {
	root, _ := world(t)
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			for range 20 {
				path, done, err := RunFolder(t.Context(), root)
				if err != nil {
					t.Error(err)
					return
				}
				if err := os.WriteFile(filepath.Join(path, "file"), nil, 0600); err != nil {
					t.Error(err)
				}
				done()
			}
		})
	}
	wait.Wait()
}

func TestARunFolderIsNotMadeInAFolderOfOthers(t *testing.T) {
	root, _ := world(t)
	path, done, err := RunFolder(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	done()
	runs := filepath.Dir(path)
	if err := os.Chmod(runs, 0755); err != nil {
		t.Fatal(err)
	}
	if path, _, err := RunFolder(t.Context(), root); err == nil {
		t.Fatalf("made %s in a folder that others can read", path)
	}
	elsewhere := t.TempDir()
	if err := os.Remove(runs); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, runs); err != nil {
		t.Fatal(err)
	}
	if path, _, err := RunFolder(t.Context(), root); err == nil {
		t.Fatalf("followed a link to make %s", path)
	}
}
