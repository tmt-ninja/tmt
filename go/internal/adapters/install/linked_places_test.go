package install

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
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

// The upgrade's offer of new scope plans, and then publishes, hooks and
// skills under a provider directory reached through a link, as native
// plans_with and apply do (setup_command/guided/upgrade.rs :23-124,
// :129-243, through plan_for and read_provider_settings, which ask nothing
// of what is above). Go reported such a provider needsApproval with the
// open's error ("too many levels of symbolic links").
func TestUpgradeOfferPlansAndPublishesThroughALinkedDirectoryAsNative(t *testing.T) {
	world := integrationPlanFixture(t)
	root := home.Root{Dir: filepath.Join(world, "state")}
	dotfiles, link := filepath.Join(world, "dotfiles-codex"), filepath.Join(world, ".codex")
	if err := os.MkdirAll(filepath.Join(dotfiles, "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dotfiles, link); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(world, "launcher", "tmt")
	provider := guidanceProvider{guidanceTarget: guidanceTarget{agent: "codex", directory: filepath.Join(link, "skills")},
		settings: filepath.Join(link, "hooks.json")}

	source, err := skills.BundledSourceRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	guides, err := readUpgradeSkillScope(provider.directory, source, nil)
	if err != nil || len(guides) != len(skills.Names()) {
		t.Fatalf("skill scope through the link = %+v, %v", guides, err)
	}
	for _, guide := range guides {
		if guide.Path != filepath.Join(provider.directory, guide.Name) {
			t.Fatalf("skill path %q is not spelled through the link", guide.Path)
		}
	}
	hooks, plan, err := readUpgradeHookScope(root, provider, launcher, nil)
	if err != nil || len(hooks) != 1 || plan == nil || hooks[0].Path != provider.settings {
		t.Fatalf("hook scope through the link = %+v, %v", hooks, err)
	}

	if err := publishMissingSetupGuidance(root, guides); err != nil {
		t.Fatalf("publishing the new skills through the link: %v", err)
	}
	for _, guide := range guides {
		if info, err := os.Lstat(filepath.Join(dotfiles, "skills", guide.Name)); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("skill %s was not linked behind the link: %v", guide.Name, err)
		}
	}
	if _, err := plan.Apply(); err != nil {
		t.Fatalf("publishing the new hooks through the link: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(dotfiles, "hooks.json")); err != nil || !strings.Contains(string(body), "__hook codex") {
		t.Fatalf("hooks behind the link = %q, %v", body, err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the linked provider directory was replaced: %v", err)
	}
}

// A provider directory that BECOMES a link between the offer and its
// publication stays refused, on the upgrade's new scope as on the other
// routes: the plan pins the directory it resolved. Go only; native
// publishes into whatever the path names then.
func TestUpgradeOfferRefusesADirectorySwappedAfterPlanning(t *testing.T) {
	world := integrationPlanFixture(t)
	root := home.Root{Dir: filepath.Join(world, "state")}
	config := filepath.Join(world, ".codex")
	if err := os.MkdirAll(filepath.Join(config, "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	provider := guidanceProvider{guidanceTarget: guidanceTarget{agent: "codex", directory: filepath.Join(config, "skills")},
		settings: filepath.Join(config, "hooks.json")}
	source, err := skills.BundledSourceRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	guides, err := readUpgradeSkillScope(provider.directory, source, nil)
	if err != nil || len(guides) == 0 {
		t.Fatalf("skill scope = %+v, %v", guides, err)
	}
	_, plan, err := readUpgradeHookScope(root, provider, filepath.Join(world, "launcher", "tmt"), nil)
	if err != nil || plan == nil {
		t.Fatalf("hook scope = %v", err)
	}
	outside := filepath.Join(world, "outside")
	if err := os.MkdirAll(filepath.Join(outside, "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(config, filepath.Join(world, "retained")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, config); err != nil {
		t.Fatal(err)
	}
	if err := publishMissingSetupGuidance(root, guides); err == nil {
		t.Fatal("skills were published into a directory swapped after planning")
	}
	if _, err := plan.Apply(); err == nil {
		t.Fatal("hooks were published into a directory swapped after planning")
	}
	if entries, err := os.ReadDir(filepath.Join(outside, "skills")); err != nil || len(entries) != 0 {
		t.Fatalf("the swapped-in skills directory was written: %v, %v", entries, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 {
		t.Fatalf("the swapped-in directory was written: %v, %v", entries, err)
	}
}

// The upgrade's skills refresh replaces a retired former-name link under a
// skills directory reached through a link, as native's retired::replace
// does (skill_installation/retired.rs :20-62, through files::resolved
// :46-66). In the merged build Go recorded a conflict there ("Recorded
// coordinates do not authorize following a linked directory") at every
// upgrade. The isolated build and the trial flavor keep their own stricter
// policy, which this decision does not touch.
func TestGuidanceRefreshReplacesTheFormerNameThroughALinkedDirectoryAsNative(t *testing.T) {
	world := integrationPlanFixture(t)
	root := home.Root{Dir: filepath.Join(world, ".config", "tmt")}
	dotfiles, link := filepath.Join(world, "dotfiles-claude"), filepath.Join(world, ".claude")
	real := filepath.Join(dotfiles, "skills")
	for _, dir := range []string{real, root.Dir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(dotfiles, link); err != nil {
		t.Fatal(err)
	}
	former := filepath.Join(link, "skills", skills.FormerMain)
	main := filepath.Join(link, "skills", skills.Names()[0])
	old := []byte("verified former guidance")
	source := filepath.Join(root.Dir, "skill-assets", fmt.Sprintf("%x", sha256.Sum256(old)), skills.FormerMain)
	writeIntegrationFixture(t, filepath.Join(source, "SKILL.md"), old)
	if err := os.Symlink(source, filepath.Join(real, skills.FormerMain)); err != nil {
		t.Fatal(err)
	}
	writeIntegrationFixture(t, filepath.Join(root.Dir, intentName), fmt.Appendf(nil, `{"version":1,"targets":[%q]}`, former))

	var report GuidanceRefresh
	err := refreshGuidance(root, &report)
	if !replacesOccupiedSkillTargets() {
		if err == nil || len(report.Conflicts) != 1 || report.Conflicts[0] != former {
			t.Fatalf("outside the merged build the former name under a linked directory = %+v, %v; want the conflict kept", report, err)
		}
		return
	}
	if err != nil || len(report.Conflicts) != 0 || len(report.Refreshed) != 1 || report.Refreshed[0].Target != main {
		t.Fatalf("refresh = %+v, %v; want %s refreshed and no conflict", report, err, main)
	}
	if _, err := os.Lstat(filepath.Join(real, skills.FormerMain)); !os.IsNotExist(err) {
		t.Fatalf("the former name remains behind the link: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(real, skills.Names()[0])); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the current skill was not linked behind the link: %v", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the linked provider directory was replaced: %v", err)
	}
}

// Agy's setup follows a hooks file that is a link. So does its refresh at an
// upgrade, if the target still has the recorded hooks: the link stays and the
// target gets the new ones. Anything else is left alone, and the message says why.
func TestAnUpgradeRefreshesAgyHooksThroughTheirLink(t *testing.T) {
	for _, state := range []string{"stale", "current", "retargeted", "foreign", "dangling", "codex"} {
		t.Run(state, func(t *testing.T) {
			world := integrationPlanFixture(t)
			root := home.Root{Dir: filepath.Join(world, "state")}
			entry := usage.SetupHookConsent{Driver: "agy", Settings: filepath.Join(world, "agy", "hooks.json"),
				Launcher: filepath.Join(world, "launcher", "tmt"), Usage: new(true)}
			if state == "codex" {
				entry.Driver = "codex"
			}
			current, _, err := planSetupDocument([]byte("{\"mine\":{\"keep\":1}}\n"), entry.Driver, entry.Launcher, false, false)
			if err != nil {
				t.Fatal(err)
			}
			before := current
			if state == "stale" || state == "retargeted" { // a hook of this build is missing
				var document map[string]map[string]any
				if err := json.Unmarshal(current, &document); err != nil {
					t.Fatal(err)
				}
				delete(document["tmt"], "Stop")
				if before, err = json.Marshal(document); err != nil {
					t.Fatal(err)
				}
				if current, _, err = planSetupDocument(before, entry.Driver, entry.Launcher, false, false); err != nil || bytes.Equal(before, current) {
					t.Fatal("the fixture is not stale", err)
				}
			}
			if state == "foreign" {
				before = []byte("{\"mine\":{\"keep\":1}}\n")
			}
			target, other := filepath.Join(world, "dotfiles", "agy.json"), filepath.Join(world, "dotfiles", "other.json")
			writeIntegrationFixture(t, target, before)
			writeIntegrationFixture(t, other, before)
			if err := os.Mkdir(filepath.Dir(entry.Settings), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, entry.Settings); err != nil {
				t.Fatal(err)
			}
			if state == "dangling" {
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
			}
			writeIntegrationRecord(t, root, entry)
			plans, err := PlanRecordedIntegrations(root)
			if err != nil || len(plans) != 1 {
				t.Fatal(plans, err)
			}
			if state == "retargeted" {
				if err := errors.Join(os.Remove(entry.Settings), os.Symlink(other, entry.Settings)); err != nil {
					t.Fatal(err)
				}
			}
			row := refreshRecordedIntegration(root, plans[0])
			want := map[string][2]string{
				"stale": {"updated", "refreshed"}, "current": {"unchanged", "current"},
				"retargeted": {"skipped", "publication_failed"}, "foreign": {"needsApproval", "unowned_settings"},
				"dangling": {"skipped", "settings_unavailable"}, "codex": {"skipped", "settings_unavailable"},
			}[state]
			if row.Status != want[0] || row.Reason != want[1] {
				t.Fatalf("refresh = %+v, want %v", row, want)
			}
			if want[0] == "skipped" && state != "retargeted" && !strings.Contains(row.Message, "is a symlink to "+target) {
				t.Fatalf("the message does not name the link: %s", row.Message)
			}
			assertIntegrationFixture(t, other, before)
			if state == "stale" {
				before = current
			}
			if state != "dangling" {
				assertIntegrationFixture(t, target, before)
			}
			link, err := os.Readlink(entry.Settings)
			if wantLink := map[bool]string{true: other, false: target}[state == "retargeted"]; err != nil || link != wantLink {
				t.Fatal("the link changed:", link, err)
			}
		})
	}
}
