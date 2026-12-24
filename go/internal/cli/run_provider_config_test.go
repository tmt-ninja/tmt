package cli

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// TestRunTakesProviderLaunchDefaultsFromTheFile follows native run.rs
// (#7316): a new launch of a known provider takes providers.toml's command
// when typed bare and its arguments when none are typed, the file's child
// environment, no launch preset, and a required channel refuses a file
// environment that changes the child.
func TestRunTakesProviderLaunchDefaultsFromTheFile(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	wrapper := filepath.Join(world, "claude-wrapper")
	typed := filepath.Join(world, "claude")
	for _, path := range []string{wrapper, typed} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 96\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	file := "[claude]\ncommand = ['" + wrapper + "', '--from-file']\n[claude.env]\nPROVIDER_FIXTURE_ONLY = 'set'\n"
	if err := os.WriteFile(filepath.Join(world, providerconfig.FileName), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Setenv("PATH", world)
	prepare := func(args ...string) runPlan {
		t.Helper()
		inv, failure := parse(append([]string{"run", "--"}, args...))
		if failure != nil {
			t.Fatal(failure)
		}
		plan, failure := prepareRun(t.Context(), root, inv, runCallerHosts{}, providers)
		if failure != nil {
			t.Fatalf("%v: %+v", args, failure)
		}
		return plan
	}
	for _, row := range []struct {
		args       []string
		path, want string
		absent     string
	}{
		{[]string{"Member", "claude"}, wrapper, "--from-file", ""},
		{[]string{"Member", "claude", "--own"}, wrapper, "--own", "--from-file"},
		{[]string{"Member", typed}, typed, "--from-file", ""},
	} {
		plan := prepare(row.args...)
		if plan.provider != "claude" || plan.command.Path != row.path || !slices.Contains(plan.command.Args, row.want) ||
			row.absent != "" && slices.Contains(plan.command.Args, row.absent) ||
			!slices.Contains(plan.command.Env, "PROVIDER_FIXTURE_ONLY=set") || !plan.fileSettings {
			t.Fatalf("%v: plan path %q args %q fileSettings %v", row.args, plan.command.Path, plan.command.Args, plan.fileSettings)
		}
	}
	inv, failure := parse([]string{"run", "--channel", "--", "Member", "claude"})
	if failure != nil {
		t.Fatal(failure)
	}
	if _, refused := prepareRun(t.Context(), root, inv, runCallerHosts{}, providers); refused == nil || refused.Code != "CHANNEL_UNSUPPORTED" ||
		refused.Message != "Provider env from providers.toml changes the child environment and is unsupported by message channels." {
		t.Fatalf("channel with a changing file env = %+v", refused)
	}
	plan := prepare("Member", typed, "--own")
	if !plan.fileSettings || slices.Contains(plan.command.Args, "--from-file") {
		t.Fatalf("env alone still marks file settings: %+v", plan)
	}
	plain, failure := prepareRun(t.Context(), root, func() invocation {
		inv, _ := parse([]string{"run", "--", "Member", wrapper})
		return inv
	}(), runCallerHosts{}, providers)
	if failure != nil || plain.fileSettings || slices.Contains(plain.command.Env, "PROVIDER_FIXTURE_ONLY=set") {
		t.Fatalf("an unknown program took provider defaults: %+v %v", plain, failure)
	}
	t.Run("generated resumes use only the file environment", func(t *testing.T) {
		app := systemApplication()
		app.providers = providers
		driver := core.DriverClaude
		snapshot := &core.ResumeSnapshot{Identity: core.Identity{Name: "Member"}, PreferredDriver: &driver}
		for _, args := range [][]string{
			{"resume", "--new", "--", "Member"},
			{"resume", "--driver", "claude", "--", "Member"},
		} {
			inv, failure := parse(args)
			if failure != nil {
				t.Fatalf("%v: %+v", args, failure)
			}
			var plan runPlan
			if inv.has("new") {
				plan, _, failure = app.prepareFreshResume(t.Context(), root, nil, inv, snapshot, io.Discard)
			} else {
				plan, failure = app.prepareSwitchRelaunch(t.Context(), root, inv, bindingCLI{}, snapshot, switchRequest{}, "claude", io.Discard)
			}
			if failure != nil || plan.command.Path != typed || slices.Contains(plan.command.Args, "--from-file") ||
				!slices.Contains(plan.command.Env, "PROVIDER_FIXTURE_ONLY=set") || !plan.fileSettings {
				t.Fatalf("%v: plan path %q args %q fileSettings %v failure %+v",
					args, plan.command.Path, plan.command.Args, plan.fileSettings, failure)
			}
		}
	})
}

// TestExactResumeTakesOnlyTheProviderFileEnvironment follows native run.rs:
// a resumed session gets its driver's providers.toml environment, never the
// file's command.
func TestExactResumeTakesOnlyTheProviderFileEnvironment(t *testing.T) {
	world := t.TempDir()
	t.Chdir(world)
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	fake := filepath.Join(world, "agy")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := "[agy]\ncommand = ['/opt/elsewhere/agy', '--from-file']\nenv = { PROVIDER_FIXTURE_ONLY = 'resumed' }\n"
	if err := os.WriteFile(filepath.Join(world, providerconfig.FileName), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		t.Fatal(failure)
	}
	const session = "11111111-1111-4111-8111-111111111111"
	driver := core.DriverAgy
	snapshot := core.ResumeSnapshot{
		Selected:        &core.ResumeSession{Driver: driver, ProviderSession: session, Mode: "default"},
		PreferredDriver: &driver,
		ReplayPreset:    &core.ResumeLaunchPreset{Executable: fake, Associated: true},
	}
	plan, failure := prepareExactResume(t.Context(), root, invocation{}, &snapshot, core.ResumePlan{}, io.Discard, providers, &startOptionsPlan{})
	if failure != nil || plan.command.Path != fake || slices.Contains(plan.command.Args, "--from-file") ||
		!slices.Contains(plan.command.Env, "PROVIDER_FIXTURE_ONLY=resumed") || !plan.fileSettings {
		t.Fatalf("resume plan = %+v, %v", plan.command, failure)
	}
}

// TestResumeProbeSeesTheProviderFileTrees follows native
// ProviderEnvironment::with_child_overrides: the session probe reads the
// provider trees under the file's HOME, PATH and provider directories.
func TestResumeProbeSeesTheProviderFileTrees(t *testing.T) {
	base := map[string]string{"HOME": "/home/caller", "PATH": "/bin", "CLAUDE_CONFIG_DIR": "/caller/claude", "LANG": "C"}
	lookup := providerProbeLookup(func(key string) (string, bool) { value, ok := base[key]; return value, ok },
		[]string{"CLAUDE_CONFIG_DIR=", "CODEX_HOME=/file/codex", "HOME=/file/home", "LANG=fr", "PATH=/file/bin"})
	for key, want := range map[string]string{"HOME": "/file/home", "PATH": "/file/bin", "CODEX_HOME": "/file/codex", "LANG": "C"} {
		if got, ok := lookup(key); !ok || got != want {
			t.Fatalf("%s = %q, %v; want %q", key, got, ok, want)
		}
	}
	if value, ok := lookup("CLAUDE_CONFIG_DIR"); ok {
		t.Fatalf("an empty provider directory stays set: %q", value)
	}
	empty := providerProbeLookup(func(key string) (string, bool) { value, ok := base[key]; return value, ok }, []string{"HOME="})
	if got, _ := empty("HOME"); got != "/home/caller" {
		t.Fatalf("an empty HOME replaced the caller's: %q", got)
	}
}
