package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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

			native := os.Getenv("TMT_GO_PARITY_NATIVE")
			if native == "" {
				return
			}
			if err := os.WriteFile(settings, original, 0600); err != nil {
				t.Fatal(err)
			}
			run := func(flags ...string) []byte {
				t.Helper()
				args := append([]string{"setup", test.provider, "--json", "--yes"}, flags...)
				result, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{
					Path: native, Dir: world, Args: args, Timeout: 8 * time.Second, MaxOut: 65_536,
					Env: []string{
						"HOME=" + home, "PATH=" + bin, "TMT_HOME=" + filepath.Join(world, "native"),
						"TMT_GO_HOME=" + filepath.Join(world, "go"), "TMUX_TMPDIR=" + tmux,
						"XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"), "XDG_DATA_HOME=" + filepath.Join(world, "data"),
						"XDG_STATE_HOME=" + filepath.Join(world, "state"), "XDG_CACHE_HOME=" + filepath.Join(world, "cache"),
						"CLAUDE_CONFIG_DIR=" + filepath.Join(world, "claude"), "CODEX_HOME=" + filepath.Join(world, "codex"),
						"PI_CODING_AGENT_DIR=" + filepath.Join(world, "pi"), "PREFIX=" + filepath.Join(world, "prefix"),
					},
				})
				if err != nil || result.ExitCode != 0 {
					t.Fatalf("native %v = %v, %d %s %s", args, err, result.ExitCode, result.Stdout, result.Stderr)
				}
				body, err := os.ReadFile(settings)
				if err != nil {
					t.Fatal(err)
				}
				return body
			}
			if actual := run("--no-usage"); !bytes.Equal(actual, next) {
				t.Fatalf("native add differs\nGo: %s\nRust: %s", next, actual)
			}
			if actual := run("--remove"); !bytes.Equal(actual, removed) {
				t.Fatalf("native removal differs\nGo: %s\nRust: %s", removed, actual)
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
