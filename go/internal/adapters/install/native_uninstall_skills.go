package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// retiredBundleNames are native skill_catalog's HISTORICAL_BUNDLE_NAMES[2..]:
// targets under these names are preservation evidence, never removal
// authority.
var retiredBundleNames = []string{"tmt-office", "tmt-prop-create", "tmt-avatar-create"}

// skillsRemoval mirrors native skill_installation::SkillsRemoval.
type skillsRemoval struct {
	removed, kept []string
}

// skillUninstallRoots are every provider's skill root and the shared root,
// as native candidates() takes them from the driver registry.
func skillUninstallRoots(userHome, cwd string, getenv func(string) string) []string {
	providers, shared := providerGuidanceTargets(userHome, cwd, getenv)
	roots := []string{shared}
	for _, provider := range providers {
		roots = append(roots, provider.directory)
	}
	slices.Sort(roots)
	return slices.Compact(roots)
}

func skillPathPresent(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// retainedSkillTargets is native retained_targets.
func retainedSkillTargets(roots []string, global string, intent []string, owners map[string]skills.OwnerRecord) ([]string, error) {
	var targets []string
	for _, target := range intent {
		if slices.Contains(retiredBundleNames, filepath.Base(target)) {
			targets = append(targets, target)
		}
	}
	for _, root := range roots {
		for _, name := range retiredBundleNames {
			target := filepath.Join(root, name)
			present, err := skillPathPresent(target)
			if err != nil {
				return nil, err
			}
			if present {
				targets = append(targets, target)
			}
		}
	}
	for name, record := range owners {
		if slices.Contains(retiredBundleNames, name) || record.Owner == "office" {
			targets = append(targets, record.Targets...)
		}
	}
	slices.Sort(targets)
	return slices.Compact(targets), nil
}

// retainedSkillInstallation is native retained_installation: historical
// records or backing trees keep the store, granting no ownership.
func retainedSkillInstallation(global string, owners map[string]skills.OwnerRecord) (bool, error) {
	for name, record := range owners {
		if record.Owner == "office" || slices.Contains(retiredBundleNames, name) {
			return true, nil
		}
	}
	assets := filepath.Join(global, skillAssetDir)
	if present, err := skillPathPresent(assets); err != nil || !present {
		return false, err
	}
	if present, err := skillPathPresent(filepath.Join(assets, "owners", "office")); err != nil || present {
		return present, err
	}
	generations, err := os.ReadDir(assets)
	if err != nil {
		return false, err
	}
	for _, generation := range generations {
		if !generation.IsDir() {
			continue
		}
		for _, name := range retiredBundleNames {
			if present, err := skillPathPresent(filepath.Join(assets, generation.Name(), name)); err != nil || present {
				return present, err
			}
		}
	}
	return false, nil
}

// skillUninstallCandidates is native candidates(): every bundled name under
// every provider root, the shared root and each recorded target's parent.
func skillUninstallCandidates(roots, intent []string) []string {
	parents := slices.Clone(roots)
	for _, target := range intent {
		parents = append(parents, filepath.Dir(target))
	}
	var candidates []string
	for _, root := range parents {
		for _, name := range skills.Names() {
			candidates = append(candidates, filepath.Join(root, name))
		}
	}
	slices.Sort(candidates)
	return slices.Compact(candidates)
}

// managedSkillLink is native managed_link: a symlink whose resolved source
// carries the target's name and is owned by TMT's store, by the same proof
// install uses to retire former guidance.
func managedSkillLink(root home.Root, target string) bool {
	info, err := os.Lstat(target)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return false
	}
	link, err := os.Readlink(target)
	if err != nil {
		return false
	}
	return ownsGuidanceLink(root, filepath.Dir(target), link, filepath.Base(target))
}

type skillUninstallInputs struct {
	// store is the data root at its resolved path, as native resolves
	// global before it asks the store about a link's source.
	store  home.Root
	global string
	roots  []string
	intent []string
	owners map[string]skills.OwnerRecord
}

