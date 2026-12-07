package install

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestGuidedSetupHookPreviewMatchesNative(t *testing.T) {
	for _, tc := range []struct {
		name          string
		recorded      bool
		invalidRecord bool
		requested     *bool
		wantUsage     bool
		piChanged     bool
	}{
		{name: "absent-choice", wantUsage: true, piChanged: true},
		{name: "remembered-off", recorded: true},
		{name: "explicit-on", recorded: true, requested: new(true), wantUsage: true, piChanged: true},
		{name: "explicit-off", requested: new(false), piChanged: true},
		{name: "invalid-record", invalidRecord: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := t.TempDir()
			fakeHome := filepath.Join(world, "home")
			root := home.Root{Dir: filepath.Join(fakeHome, "core")}
			bin := filepath.Join(world, "private-bin")
			paths := map[string]string{
				"HOME": fakeHome, "XDG_CONFIG_HOME": filepath.Join(fakeHome, "xdg"), "PATH": bin,
				"TMT_HOME": root.Dir, "TMT_GO_HOME": root.Dir,
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, dir := range []string{bin, root.Dir, filepath.Join(fakeHome, ".claude"),
				filepath.Join(fakeHome, ".codex"), filepath.Join(fakeHome, ".gemini", "config")} {
				must(os.MkdirAll(dir, 0700))
			}
			for _, provider := range []string{"tmt", flavor.Binary, "codex", "agy", "pi"} {
				must(os.WriteFile(filepath.Join(bin, provider), []byte("#!/bin/sh\n: > unexpected-exec\n"), 0700))
			}
			// A config-only Claude has invalid settings too. Only present Agy
			// reports them as kept because Claude's settings are never selected.
			must(os.WriteFile(filepath.Join(fakeHome, ".claude", "settings.json"), []byte("{"), 0600))
			agySettings := filepath.Join(fakeHome, ".gemini", "config", "hooks.json")
			must(os.WriteFile(agySettings, []byte("{"), 0600))
			codexSettings := filepath.Join(fakeHome, ".codex", "hooks.json")
			record := filepath.Join(root.Dir, setupRecordName)
			if tc.recorded {
				body, err := json.Marshal(map[string]any{
					"version": 1,
					"hooks": []usage.SetupHookConsent{{Driver: "codex", Settings: codexSettings,
						Launcher: filepath.Join(bin, flavor.Binary), Usage: new(false)}},
					"perLaunch": []usage.SetupLaunchConsent{{Driver: "pi", Usage: false}},
				})
				must(err)
				must(os.WriteFile(record, body, 0600))
			}
			if tc.invalidRecord {
				must(os.WriteFile(record, []byte("{"), 0600))
			}
			before := snapshotExtensionPrefix(t, world)
			plan, err := PlanGuidedSetupHooks(root, fakeHome, world, []string{bin}, func(key string) string { return paths[key] }, tc.requested)
			if tc.invalidRecord {
				if err == nil || !strings.Contains(err.Error(), "setup record is invalid") ||
					len(plan.Files)+len(plan.PerLaunch)+len(plan.Kept) != 0 {
					t.Fatalf("invalid setup record returned %+v (%v)", plan, err)
				}
			} else {
				if err != nil || len(plan.Files) != 1 || len(plan.PerLaunch) != 1 || len(plan.Kept) != 1 {
					t.Fatalf("guided hooks plan = %+v (%v)", plan, err)
				}
				file, pi := plan.Files[0].Preview(), plan.PerLaunch[0]
				if file.Provider != "codex" || !file.Changed || file.SettingsPath != codexSettings || file.Usage != tc.wantUsage ||
					pi.Plan.Preview().Provider != "pi" || pi.Plan.Preview().Usage != tc.wantUsage ||
					pi.Plan.Preview().Changed != tc.piChanged || (pi.Before != nil) != tc.recorded ||
					pi.Before != nil && *pi.Before || plan.Kept[0].Path != agySettings {
					t.Fatalf("file plan %+v, Pi plan %+v, kept %+v", file, pi.Plan.Preview(), plan.Kept)
				}
			}
			t.Run("native", func(t *testing.T) {
				stdout, stderr := runNativeGuidedSetupPreview(t, world, paths, tc.requested)
				if tc.invalidRecord {
					if !strings.Contains(stderr, "setup record is invalid") || stdout != "" {
						t.Fatalf("native bad-record refusal: %q / %q", stdout, stderr)
					}
					return
				}
				if !strings.Contains(stderr, "pass --yes to apply the plan") ||
					!strings.Contains(stdout, "~/.codex/hooks.json") || !strings.Contains(stdout, "~/.gemini/config/hooks.json") ||
					strings.Contains(stdout, "~/.claude/settings.json") ||
					!strings.Contains(stdout, plan.Kept[0].Reason) {
					t.Fatalf("native preview differs from the hook and kept rows: %q / %q", stdout, stderr)
				}
				piChange := "per-launch usage collection off (saved in setup record)"
				if tc.wantUsage {
					piChange = "per-launch usage collection on (saved in setup record)"
				}
				if strings.Contains(stdout, piChange) != tc.piChanged ||
					strings.Contains(stdout, "codex: consumption collection is off") == tc.wantUsage ||
					strings.Contains(stdout, "pi: consumption collection is off") == tc.wantUsage {
					t.Fatalf("native usage rows differ: %q", stdout)
				}
			})
			if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
				t.Fatal("guided preview changed the private fixture")
			}
		})
	}
}

