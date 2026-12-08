package install

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type GuidedCoreSkill struct {
	Provider    string
	Name        string
	Path        string
	State       GuidedCoreSkillState
	PriorSource string
}

type GuidedCoreSkillState string

const (
	GuidedCoreSkillMissing  GuidedCoreSkillState = "missing"
	GuidedCoreSkillCurrent  GuidedCoreSkillState = "current"
	GuidedCoreSkillForeign  GuidedCoreSkillState = "foreign"
	GuidedCoreSkillOccupied GuidedCoreSkillState = "occupied"
)

type GuidedOwnedSkill struct {
	Name string
	Path string
}

func planGuidedSetupSkills(global string, providers []guidanceProvider, detections []GuidedSetupProvider) (
	[]GuidedCoreSkill, []GuidedOwnedSkill, error,
) {
	resolved, err := resolveExistingAncestors(global)
	if err != nil {
		return nil, nil, err
	}
	source, err := skills.BundledSourceRoot(home.Root{Dir: resolved})
	if err != nil {
		return nil, nil, err
	}
	seen := make(map[string]bool)
	names := skills.Names()
	var core []GuidedCoreSkill
	var roots []string
	for i, detection := range detections {
		if detection.State != GuidedSetupProviderPresent && detection.State != GuidedSetupProviderConfigOnly {
			continue
		}
		directory := providers[i].directory
		if seen[directory] {
			continue
		}
		seen[directory] = true
		roots = append(roots, directory)
		for _, name := range names {
			path := filepath.Join(directory, name)
			state, prior, err := inspectGuidedCoreSkill(path, filepath.Join(source, name))
			if err != nil {
				return nil, nil, err
			}
			core = append(core, GuidedCoreSkill{Provider: detection.Provider, Name: name, Path: path, State: state, PriorSource: prior})
		}
	}
	owned, err := planGuidedOwnedSkills(resolved, roots)
	if err != nil {
		return nil, nil, err
	}
	return core, owned, nil
}

func planGuidedOwnedSkills(global string, roots []string) ([]GuidedOwnedSkill, error) {
	owners, err := skills.ReadOwners(global)
	if err != nil {
		return nil, err
	}
	var plan []GuidedOwnedSkill
	for _, name := range slices.Sorted(maps.Keys(owners)) {
		for _, root := range roots {
			path := filepath.Join(root, name)
			if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
				plan = append(plan, GuidedOwnedSkill{Name: name, Path: path})
			} else if err != nil {
				return nil, err
			}
		}
	}
	return plan, nil
}

func inspectGuidedCoreSkill(path, source string) (GuidedCoreSkillState, string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return GuidedCoreSkillMissing, "", nil
	}
	if err != nil {
		return "", "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return GuidedCoreSkillOccupied, "", nil
	}
	link, err := os.Readlink(path)
	if err != nil {
		return "", "", err
	}
	if link == source {
		return GuidedCoreSkillCurrent, "", nil
	}
	prior := absoluteFrom(filepath.Dir(path), link)
	if filepath.Base(prior) == filepath.Base(path) &&
		filepath.Base(filepath.Dir(filepath.Dir(prior))) == "skill-assets" {
		return GuidedCoreSkillForeign, prior, nil
	}
	return GuidedCoreSkillOccupied, "", nil
}

