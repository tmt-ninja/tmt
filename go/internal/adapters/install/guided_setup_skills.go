package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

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

func planGuidedCoreSkills(global string, providers []guidanceProvider, detections []GuidedSetupProvider) ([]GuidedCoreSkill, error) {
	resolved, err := resolveExistingAncestors(global)
	if err != nil {
		return nil, err
	}
	source, err := skills.BundledSourceRoot(home.Root{Dir: resolved})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	names := skills.Names()
	var plan []GuidedCoreSkill
	for i, detection := range detections {
		if detection.State != GuidedSetupProviderPresent && detection.State != GuidedSetupProviderConfigOnly {
			continue
		}
		directory := providers[i].directory
		if seen[directory] {
			continue
		}
		seen[directory] = true
		for _, name := range names {
			path := filepath.Join(directory, name)
			state, prior, err := inspectGuidedCoreSkill(path, filepath.Join(source, name))
			if err != nil {
				return nil, err
			}
			plan = append(plan, GuidedCoreSkill{Provider: detection.Provider, Name: name, Path: path, State: state, PriorSource: prior})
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