func runNativeGuidedSetupPreview(t *testing.T, world string, paths map[string]string, requested *bool) (stdout, stderr string) {
	t.Helper()
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("native setup preview executable unavailable")
	}
	env := make([]string, 0, len(paths))
	for key, value := range paths {
		env = append(env, key+"="+value)
	}
	args := []string{"setup"}
	if requested != nil {
		if *requested {
			args = append(args, "--usage")
		} else {
			args = append(args, "--no-usage")
		}
	}
	out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: native, Args: args, Env: env, Dir: world, Timeout: 10 * time.Second, MaxOut: 64 << 10,
	})
	if err != nil || out.ExitCode != 1 || out.Truncated {
		t.Fatalf("native preview: exit=%d stdout=%q stderr=%q error=%v", out.ExitCode, out.Stdout, out.Stderr, err)
	}
	return string(out.Stdout), string(out.Stderr)
}

func TestGuidedSetupClaudeAllowanceMatchesNative(t *testing.T) {
	for _, tc := range []struct {
		name          string
		state         providerModState
		rememberedOff bool
		requested     *bool
		invalidHook   bool
		step          GuidedAllowanceStep
	}{
		{name: "install", state: modAbsent, step: GuidedAllowanceInstall},
		{name: "refresh", state: modStale, step: GuidedAllowanceRefresh},
		{name: "blocked", state: modForeign, step: GuidedAllowanceBlocked},
		{name: "current", state: modCurrent},
		{name: "remembered-off-removes-current", state: modCurrent, rememberedOff: true, step: GuidedAllowanceRemove},
		{name: "explicit-off-removes-stale", state: modStale, requested: new(false), step: GuidedAllowanceRemove},
		{name: "remembered-off-keeps-absent", state: modAbsent, rememberedOff: true},
		{name: "explicit-off-keeps-foreign", state: modForeign, requested: new(false)},
		{name: "explicit-on-overrides-remembered", state: modAbsent, rememberedOff: true, requested: new(true), step: GuidedAllowanceInstall},
		{name: "kept-hook-does-not-plan-mod", state: modAbsent, invalidHook: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := t.TempDir()
			fakeHome := filepath.Join(world, "home")
			bin := filepath.Join(world, "private-bin")
			root := home.Root{Dir: filepath.Join(fakeHome, "core")}
			paths := map[string]string{
				"HOME": fakeHome, "XDG_CONFIG_HOME": filepath.Join(fakeHome, "xdg"), "PATH": bin,
				"TMT_HOME": root.Dir, "TMT_GO_HOME": root.Dir,
			}
			getenv := func(key string) string { return paths[key] }
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			write := func(path string, body []byte, mode os.FileMode) {
				t.Helper()
				must(os.MkdirAll(filepath.Dir(path), 0700))
				must(os.WriteFile(path, body, mode))
			}
			for _, name := range []string{"tmt", flavor.Binary, "claude"} {
				write(filepath.Join(bin, name), []byte("#!/bin/sh\n: > unexpected-exec\n"), 0700)
			}
			providers, _ := providerGuidanceTargets(fakeHome, world, getenv)
			provider := providers[slices.IndexFunc(providers, func(p guidanceProvider) bool { return p.agent == "claude" })]
			mod, err := claudeAllowanceMod(provider)
			must(err)
			switch tc.state {
			case modForeign:
				write(filepath.Join(mod.target, "foreign.txt"), []byte("keep private fixture"), 0600)
			case modCurrent, modStale:
				digest := mod.digest()
				marker, err := json.Marshal(providerMarker{Owner: "tmt", Digest: &digest})
				must(err)
				write(filepath.Join(mod.target, providerModMarker), marker, 0600)
				for _, file := range mod.files {
					write(filepath.Join(mod.target, file.name), file.body, 0600)
				}
				if tc.state == modStale {
					write(filepath.Join(mod.target, mod.files[0].name), []byte("old module"), 0600)
				}
			}
			if tc.rememberedOff {
				body, err := json.Marshal(map[string]any{"version": 1, "hooks": []usage.SetupHookConsent{{
					Driver: "claude", Settings: provider.settings, Launcher: filepath.Join(bin, flavor.Binary), Usage: new(false),
				}}})
				must(err)
				write(filepath.Join(root.Dir, setupRecordName), body, 0600)
			}
			if tc.invalidHook {
				write(provider.settings, []byte("{"), 0600)
			}
			before := snapshotExtensionPrefix(t, world)
			plan, err := PlanGuidedSetupHooks(root, fakeHome, world, []string{bin}, getenv, tc.requested)
			var want *GuidedSetupAllowance
			if tc.step != "" {
				want = &GuidedSetupAllowance{Path: mod.target, Step: tc.step}
			}
			matches := plan.Allowance == nil && want == nil ||
				plan.Allowance != nil && want != nil && plan.Allowance.Path == want.Path && plan.Allowance.Step == want.Step
			if err != nil || !matches ||
				(len(plan.Kept) == 1 && len(plan.Files) == 0) != tc.invalidHook {
				t.Fatalf("guided plan = %+v, allowance = %+v; want %+v (%v)", plan, plan.Allowance, want, err)
			}
			t.Run("native", func(t *testing.T) {
				stdout, stderr := runNativeGuidedSetupPreview(t, world, paths, tc.requested)
				hasRow := strings.Contains(stdout, "~/.claude/skills/tmt-allowance") &&
					strings.Contains(stdout, "rate-limit windows")
				blocked := "Leaves " + mod.target + " as it is: it is not TMT's, so the claude mod is not installed."
				wantRow := tc.step != "" && tc.step != GuidedAllowanceBlocked
				if !strings.Contains(stderr, "pass --yes to apply the plan") || hasRow != wantRow ||
					strings.Contains(stdout, blocked) != (tc.step == GuidedAllowanceBlocked) {
					t.Fatalf("native allowance row for %q: %q / %q", tc.step, stdout, stderr)
				}
			})
			if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
				t.Fatal("guided allowance preview changed the private fixture")
			}
		})
	}
}