// publishGuidedCoreSkills receives only the changed catalog leaves from the
// approved guided plan. It shares the bundle, intent, and link publication.
func publishGuidedCoreSkills(root home.Root, planned []GuidedCoreSkill) (linked int, skipped []string, err error) {
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return 0, nil, err
	}
	assets, err := resolveExistingAncestors(filepath.Join(global, skillAssetDir))
	if err != nil {
		return 0, nil, err
	}
	type target struct{ path, actual, name string }
	var targets []target
	var paths []string
	names := skills.Names()
	for _, skill := range planned {
		if !slices.Contains(names, skill.Name) || !filepath.IsAbs(skill.Path) ||
			filepath.Base(skill.Path) != skill.Name || !utf8.ValidString(skill.Path) {
			return 0, nil, errors.New("Invalid planned core skill target.")
		}
		actual, err := checkedOwnedTarget(assets, skill.Path)
		if err != nil {
			return 0, nil, err
		}
		if err := rejectExecutableTarget(actual); err != nil {
			return 0, nil, err
		}
		targets = append(targets, target{path: skill.Path, actual: actual, name: skill.Name})
		paths = append(paths, skill.Path)
	}
	err = withSkillInstallLock(global, func(state *os.Root, dir *os.File) error {
		intent, err := readGuideIntent(dir)
		if err != nil {
			return err
		}
		generation, err := skills.Install(home.Root{Dir: global})
		if err != nil {
			return err
		}
		if err := rememberGuideIntent(state, intent, paths); err != nil {
			return err
		}
		for _, target := range targets {
			actual, err := checkedOwnedTarget(assets, target.path)
			if err != nil {
				return err
			}
			if actual != target.actual {
				return fmt.Errorf("Skill target changed before publication: %s", target.path)
			}
			if err := rejectExecutableTarget(actual); err != nil {
				return err
			}
			changed, err := publishGuidedSkillLink(actual, filepath.Join(generation, target.name), replaceGuideDirectory)
			if err != nil {
				return fmt.Errorf("Could not publish skill at %s: %w", target.path, skillCause(err))
			}
			if changed {
				linked++
			} else {
				skipped = append(skipped, target.path)
			}
		}
		return nil
	})
	return linked, skipped, err
}

func publishGuidedOwnedSkills(root home.Root, planned []GuidedOwnedSkill) (linked int, err error) {
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return 0, err
	}
	assets := filepath.Join(global, skillAssetDir)
	err = withSkillInstallLock(global, func(state *os.Root, _ *os.File) error {
		owners, err := skills.ReadOwners(global)
		if err != nil {
			return err
		}
		for _, skill := range planned {
			if !skills.ValidOwnedName(skill.Name) || !filepath.IsAbs(skill.Path) || filepath.Base(skill.Path) != skill.Name {
				// link_recorded's own sentence for a target that is not
				// the skill's name (owned.rs :977-979).
				return errors.New("Invalid skill owner registry; preserve it for inspection.")
			}
			owner, ok := owners[skill.Name]
			if !ok {
				continue
			}
			target, err := checkedOwnedTarget(assets, skill.Path)
			if err != nil {
				return err
			}
			source := ownedSkillPath(assets, owner.Owner, owner.Digest, skill.Name)
			current, err := currentOwnedSkillSource(source, skill.Name, owner.Digest)
			if err != nil {
				return err
			}
			if !current {
				// link_recorded (:984-987): a source that does not verify
				// is an unmanaged path; an absent one is read_tree's
				// system error.
				if _, err := os.Lstat(source); err != nil {
					return errors.New(sys.IOErrorText(err))
				}
				return fmt.Errorf("Refusing unmanaged skill path: %s.", source)
			}
			exists, err := skillPathExists(target)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			_, err = publishGuidedSkillLink(target, source, linkAbsentGuide)
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			if err != nil {
				return fmt.Errorf("Could not publish skill at %s: %w", skill.Path, skillCause(err))
			}
			owner.Targets = append(owner.Targets, skill.Path)
			owners[skill.Name] = owner
			linked++
		}
		if linked != 0 {
			return writeSkillOwners(state, global, owners)
		}
		return nil
	})
	return linked, err
}

func publishGuidedSkillLink(target, source string, mode guidePublishMode) (bool, error) {
	parent, err := openOrCreateUnlinkedSetupRoot(filepath.Dir(target))
	if err != nil {
		return false, err
	}
	defer parent.Close()
	return publishGuide(parent, filepath.Base(target), source, mode)
}
