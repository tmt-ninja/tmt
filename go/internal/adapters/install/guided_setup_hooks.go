package install

import (
	"errors"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type GuidedSetupHooks struct {
	root        home.Root
	Detections  []GuidedSetupProvider
	CoreSkills  []GuidedCoreSkill
	OwnedSkills []GuidedOwnedSkill
	Files       []SetupPlan
	PerLaunch   []GuidedSetupLaunch
	Kept        []GuidedSetupKept
	Allowance   *GuidedSetupAllowance
}

type GuidedSetupLaunch struct {
	Plan   SetupPlan
	Before *bool
}

type GuidedSetupKept struct {
	Path   string
	Reason string
}

type GuidedSetupAllowance struct {
	Path string
	Step GuidedAllowanceStep
	mod  providerMod
}

type GuidedAllowanceStep string

const (
	GuidedAllowanceInstall GuidedAllowanceStep = "install"
	GuidedAllowanceRefresh GuidedAllowanceStep = "refresh"
	GuidedAllowanceRemove  GuidedAllowanceStep = "remove"
	GuidedAllowanceBlocked GuidedAllowanceStep = "blocked"
)

// ActivationNote is shown for a mod scheduled for installation or refresh.
func (a GuidedSetupAllowance) ActivationNote() string {
	switch a.Step {
	case GuidedAllowanceInstall, GuidedAllowanceRefresh:
		return claudeAllowanceActivation
	default:
		return ""
	}
}

// PlanGuidedSetupHooks freezes the skill targets, file hooks, per-launch
// choices and Claude allowance step from one provider and environment snapshot.
func PlanGuidedSetupHooks(root home.Root, userHome, cwd string, path []string,
	getenv func(string) string, requested *bool) (GuidedSetupHooks, error) {
	var result GuidedSetupHooks
	launcher, err := findSetupLauncher(cwd, path)
	if err != nil {
		return result, err
	}
	record, err := usage.ReadSetupRecord(root)
	if err != nil {
		return result, err
	}
	sortSetupHooks(record.Hooks)
	sortSetupLaunchChoices(record.PerLaunch)
	result.root = root
	providers, _ := providerGuidanceTargets(userHome, cwd, getenv)
	result.Detections = detectGuidedSetupProviders(providers, cwd, path)
	result.CoreSkills, result.OwnedSkills, err = planGuidedSetupSkills(absoluteFrom(cwd, root.Dir), providers, result.Detections)
	if err != nil {
		return GuidedSetupHooks{}, err
	}
	for i, detection := range result.Detections {
		if detection.State != GuidedSetupProviderPresent {
			continue
		}
		provider := providers[i]
		if provider.agent == "pi" {
			plan, before := planPiSetup(root, record.PerLaunch, false, requested)
			result.PerLaunch = append(result.PerLaunch, GuidedSetupLaunch{Plan: plan, Before: before})
		} else if provider.settings != "" {
			plan, err := planFileSetupHooks(SetupPlan{root: root, launcher: launcher}, provider, record.Hooks, requested,
				func(target string) error {
					if filepath.Base(target) != setupSettingsName(provider.agent) {
						return errors.New("The linked settings target is outside the guided setup preview scope; review setup manually.")
					}
					return nil
				})
			if err != nil {
				result.Kept = append(result.Kept, GuidedSetupKept{Path: provider.settings, Reason: err.Error()})
				continue
			}
			result.Files = append(result.Files, plan)
		}
	}
	for _, plan := range result.Files {
		if plan.file.provider.agent == "claude" {
			result.Allowance, err = planGuidedClaudeAllowance(plan.file.provider, plan.usageAfter)
			if err != nil {
				return GuidedSetupHooks{}, err
			}
			break
		}
	}
	return result, nil
}

func planGuidedClaudeAllowance(provider guidanceProvider, wanted bool) (*GuidedSetupAllowance, error) {
	mod, err := claudeAllowanceMod(provider)
	if err != nil {
		return nil, err
	}
	state, err := mod.state()
	if err != nil {
		return nil, err
	}
	var step GuidedAllowanceStep
	switch {
	case wanted && state == modAbsent:
		step = GuidedAllowanceInstall
	case wanted && state == modStale:
		step = GuidedAllowanceRefresh
	case wanted && state == modForeign:
		step = GuidedAllowanceBlocked
	case !wanted && (state == modCurrent || state == modStale):
		step = GuidedAllowanceRemove
	default:
		return nil, nil
	}
	return &GuidedSetupAllowance{Path: mod.target, Step: step, mod: mod}, nil
}
