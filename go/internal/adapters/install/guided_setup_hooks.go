package install

import (
	"errors"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type GuidedSetupHooks struct {
	Files     []SetupPlan
	PerLaunch []GuidedSetupLaunch
	Kept      []GuidedSetupKept
}

type GuidedSetupLaunch struct {
	Plan   SetupPlan
	Before *bool
}

type GuidedSetupKept struct {
	Path   string
	Reason string
}

// PlanGuidedSetupHooks freezes the native file-hook and per-launch choices
// from one provider and environment snapshot, without applying them.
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
	providers, _ := providerGuidanceTargets(userHome, cwd, getenv)
	detections := detectGuidedSetupProviders(providers, cwd, path)
	for i, detection := range detections {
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
	return result, nil
}
