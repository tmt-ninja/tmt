package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// A Claude configuration directory that is itself a link (a dotfiles-managed
// ~/.claude) is followed by Claude's setup and refresh routes, as native
// follows it (setup/publication.rs apply :139 create_dir_all(parent);
// setup/refresh.rs refresh_one :114 read_settings). Ben's decision of 12-08;
// before it this test held Go's refusal, "Refusing linked Claude setup
// path: <link>", under the name
// TestPlainClaudeSetupRefusesALinkedConfigurationDirectory.
//
// What is still refused is one of the three entries being a link itself: the
// settings file (native read_settings :102-112), and the backup directory
// and the lock, which Go refuses here and native refuses later.
func TestClaudeSetupFollowsALinkedConfigurationDirectoryAsNative(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(world, "dotfiles-claude"), filepath.Join(world, ".claude")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "settings.json"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(link, "settings.json")
	if err := confirmClaudeSetupPaths(settings); err != nil {
		t.Fatalf("linked configuration directory refused: %v", err)
	}
	if err := confirmClaudeSetupPaths(filepath.Join(real, "settings.json")); err != nil {
		t.Fatalf("real configuration directory refused: %v", err)
	}
	if body, err := readRecordedIntegrationSettings("claude", settings); err != nil || string(body) != "{}\n" {
		t.Fatalf("recorded Claude settings through the link = %q, %v", body, err)
	}

	// A provider that is not followed keeps the refusal, text unchanged.
	want := "Refusing linked Claude setup path: " + link
	if err := confirmUnlinkedSetupPaths(settings); err == nil || err.Error() != want {
		t.Fatalf("unfollowed provider under a linked directory = %v, want %q", err, want)
	}
	const unverified = "Could not verify the unlinked recorded provider settings path."
	if _, err := readRecordedIntegrationSettings("codex", settings); err == nil || err.Error() != unverified {
		t.Fatalf("recorded Codex settings through the link = %v, want %q", err, unverified)
	}

	// The leaves stay refused for Claude too.
	for _, leaf := range []string{setupBackupDirectory, ".tmt-setup.lock"} {
		outside := filepath.Join(world, "outside-"+leaf)
		if err := os.Mkdir(outside, 0700); err != nil {
			t.Fatal(err)
		}
		entry := filepath.Join(real, leaf)
		if err := os.Symlink(outside, entry); err != nil {
			t.Fatal(err)
		}
		want := "Refusing linked Claude setup path: " + filepath.Join(link, leaf)
		if err := confirmClaudeSetupPaths(settings); err == nil || err.Error() != want {
			t.Fatalf("linked %s = %v, want %q", leaf, err, want)
		}
		if err := os.Remove(entry); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(world, "shared-settings.json")
	if err := os.WriteFile(target, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(real, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(real, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if err := confirmClaudeSetupPaths(settings); err == nil || err.Error() != linkedSettingsRefusal(settings, target).Error() {
		t.Fatalf("linked settings file = %v", err)
	}
	if _, err := readRecordedIntegrationSettings("claude", settings); err == nil || err.Error() != unverified {
		t.Fatalf("recorded Claude settings that are a link = %v, want %q", err, unverified)
	}
	if body, err := os.ReadFile(target); err != nil || string(body) != "{}\n" {
		t.Fatalf("settings changed: %q, %v", body, err)
	}
}

// The upgrade refresh plans a recorded Claude entry whose configuration
// directory is a link, as native refresh_one does (setup/refresh.rs :114);
// a recorded settings FILE that is a link is skipped on both sides. Before
// Ben's decision of 12-08 the first state was skipped too
// (settings_unavailable, "Could not verify the unlinked recorded provider
// settings path."), which the Codex row "parent link" of
// TestRecordedIntegrationPreflightRefusesUnapprovedSettings still holds.
func TestRecordedClaudeIntegrationIsPlannedThroughALinkedDirectoryAsNative(t *testing.T) {
	for _, linked := range []string{"directory", "settings file"} {
		t.Run(linked, func(t *testing.T) {
			world := integrationPlanFixture(t)
			root := home.Root{Dir: filepath.Join(world, "state")}
			entry := usage.SetupHookConsent{
				Driver: "claude", Settings: filepath.Join(world, ".claude", "settings.json"),
				Launcher: filepath.Join(world, "launcher", "tmt"),
			}
			before, _, err := planSetupDocument(nil, entry.Driver, entry.Launcher, false, false)
			if err != nil {
				t.Fatal(err)
			}
			real := filepath.Join(world, "dotfiles-claude", "settings.json")
			writeIntegrationFixture(t, real, before)
			if linked == "directory" {
				if err := os.Symlink(filepath.Dir(real), filepath.Dir(entry.Settings)); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(filepath.Dir(entry.Settings), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, entry.Settings); err != nil {
					t.Fatal(err)
				}
			}
			record := writeIntegrationRecord(t, root, entry)
			plans, err := PlanRecordedIntegrations(root)
			if err != nil || len(plans) != 1 {
				t.Fatalf("plans = %+v, %v", plans, err)
			}
			if linked == "directory" {
				if plans[0].refusal != nil || plans[0].file == nil {
					t.Fatalf("a Claude entry under a linked directory was not planned: %+v", plans[0].refusal)
				}
			} else if plans[0].file != nil || plans[0].refusal == nil ||
				plans[0].refusal.Status != integrationSkipped || plans[0].refusal.Reason != "settings_unavailable" {
				t.Fatalf("a linked Claude settings file = %+v", plans[0].refusal)
			}
			assertIntegrationFixture(t, real, before)
			assertIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), record)
		})
	}
}

// Guided setup installs the Claude mod through a configuration directory
// that is a link, and leaves a mod path that is not TMT's as it is; both as
// native (setup/provider_mod.rs apply :251-272). Before Ben's decision of
// 12-08 the first state failed with "Refusing linked Claude setup path".
// Every path is handed in: the plan takes this home and this getenv.
func TestGuidedClaudeSetupFollowsALinkedDirectoryAsNative(t *testing.T) {
	for _, state := range []string{"absent", "foreign"} {
		t.Run(state, func(t *testing.T) {
			world := integrationPlanFixture(t)
			fakeHome, bin := filepath.Join(world, "home"), filepath.Join(world, "private-bin")
			root := home.Root{Dir: filepath.Join(fakeHome, "core")}
			paths := map[string]string{
				"HOME": fakeHome, "XDG_CONFIG_HOME": filepath.Join(fakeHome, "xdg"), "PATH": bin,
				"TMT_HOME": root.Dir, "TMT_GO_HOME": root.Dir,
			}
			getenv := func(key string) string { return paths[key] }
			for _, name := range []string{"tmt", flavor.Binary, "claude"} {
				writeIntegrationFixture(t, filepath.Join(bin, name), []byte("#!/bin/sh\n: > unexpected-exec\n"))
				if err := os.Chmod(filepath.Join(bin, name), 0700); err != nil {
					t.Fatal(err)
				}
			}
			dotfiles, link := filepath.Join(world, "dotfiles-claude"), filepath.Join(fakeHome, ".claude")
			if err := os.MkdirAll(dotfiles, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(fakeHome, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dotfiles, link); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(link, "skills", "tmt-allowance")
			foreign := filepath.Join(dotfiles, "skills", "tmt-allowance", "foreign.txt")
			wantStep, wantDone := GuidedAllowanceInstall, "Installed the claude mod"
			if state == "foreign" {
				writeIntegrationFixture(t, foreign, []byte("keep private fixture"))
				wantStep, wantDone = GuidedAllowanceBlocked, "Blocked the claude mod"
			}
			plan, err := PlanGuidedSetupHooks(root, fakeHome, world, []string{bin}, getenv, nil)
			if err != nil || plan.Allowance == nil || plan.Allowance.Step != wantStep || plan.Allowance.Path != target {
				t.Fatalf("guided plan allowance = %+v, %v; want %s at %s", plan.Allowance, err, wantStep, target)
			}
			done, _, err := plan.Allowance.apply()
			if err != nil || done != wantDone {
				t.Fatalf("guided allowance = %q, %v; want %q", done, err, wantDone)
			}
			marker := filepath.Join(dotfiles, "skills", "tmt-allowance", providerModMarker)
			if state == "foreign" {
				assertIntegrationFixture(t, foreign, []byte("keep private fixture"))
				if _, err := os.Lstat(marker); !os.IsNotExist(err) {
					t.Fatalf("a mod was written into a directory that is not TMT's: %v", err)
				}
			} else if _, err := os.Lstat(marker); err != nil {
				t.Fatalf("the mod was not installed through the link: %v", err)
			}
			if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("the linked configuration directory was replaced: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(world, "unexpected-exec")); !os.IsNotExist(err) {
				t.Fatalf("a fixture program ran: %v", err)
			}
		})
	}
}

// With usage off, a copy that was TMT's at planning and is something else
// at the apply is left untouched and reported removed, as native's apply
// does: `(ModStep::Remove, ModState::Absent | ModState::Foreign) =>
// Ok(ModOutcome::Removed)` (setup/provider_mod.rs :270). With usage on the
// same late state is blocked (:254-256). Nothing is written in either.
func TestClaudeModThatTurnedForeignAfterPlanningIsLeftAsNative(t *testing.T) {
	for _, row := range []struct {
		name   string
		usage  bool
		status string
	}{{"usage off", false, "removed"}, {"usage on", true, SetupModBlocked}} {
		t.Run(row.name, func(t *testing.T) {
			world := integrationPlanFixture(t)
			target := filepath.Join(world, ".claude", "skills", "tmt-allowance")
			foreign := filepath.Join(target, "foreign.txt")
			writeIntegrationFixture(t, foreign, []byte("keep private fixture"))
			mod := providerMod{target: target, strictTree: true}
			plan := SetupPlan{allowance: &mod, allowanceBefore: modStale, usageAfter: row.usage}
			change, err := plan.applyAllowance()
			if err != nil || change == nil || change.Status != row.status || change.Path != target || change.Note != "" {
				t.Fatalf("late foreign mod path = %+v, %v; want status %q", change, err, row.status)
			}
			assertIntegrationFixture(t, foreign, []byte("keep private fixture"))
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 1 {
				t.Fatalf("the directory that is not TMT's changed: %v, %v", entries, err)
			}
		})
	}
}
