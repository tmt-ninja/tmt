package install

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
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
