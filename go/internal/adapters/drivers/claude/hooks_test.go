package claude

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestDigestLaunchHooksAreInlineAndPreserveCallerSettings(t *testing.T) {
	command, launcher, launch := claudeDigestLaunchFixture(t, "",
		"--settings", `{"model":"chosen","hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"user hook"}]}]}}`,
		"--", "--settings")
	// The callback echoes its arguments, so the Stop observer can run.
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	got, err := AddDigestLaunchHooks(command, launcher, launch, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Args) != 4 || got.Args[0] != "--settings" || !slices.Equal(got.Args[2:], command.Args[2:]) {
		t.Fatalf("prepared argv = %q", got.Args)
	}
	var settings struct {
		Model string
		Hooks map[string][]hookGroup
	}
	if err := json.Unmarshal([]byte(got.Args[1]), &settings); err != nil {
		t.Fatal(err)
	}
	start := settings.Hooks["SessionStart"]
	if settings.Model != "chosen" || len(settings.Hooks) != 9 || len(start) != 2 || start[0].Hooks[0].Command != "user hook" {
		t.Fatalf("prepared inline settings = %+v", settings)
	}
	if pre := settings.Hooks["PreToolUse"][0]; pre.Matcher != "AskUserQuestion|ExitPlanMode" {
		t.Fatalf("PreToolUse matcher = %q", pre.Matcher)
	}
	stop := settings.Hooks["Stop"][0].Hooks[0]
	if stop.Timeout != 3 {
		t.Fatalf("Stop timeout = %d", stop.Timeout)
	}
	out, err := exec.CommandContext(t.Context(), "/bin/sh", "-c", stop.Command).CombinedOutput()
	if err != nil || string(out) != "__hook\nclaude\n--activity-only\n" {
		t.Fatalf("Stop callback = %q, %v", out, err)
	}
	entries, err := os.ReadDir(filepath.Join(command.Dir, "fake-claude"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("inline composition wrote files: %v, %v", entries, err)
	}
}

func TestDigestLaunchHooksRefuseUnsupportedSettings(t *testing.T) {
	for _, args := range [][]string{
		{"--bare"},
		{"--settings"},
		{"--settings={}", "--settings={}"},
		{`--settings={"disableAllHooks":true}`},
		{`--settings={"hooks":{"Stop": false}}`},
	} {
		command, launcher, launch := claudeDigestLaunchFixture(t, "", args...)
		if _, err := AddDigestLaunchHooks(command, launcher, launch, false); err == nil {
			t.Errorf("accepted settings %q", args)
		}
	}
}

// GO2-05: native drivers/claude/digest/tests.rs
// launches_add_no_plugin_dir_and_keep_the_users_own. The launch adds only
// inline settings: no plugin directory, the user's own --plugin-dir kept,
// and the provider's settings file untouched.
func TestClaudeLaunchesAddNoPluginDirAndKeepTheUsersOwn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		resume string
		extra  []string
	}{
		{name: "fresh"},
		{name: "explicit plugin", extra: []string{"--plugin-dir", "/user/plugin"}},
		{name: "resume with explicit plugin", resume: "11111111-1111-4111-8111-111111111111", extra: []string{"--plugin-dir", "/user/plugin"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, launcher, launch := claudeDigestLaunchFixture(t, "{}")
			prepared, err := Driver{Executable: "/bin/sh"}.LaunchCommand(ports.AgentLaunch{HomeDir: fixture.Dir, Resume: tc.resume, Extra: tc.extra})
			if err != nil {
				t.Fatal(err)
			}
			prepared.Dir, prepared.Env = fixture.Dir, fixture.Env
			command, err := AddDigestLaunchHooks(prepared, launcher, launch, false)
			if err != nil {
				t.Fatal(err)
			}
			expected := tc.extra
			if tc.resume != "" {
				expected = append([]string{"--resume", tc.resume}, expected...)
			}
			if len(command.Args) != len(expected)+2 || !slices.Equal(command.Args[:len(expected)], expected) ||
				command.Args[len(expected)] != "--settings" {
				t.Fatalf("prepared argv = %q, want %q followed by inline settings", command.Args, expected)
			}
			var settings struct{ Hooks map[string][]hookGroup }
			if err := json.Unmarshal([]byte(command.Args[len(expected)+1]), &settings); err != nil || len(settings.Hooks["Stop"]) == 0 {
				t.Fatalf("prepared Stop hook = %v, err = %v", settings.Hooks["Stop"], err)
			}
			globalSettings := filepath.Join(fixture.Dir, "fake-claude", "settings.json")
			if got, err := os.ReadFile(globalSettings); err != nil || string(got) != "{}" {
				t.Fatalf("provider settings = %q, %v", got, err)
			}
			if _, err := os.Lstat(filepath.Join(fixture.Dir, "provider-plugins")); !os.IsNotExist(err) {
				t.Fatalf("provider-plugins must be absent, stat error = %v", err)
			}
		})
	}
}
