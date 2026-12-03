package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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
				native := os.Getenv("TMT_GO_PARITY_NATIVE")
				if native == "" {
					t.Skip("native setup preview executable unavailable")
				}
				env := make([]string, 0, len(paths))
				for key, value := range paths {
					env = append(env, key+"="+value)
				}
				args := []string{"setup"}
				if tc.requested != nil {
					if *tc.requested {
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
				stdout, stderr := string(out.Stdout), string(out.Stderr)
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

func TestGuidedSetupDoesNotFollowAnUnrelatedAgyFile(t *testing.T) {
	world := t.TempDir()
	userHome := filepath.Join(world, "home")
	settingsDir := filepath.Join(userHome, ".gemini", "config")
	bin := filepath.Join(world, "private-bin")
	for _, path := range []string{settingsDir, bin} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{flavor.Binary, "agy"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("fixture, never executed"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	unrelated := filepath.Join(settingsDir, "other.json")
	if err := os.WriteFile(unrelated, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(settingsDir, "hooks.json")
	if err := os.Symlink("other.json", settings); err != nil {
		t.Fatal(err)
	}
	before := snapshotExtensionPrefix(t, world)
	plan, err := PlanGuidedSetupHooks(home.Root{Dir: filepath.Join(world, "core")}, userHome,
		world, []string{bin}, func(string) string { return "" }, nil)
	if err != nil || len(plan.Files) != 0 || !reflect.DeepEqual(plan.Kept, []GuidedSetupKept{{
		Path: settings, Reason: "The linked settings target is outside the guided setup preview scope; review setup manually.",
	}}) {
		t.Fatalf("guided linked-file boundary = %+v (%v)", plan, err)
	}
	if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("guided plan changed the linked fixture")
	}
}
