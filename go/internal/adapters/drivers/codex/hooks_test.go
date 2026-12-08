//go:build darwin || linux

package codex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestNativeCodexLaunchCompositionPreservesSources(t *testing.T) {
	paths := providerPaths{home: t.TempDir(), system: t.TempDir(), cwd: t.TempDir()}
	config := "[hooks.state.\"/u/hooks.json:stop:0:0\"]\ntrusted_hash='sha256:aa'\n"
	owned := `{"hooks":{"Stop":[{"hooks":[{"command":"'/old/tmt' __hook codex","type":"command","timeout":3}]}]}}`
	fixtureSetting(t, paths.home, "config.toml", config)
	fixtureSetting(t, paths.system, "hooks.json", owned)

	args := []string{"resume", "-c", `hooks.SessionStart=[{hooks=[{type="command",command="echo local",timeout=4}]}]`, "exact", "--", "initial prompt"}
	original := ports.ProcessSpec{Path: "/fake/codex", Dir: paths.cwd, Args: args}
	command, err := addLaunchHooks(original, "/tmp/tmt'go", paths, true)
	if err != nil {
		t.Fatal(err)
	}
	if command.Args[1] != "-c" || !slices.Equal(command.Args[3:], args[1:]) {
		t.Fatalf("resume argument placement = %+v", command.Args)
	}
	hooks, state, err := hookSettings([]byte(command.Args[2]))
	if err != nil || state {
		t.Fatalf("generated override is invalid: %v", err)
	}
	for event, count := range map[string]int{"SessionStart": 2, "SessionEnd": 1, "UserPromptSubmit": 1, "Stop": 1, "Interrupt": 1} {
		groups, ok := hooks[event].([]any)
		if !ok || len(groups) != count {
			t.Fatalf("%s = %+v, want %d groups", event, hooks[event], count)
		}
	}
	if !strings.Contains(command.Args[2], "echo local") || !strings.Contains(command.Args[2], "__digest-hook codex --discover-launch") ||
		strings.Contains(command.Args[2], "trusted_hash") || strings.Contains(command.Args[2], "__hook codex --activity-only") {
		t.Fatalf("incorrect composed override %s", command.Args[2])
	}
	for _, entry := range []struct{ dir, name, want string }{{paths.home, "config.toml", config}, {paths.system, "hooks.json", owned}} {
		got, err := os.ReadFile(filepath.Join(entry.dir, entry.name))
		if err != nil || string(got) != entry.want {
			t.Fatalf("source %s was changed: %v", entry.name, err)
		}
	}
}