func TestGuidedSetupClaudeAllowancePropagatesInspectionError(t *testing.T) {
	loop := filepath.Join(t.TempDir(), "loop")
	if err := os.Symlink("loop", loop); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(loop, "skills")
	_, statErr := os.Lstat(directory)
	var pathErr *os.PathError
	if !errors.As(statErr, &pathErr) {
		t.Fatalf("private symlink loop did not produce a path error: %v", statErr)
	}
	provider := guidanceProvider{guidanceTarget: guidanceTarget{directory: directory}}
	plan, err := planGuidedClaudeAllowance(provider, true)
	if plan != nil || !errors.Is(err, pathErr.Err) {
		t.Fatalf("allowance plan = %+v, error = %v, want %v", plan, err, pathErr.Err)
	}
}

// Native guided.rs:153–176 and setup/publication.rs:54–99 allow a linked
// Agy settings target of any basename after validating the owned regular
// file. The bounded reader and provider-specific refusal still apply.
func TestGuidedSetupPlansOnlyEligibleLinkedSettings(t *testing.T) {
	for _, tc := range []struct {
		name, provider, directory, body, refusal string
		targetIsDir                              bool
	}{
		{name: "owned Agy target", provider: "agy", directory: ".gemini/config", body: "{}"},
		{name: "malformed Agy target", provider: "agy", directory: ".gemini/config", body: "{",
			refusal: "Provider settings must be valid JSON with unambiguous hook objects and arrays."},
		{name: "oversized Agy target", provider: "agy", directory: ".gemini/config", body: strings.Repeat(" ", setupSettingsLimit+1),
			refusal: "File exceeds the input bound."},
		{name: "dangling Agy link", provider: "agy", directory: ".gemini/config",
			refusal: "which could not be resolved"},
		{name: "nonregular Agy target", provider: "agy", directory: ".gemini/config", targetIsDir: true,
			refusal: "must be a regular file owned by the current user"},
		{name: "Codex link", provider: "codex", directory: ".codex", body: "{}",
			refusal: "TMT will not follow or replace it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			userHome := filepath.Join(world, "home")
			settingsDir := filepath.Join(userHome, tc.directory)
			bin := filepath.Join(world, "private-bin")
			for _, path := range []string{settingsDir, bin} {
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{flavor.Binary, tc.provider} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("fixture, never executed"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			target := filepath.Join(settingsDir, "other.json")
			switch {
			case tc.targetIsDir:
				if err := os.Mkdir(target, 0700); err != nil {
					t.Fatal(err)
				}
			case tc.body != "":
				if err := os.WriteFile(target, []byte(tc.body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			settings := filepath.Join(settingsDir, "hooks.json")
			if err := os.Symlink("other.json", settings); err != nil {
				t.Fatal(err)
			}
			before := snapshotExtensionPrefix(t, world)
			plan, err := PlanGuidedSetupHooks(home.Root{Dir: filepath.Join(world, "core")}, userHome,
				world, []string{bin}, func(string) string { return "" }, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.refusal == "" {
				if len(plan.Files) != 1 || len(plan.Kept) != 0 {
					t.Fatalf("owned Agy target was not planned: %+v", plan)
				}
				preview := plan.Files[0].Preview()
				resolved, _ := plan.Files[0].SettingsPreviewPaths()
				if preview.Provider != "agy" || preview.SettingsPath != settings || !preview.Changed || resolved != target {
					t.Fatalf("linked settings preview = %+v, resolved to %q", preview, resolved)
				}
			} else if len(plan.Files) != 0 || len(plan.Kept) != 1 || plan.Kept[0].Path != settings ||
				!strings.Contains(plan.Kept[0].Reason, tc.refusal) {
				t.Fatalf("guided linked settings refusal = %+v, want %q", plan, tc.refusal)
			}
			if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
				t.Fatal("guided plan changed the linked fixture")
			}
		})
	}
}
