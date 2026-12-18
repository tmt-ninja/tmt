package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSetupPlanPreservesOpaqueSettingsAndReversesNativeInsertion(t *testing.T) {
	for _, test := range []struct {
		provider, container, settings string
	}{
		{"claude", "hooks", "claude/settings.json"},
		{"codex", "hooks", "codex/hooks.json"},
		{"agy", "tmt", "home/.gemini/config/hooks.json"},
	} {
		t.Run(test.provider, func(t *testing.T) {
			world := t.TempDir()
			bin := filepath.Join(world, "bin")
			home := filepath.Join(world, "home")
			tmux := filepath.Join(world, "tmux")
			settings := filepath.Join(world, test.settings)
			for _, dir := range []string{bin, home, tmux, filepath.Dir(settings)} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(bin, "tmt")
			if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
				t.Fatal(err)
			}

			original := []byte("{\n \"keep\": 1e999,\n \"" + test.container + "\": {\"Other\": [{\"opaque\":1e999}]}\n}\n")
			next, used, err := planSetupDocument(original, test.provider, path, false, false)
			if err != nil || used || !bytes.Contains(next, []byte(`"Other": [{"opaque":1e999}]`)) {
				t.Fatalf("install plan = %s, used = %v (%v)", next, used, err)
			}
			repeat, used, err := planSetupDocument(next, test.provider, path, false, false)
			if err != nil || !used || !bytes.Equal(repeat, next) {
				t.Fatalf("repeat plan = %s, used = %v (%v)", repeat, used, err)
			}
			removed, used, err := planSetupDocument(next, test.provider, path, true, true)
			if err != nil || !used || !bytes.Equal(removed, original) {
				t.Fatalf("removed bytes = %s, want %s, used = %v (%v)", removed, original, used, err)
			}
		})
	}
}

func TestSetupPlanRefusesEditsAndChecksProjectedBound(t *testing.T) {
	edited := []byte(`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"'/somewhere/tmt' __hook claude","timeout":4}]}]}}`)
	if next, _, err := planSetupDocument(edited, "claude", "/fixture/tmt", false, false); next != nil || !errors.Is(err, editedSetupHook) {
		t.Fatalf("edited entry = %q %v", next, err)
	}
	large := append([]byte(`{"untouched":"`), bytes.Repeat([]byte("x"), setupSettingsLimit-60)...)
	large = append(large, []byte(`"}`)...)
	if next, _, err := planSetupDocument(large, "claude", "/fixture/tmt", false, true); next != nil || !errors.Is(err, setupSettingsTooLarge) {
		t.Fatalf("projected limit = %d %v", len(next), err)
	}
}
