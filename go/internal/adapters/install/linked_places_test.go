package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Ben's decision of 12-08 (tracker question 1a0fa066): a provider directory
// reached through a link above it is followed on these routes too, as
// native follows it. Every path here is handed in below t.TempDir.

// Uninstall removes TMT's Claude mod, the recorded entry and the setup lock
// through a configuration directory that is a link, as native's remove_hooks
// does (setup/removal.rs :108-125, remove_mod :135-140). Go stopped at the
// mod with "Refusing linked Claude setup path: <link>" and left the rest of
// the uninstall undone.
func TestUninstallRemovesTheClaudeModThroughALinkedDirectoryAsNative(t *testing.T) {
	world := integrationPlanFixture(t)
	root := home.Root{Dir: filepath.Join(world, "state")}
	dotfiles, link := filepath.Join(world, "dotfiles-claude"), filepath.Join(world, ".claude")
	if err := os.MkdirAll(dotfiles, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dotfiles, link); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(link, "settings.json")
	mod, err := claudeAllowanceMod(guidanceProvider{guidanceTarget: guidanceTarget{agent: "claude", directory: filepath.Join(link, "skills")}, settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.publish(modAbsent); err != nil {
		t.Fatal(err)
	}
	if state, err := mod.state(); err != nil || state != modCurrent {
		t.Fatalf("fixture mod = %q, %v", state, err)
	}
	writeIntegrationRecord(t, root, usage.SetupHookConsent{Driver: "claude", Settings: settings, Launcher: filepath.Join(world, "launcher", "tmt")})
	removed, err := removeHooks(root, hookStep{kind: hookStepForget, driver: "claude", settings: settings, mod: &mod})
	if err != nil || len(removed) != 1 || removed[0] != mod.target {
		t.Fatalf("uninstall's hook step = %q, %v; want the mod removed", removed, err)
	}
	if _, err := os.Lstat(filepath.Join(dotfiles, "skills", "tmt-allowance")); !os.IsNotExist(err) {
		t.Fatalf("the mod remains behind the link: %v", err)
	}
	if record, err := usage.ReadSetupRecord(root); err != nil || len(record.Hooks) != 0 {
		t.Fatalf("the record still names the provider: %+v, %v", record, err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the linked configuration directory was replaced: %v", err)
	}
}

// The upgrade's refresh plans the recorded hooks of every provider through
// a linked directory, as native refresh_one does (setup/refresh.rs :114,
// read_settings refuses only a settings FILE that is a link). Go skipped
// Codex and Agy with settings_unavailable, "Could not verify the unlinked
// recorded provider settings path."; this state was the row "parent link"
// of TestRecordedIntegrationPreflightRefusesUnapprovedSettings.
func TestRecordedIntegrationIsPlannedThroughALinkedDirectoryForEveryProviderAsNative(t *testing.T) {
	for driver, name := range map[string]string{"codex": "hooks.json", "agy": "hooks.json", "claude": "settings.json"} {
		t.Run(driver, func(t *testing.T) {
			world := integrationPlanFixture(t)
			root := home.Root{Dir: filepath.Join(world, "state")}
			entry := usage.SetupHookConsent{
				Driver: driver, Settings: filepath.Join(world, "provider", name),
				Launcher: filepath.Join(world, "launcher", "tmt"),
			}
			before, _, err := planSetupDocument(nil, entry.Driver, entry.Launcher, false, false)
			if err != nil {
				t.Fatal(err)
			}
			real := filepath.Join(world, "dotfiles", name)
			writeIntegrationFixture(t, real, before)
			if err := os.Symlink(filepath.Dir(real), filepath.Dir(entry.Settings)); err != nil {
				t.Fatal(err)
			}
			record := writeIntegrationRecord(t, root, entry)
			plans, err := PlanRecordedIntegrations(root)
			if err != nil || len(plans) != 1 || plans[0].refusal != nil || plans[0].file == nil {
				t.Fatalf("plans = %+v, %v; want the entry planned", plans, err)
			}
			if plans[0].file.plannedDir == nil {
				t.Fatal("the plan did not pin the directory it resolved")
			}
			assertIntegrationFixture(t, real, before)
			assertIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), record)
		})
	}
}
