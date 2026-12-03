package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupPublicationBacksUpExactBytesAndRefusesAChangedPlan(t *testing.T) {
	world := t.TempDir()
	settings := filepath.Join(world, "fake-claude", "settings.json")
	if err := os.Mkdir(filepath.Dir(settings), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte("{\n  \"permissions\": {\"allow\": []}\n}\n")
	if err := os.WriteFile(settings, original, 0640); err != nil {
		t.Fatal(err)
	}
	provider := guidanceProvider{guidanceTarget: guidanceTarget{agent: "claude"}, settings: settings}
	plan, err := prepareSetupFile(provider, filepath.Join(world, "fake-bin", "tmt"), false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := plan.apply()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(backup) != filepath.Join(filepath.Dir(settings), setupBackupDirectory) {
		t.Fatalf("backup location = %s", backup)
	}
	for _, expected := range []struct {
		path string
		body []byte
	}{{backup, original}, {settings, plan.after}} {
		actual, err := os.ReadFile(expected.path)
		if err != nil || !bytes.Equal(actual, expected.body) {
			t.Fatalf("%s = %s (%v)", expected.path, actual, err)
		}
		info, err := os.Stat(expected.path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("%s mode = %v (%v)", expected.path, info, err)
		}
	}
	edited := []byte(`{"userEdit":true}`)
	if err := os.WriteFile(settings, edited, 0600); err != nil {
		t.Fatal(err)
	}
	if backup, err := plan.apply(); backup != "" || !errors.Is(err, setupInputChanged) {
		t.Fatalf("stale plan = backup %q, error %v", backup, err)
	}
	if current, err := os.ReadFile(settings); err != nil || !bytes.Equal(current, edited) {
		t.Fatalf("stale plan replaced later edit: %s (%v)", current, err)
	}
	entries, err := os.ReadDir(filepath.Dir(backup))
	if err != nil || len(entries) != 1 {
		t.Fatalf("stale plan created another backup: %v (%v)", entries, err)
	}
}

func TestSetupPublicationPinsAGYLinkAndKeepsItsSymlink(t *testing.T) {
	world := t.TempDir()
	settings := filepath.Join(world, "fake-agy", "hooks.json")
	dotfiles := filepath.Join(world, "dotfiles")
	for _, dir := range []string{dotfiles, filepath.Dir(settings)} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	original := []byte("{\"version\":1}\n")
	first := filepath.Join(dotfiles, "first.json")
	second := filepath.Join(dotfiles, "second.json")
	for _, target := range []string{first, second} {
		if err := os.WriteFile(target, original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target string) {
		t.Helper()
		if err := os.Remove(settings); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.Symlink(target, settings); err != nil {
			t.Fatal(err)
		}
	}
	link(first)
	provider := guidanceProvider{guidanceTarget: guidanceTarget{agent: "agy"}, settings: settings}
	plan, err := prepareSetupFile(provider, filepath.Join(world, "fake-bin", "tmt"), false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	link(second)
	if backup, err := plan.apply(); backup != "" || !errors.Is(err, setupInputChanged) {
		t.Fatalf("retargeted settings = %s (%v)", backup, err)
	}
	if untouched, err := os.ReadFile(second); err != nil || !bytes.Equal(untouched, original) {
		t.Fatalf("retargeted settings changed: %s (%v)", untouched, err)
	}
	link(first)
	backup, err := plan.apply()
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(settings); err != nil || target != first {
		t.Fatalf("settings symlink changed: %s (%v)", target, err)
	}
	if body, err := os.ReadFile(first); err != nil || !bytes.Equal(body, plan.after) {
		t.Fatalf("settings target was not published: %s (%v)", body, err)
	}
	if filepath.Dir(backup) != filepath.Join(filepath.Dir(settings), setupBackupDirectory) {
		t.Fatalf("link's backup moved next to target: %s", backup)
	}
	for _, dir := range []string{dotfiles, filepath.Dir(settings)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".tmt-setup-") && entry.Name() != setupBackupDirectory {
				t.Fatalf("temporary file left behind: %s", entry.Name())
			}
		}
	}
}
