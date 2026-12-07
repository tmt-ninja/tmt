package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestGuidedSetupFullPreviewMatchesNative(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mixed     bool
		linkedAgy bool
		requested *bool
	}{
		{name: "absent-providers"},
		{name: "mixed-blocked-and-kept", mixed: true},
		{name: "mixed-usage-off", mixed: true, requested: new(false)},
		{name: "resolved-hook-path", mixed: true, linkedAgy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			userHome := filepath.Join(world, "home")
			bin := filepath.Join(world, "private-bin")
			root := home.Root{Dir: filepath.Join(userHome, "core")}
			prefix := filepath.Join(userHome, ".local")
			env := map[string]string{
				"HOME": userHome, "XDG_CONFIG_HOME": filepath.Join(userHome, "xdg"), "PATH": bin,
				"TMT_HOME": root.Dir, "TMT_GO_HOME": root.Dir,
			}
			for key, value := range env {
				t.Setenv(key, value)
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.MkdirAll(bin, 0700))
			must(os.MkdirAll(userHome, 0700))
			executable := []byte("#!/bin/sh\n: > unexpected-exec\n")
			for _, name := range []string{"tmt", flavor.Binary} {
				must(os.WriteFile(filepath.Join(bin, name), executable, 0700))
			}
			if tc.mixed {
				for _, name := range []string{"claude", "agy", "pi"} {
					must(os.WriteFile(filepath.Join(bin, name), executable, 0700))
				}
				must(os.WriteFile(filepath.Join(bin, "codex"), []byte("not executable"), 0600))
				claude := filepath.Join(userHome, ".claude", "skills")
				must(os.MkdirAll(claude, 0700))
				if !tc.linkedAgy {
					must(os.Mkdir(filepath.Join(claude, "tmt-allowance"), 0700))
				}
				must(os.Symlink("../../.older/skill-assets/prior/tmt", filepath.Join(claude, "tmt")))
				agy := filepath.Join(userHome, ".gemini", "config")
				must(os.MkdirAll(agy, 0700))
				if tc.linkedAgy {
					must(os.Mkdir(filepath.Join(agy, "other"), 0700))
					must(os.WriteFile(filepath.Join(agy, "other", "shared-settings.json"), []byte("{}"), 0600))
					must(os.Symlink("other/shared-settings.json", filepath.Join(agy, "hooks.json")))
					owned, err := skills.EncodeOwners(map[string]skills.OwnerRecord{
						"example": {Owner: "ops", Digest: strings.Repeat("a", 64), Targets: []string{}},
					})
					must(err)
					must(os.Mkdir(root.Dir, 0700))
					must(os.WriteFile(filepath.Join(root.Dir, skills.OwnersFile), owned, 0600))
				} else {
					must(os.WriteFile(filepath.Join(agy, "hooks.json"), []byte("{"), 0600))
				}
				partial := writeExtensionPlanRelease(t, prefix, "colab", "tmt-colab", "", executable)
				must(os.Remove(partial))
			}
			before := snapshotInstallFixture(t, world)
			plan, err := install.PlanGuidedSetupHooks(root, userHome, world, []string{bin}, func(key string) string { return env[key] }, tc.requested)
			must(err)
			var stdout bytes.Buffer
			must(writeGuidedSetupPreview(&stdout, clistyle.Terminal{}, userHome, plan, readGuidedExtensionPlan(root, prefix)))
			if !strings.HasPrefix(stdout.String(), "AGENTS ") || !strings.Contains(stdout.String(), "Official extensions (bundled agent skills included)") {
				t.Fatalf("incomplete guided preview: %q", stdout.String())
			}
			t.Run("native", func(t *testing.T) {
				native := os.Getenv("TMT_GO_PARITY_NATIVE")
				if native == "" {
					t.Skip("native setup preview executable unavailable")
				}
				environment := make([]string, 0, len(env))
				for key, value := range env {
					environment = append(environment, key+"="+value)
				}
				args := []string{"setup"}
				if tc.requested != nil && !*tc.requested {
					args = append(args, "--no-usage")
				}
				out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: native, Args: args, Env: environment, Dir: world, Timeout: 10 * time.Second, MaxOut: 64 << 10,
				})
				if err != nil || out.ExitCode != 1 || out.Truncated || !strings.Contains(string(out.Stderr), "pass --yes to apply the plan") {
					t.Fatalf("native preview: exit=%d stdout=%q stderr=%q error=%v", out.ExitCode, out.Stdout, out.Stderr, err)
				}
				want := strings.ReplaceAll(string(out.Stdout), "enable it with: tmt setup ", "enable it with: "+flavor.Binary+" setup ")
				if stdout.String() != want {
					t.Fatalf("guided preview differs\nGo:\n%s\nNative:\n%s", stdout.String(), want)
				}
			})
			if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
				t.Fatal("guided presentation changed the private namespace")
			}
		})
	}
}