func readSkillUninstallInputs(root home.Root, userHome string) (skillUninstallInputs, bool, error) {
	global, err := filepath.EvalSymlinks(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return skillUninstallInputs{}, false, nil
	}
	if err != nil {
		return skillUninstallInputs{}, false, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return skillUninstallInputs{}, false, err
	}
	intent, err := readGuideIntentAt(global)
	if err != nil {
		return skillUninstallInputs{}, false, err
	}
	owners, err := skills.ReadOwners(global)
	if err != nil {
		return skillUninstallInputs{}, false, err
	}
	store := root
	store.Dir = global
	return skillUninstallInputs{store, global, skillUninstallRoots(userHome, cwd, invoke.Getenv), intent, owners}, true, nil
}

// planSkillsUninstall is native plan_uninstall: read-only.
func planSkillsUninstall(root home.Root, userHome string) (skillsRemoval, error) {
	var plan skillsRemoval
	in, ok, err := readSkillUninstallInputs(root, userHome)
	if err != nil || !ok {
		return plan, err
	}
	retained, err := retainedSkillTargets(in.roots, in.global, in.intent, in.owners)
	if err != nil {
		return plan, err
	}
	plan.kept = append(plan.kept, retained...)
	names := make([]string, 0, len(in.owners))
	for name := range in.owners {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for _, target := range in.owners[name].Targets {
			if !slices.Contains(retained, target) {
				plan.removed = append(plan.removed, target)
			}
		}
	}
	for _, target := range skillUninstallCandidates(in.roots, in.intent) {
		if managedSkillLink(in.store, target) {
			plan.removed = append(plan.removed, target)
		} else if present, err := skillPathPresent(target); err != nil {
			return plan, err
		} else if present && slices.Contains(in.intent, target) {
			plan.kept = append(plan.kept, target)
		}
	}
	return plan, nil
}

// uninstallSkills is native skill_installation::uninstall.
func uninstallSkills(root home.Root, userHome string) (skillsRemoval, error) {
	var removal skillsRemoval
	in, ok, err := readSkillUninstallInputs(root, userHome)
	if err != nil || !ok {
		return removal, err
	}
	retained, err := retainedSkillTargets(in.roots, in.global, in.intent, in.owners)
	if err != nil {
		return removal, err
	}
	removal.kept = append(removal.kept, retained...)
	byOwner := map[string][]string{}
	for name, record := range in.owners {
		if record.Owner != "office" && !slices.Contains(retiredBundleNames, name) {
			byOwner[record.Owner] = append(byOwner[record.Owner], name)
		}
	}
	owners := make([]string, 0, len(byOwner))
	for owner := range byOwner {
		owners = append(owners, owner)
	}
	slices.Sort(owners)
	for _, owner := range owners {
		selection := byOwner[owner]
		slices.Sort(selection)
		report, err := RemoveOwnedSkills(root, owner, &selection)
		if err != nil {
			return removal, err
		}
		removal.removed = append(removal.removed, report.Removed...)
		removal.kept = append(removal.kept, report.Kept...)
	}
	err = withSkillInstallLock(in.global, func(state *os.Root, _ *os.File) error {
		recorded, err := readGuideIntentAt(in.global)
		if err != nil {
			return err
		}
		for _, target := range skillUninstallCandidates(in.roots, recorded) {
			if managedSkillLink(in.store, target) {
				if err := os.Remove(target); err != nil {
					return err
				}
				removal.removed = append(removal.removed, target)
			} else if present, err := skillPathPresent(target); err != nil {
				return err
			} else if present && slices.Contains(recorded, target) {
				removal.kept = append(removal.kept, target)
			}
		}
		return nil
	})
	if err != nil {
		return removal, err
	}
	keepStore, err := retainedSkillInstallation(in.global, in.owners)
	if err != nil {
		return removal, err
	}
	if len(retained) != 0 || keepStore {
		// Removed current intents are forgotten; historical ones remain.
		return removal, withSkillInstallLock(in.global, func(state *os.Root, _ *os.File) error {
			recorded, err := readGuideIntentAt(in.global)
			if err != nil {
				return err
			}
			left := slices.DeleteFunc(slices.Clone(recorded), func(target string) bool {
				return slices.Contains(removal.removed, target)
			})
			return writeGuideIntent(state, recorded, left)
		})
	}
	// No retired installation remains; dispose of the owned store and records.
	for _, name := range []string{intentName, skills.OwnersFile, "skill-install.lock"} {
		if err := os.Remove(filepath.Join(in.global, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removal, err
		}
	}
	if err := os.RemoveAll(filepath.Join(in.global, skillAssetDir)); err != nil {
		return removal, err
	}
	return removal, nil
}