func TestNativeCodexLaunchRefusesUnsupportedHookSources(t *testing.T) {
	// The reason is native's: its own unavailable() (drivers/codex/digest.rs
	// :17-19) for a source it will not compose with, and setup's PlanError
	// sentence where compose passes owned_event's error through (:52, :56;
	// setup/mod.rs :112-121).
	const (
		invalid = "Provider settings must be valid JSON with unambiguous hook objects and arrays."
		edited  = "A TMT hook was edited or duplicated; preserve it and resolve the conflict before setup."
	)
	for _, tc := range []struct{ name, value, want string }{
		{"config.toml", "hooks.Stop=[]", ErrHookSources.Error()},
		{"requirements.toml", "allow_managed_hooks_only=true", ErrHookSources.Error()},
		{"hooks.json", `{"hooks":{},"hooks":{}}`, ErrHookSources.Error()},
		// A hook that is not the shipped shape, and the shipped one twice.
		{"hooks.json", `{"hooks":{"Stop":[{"hooks":[{"command":"'/old/tmt' __hook codex","type":"command","timeout":30}]}]}}`, edited},
		{"hooks.json", `{"hooks":{"Stop":[{"hooks":[{"command":"'/old/tmt' __hook codex","type":"command","timeout":3}]},` +
			`{"hooks":[{"command":"'/old/tmt' __hook codex","type":"command","timeout":3}]}]}}`, edited},
		// What cannot be read: an event that is no array, an entry that is
		// no object, an entry without handlers, a command that is no string.
		{"hooks.json", `{"hooks":{"Stop":{}}}`, invalid},
		{"hooks.json", `{"hooks":{"Stop":[7]}}`, invalid},
		{"hooks.json", `{"hooks":{"Stop":[{}]}}`, invalid},
		{"hooks.json", `{"hooks":{"Stop":[{"hooks":[{"command":7}]}]}}`, invalid},
		// Every handler of an entry is read before a candidate is judged
		// (setup/document.rs owned :171-190).
		{"hooks.json", `{"hooks":{"Stop":[{"hooks":[{"command":"'/old/tmt' __hook codex x"},{"command":7}]}]}}`, invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := providerPaths{home: t.TempDir(), system: t.TempDir(), cwd: t.TempDir()}
			fixtureSetting(t, paths.home, tc.name, tc.value)
			_, err := addLaunchHooks(ports.ProcessSpec{Path: "/fake/codex"}, "/tmp/tmt-go", paths, true)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("source refusal = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCodexFolderTrustPrefersExactProjectThenRepository(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	cwd := filepath.Join(root, "work")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	fixtureSetting(t, filepath.Join(root, ".git"), "HEAD", "ref: refs/heads/main")
	if got := localProjectTrust(home, cwd); got != trustUnset {
		t.Fatalf("missing settings trust = %v", got)
	}
	base := "[projects.\"" + root + "\"]\ntrust_level='trusted'\n"
	fixtureSetting(t, home, "config.toml", base)
	if got := localProjectTrust(home, cwd); got != trustTrusted {
		t.Fatalf("repository trust = %v", got)
	}
	fixtureSetting(t, home, "config.toml", base+"[projects.\""+cwd+"\"]\ntrust_level='untrusted'\n")
	if got := folderTrustAdvisory(home, cwd); got != "Codex may ask you to trust this folder in its own window." {
		t.Fatalf("exact trust advisory = %q", got)
	}
	fixtureSetting(t, home, "config.toml", "invalid = [")
	if got := localProjectTrust(home, cwd); got != trustUnknown {
		t.Fatalf("invalid config trust = %v", got)
	}
}

func fixtureSetting(t *testing.T, dir, name, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

// Native CodexLifecycle::prepare_launch and prepare_launch_hooks leave skill
// selection to Codex. Skill publication belongs to the separate setup path.
func TestCodexLaunchLeavesSkillDiscoveryToProvider(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	state := filepath.Join(t.TempDir(), "state")
	paths := providerPaths{home: filepath.Join(home, "codex"), system: t.TempDir(), cwd: repo}
	skillFiles := []string{
		filepath.Join(home, ".agents", "skills", "tmt", "SKILL.md"),
		filepath.Join(paths.home, "skills", "tmt", "SKILL.md"),
		filepath.Join(repo, ".agents", "skills", "tmt", "SKILL.md"),
	}
	for _, path := range skillFiles {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		fixtureSetting(t, filepath.Dir(path), "SKILL.md", "user-owned skill\n")
	}
	const config = "model = 'fixture'\n"
	fixtureSetting(t, paths.home, "config.toml", config)
	env := []string{"HOME=" + home, "CODEX_HOME=" + paths.home}
	for _, args := range [][]string{nil, {"resume", "60000000-0000-4000-8000-000000000001", "--no-daemon"}} {
		command := ports.ProcessSpec{Path: "/fake/codex", Dir: repo, Args: args, Env: slices.Clone(env)}
		withHooks, err := addLaunchHooks(command, "/fake/tmt", paths, true)
		if err != nil {
			t.Fatal(err)
		}
		resuming := len(args) != 0
		prepared := PrepareManagedLaunch(withHooks, state, resuming)
		want := []string{"--no-daemon", "--add-dir", state, "-c", withHooks.Args[1]}
		if resuming {
			want = []string{"resume", "--add-dir", state, "-c", withHooks.Args[2], args[1], "--no-daemon"}
		}
		if !slices.Equal(prepared.Args, want) || !slices.Equal(prepared.Env, env) || prepared.Dir != repo {
			t.Fatalf("launch changed Codex skill discovery: args=%q env=%q dir=%q", prepared.Args, prepared.Env, prepared.Dir)
		}
	}
	if _, err := os.Lstat(state); !os.IsNotExist(err) {
		t.Fatalf("launch materialized state assets: %v", err)
	}
	for _, path := range skillFiles {
		root := filepath.Dir(filepath.Dir(path))
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 1 || entries[0].Name() != "tmt" {
			t.Fatalf("launch changed skill root %s: %v, %v", root, entries, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "user-owned skill\n" {
			t.Fatalf("launch changed existing skill %s: %q, %v", path, got, err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(paths.home, "config.toml")); err != nil || string(got) != config {
		t.Fatalf("launch changed Codex config: %q, %v", got, err)
	}
}

func TestEmbeddedObserversRegisterOnlyImplementedEvents(t *testing.T) {
	paths := providerPaths{home: t.TempDir(), system: t.TempDir(), cwd: t.TempDir()}
	owned := `{"hooks":{"SessionStart":[{"hooks":[{"command":"'/existing/tmt' __hook codex","type":"command","timeout":3}]}]}}`
	fixtureSetting(t, paths.home, "hooks.json", owned)
	args := []string{"resume", "60000000-0000-4000-8000-000000000001", "--no-daemon"}
	if !embeddedLifecycleLaunch(args) || embeddedLifecycleLaunch([]string{"--no-daemon", "--remote", "ws://localhost"}) ||
		embeddedLifecycleLaunch([]string{"app-server", "--no-daemon"}) || embeddedLifecycleLaunch([]string{"--", "--no-daemon"}) {
		t.Fatal("embedded registration did not respect the explicit launch mode")
	}
	original := ports.ProcessSpec{Path: "/fake/codex", Dir: paths.cwd, Args: args}
	command, err := addLaunchHooks(original, "/fixture/tmt", paths, false)
	if err != nil || len(command.Args) != len(args)+2 {
		t.Fatalf("lifecycle registration = %q, %v", command.Args, err)
	}
	hooks, _, err := hookSettings([]byte(command.Args[2]))
	if err != nil || len(hooks) != 4 || hooks["SessionEnd"] == nil || hooks["UserPromptSubmit"] == nil ||
		hooks["Interrupt"] == nil || hooks["Stop"] == nil || strings.Contains(command.Args[2], "__digest-hook") || !slices.Equal(command.Args[3:], args[1:]) {
		t.Fatalf("lifecycle override = %q, %v", command.Args, err)
	}
}
