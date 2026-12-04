package install

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
)

type GuidedSetupAgentReport struct {
	Done    []string
	Notes   []string
	Skipped []string
	Errors  []error
}

// ApplyAgents settles the agent part of a consented guided plan in native
// order. Each independent failure leaves earlier successful changes in place.
func (p GuidedSetupHooks) ApplyAgents() GuidedSetupAgentReport {
	var report GuidedSetupAgentReport
	add := func(done, failure string, err error) {
		if err != nil {
			report.Errors = append(report.Errors, fmt.Errorf("%s: %w", failure, err))
		} else {
			report.Done = append(report.Done, done)
		}
	}
	var core []GuidedCoreSkill
	for _, skill := range p.CoreSkills {
		if skill.State != GuidedCoreSkillCurrent {
			core = append(core, skill)
		}
	}
	if len(core) != 0 {
		linked, skipped, err := publishGuidedCoreSkills(p.root, core)
		add(fmt.Sprintf("Installed %d skill(s)", linked), "Core agent skills could not be set up", err)
		if err == nil {
			report.Skipped = skipped
		}
	}
	if len(p.OwnedSkills) != 0 {
		linked, err := publishGuidedOwnedSkills(p.root, p.OwnedSkills)
		add(fmt.Sprintf("Linked %d extension skill(s)", linked), "Recorded extension skill links could not be set up", err)
	}
	for _, hook := range p.Files {
		change := hook.Preview()
		if change.Changed {
			_, err := hook.Apply()
			add("Configured "+change.Provider+" hooks", change.Provider+" hooks could not be set up", err)
		}
	}
	for _, launch := range p.PerLaunch {
		change := launch.Plan.Preview()
		if change.Changed {
			_, err := launch.Plan.Apply()
			add("Configured "+change.Provider+" usage consent", change.Provider+" usage consent could not be saved", err)
		}
	}
	if p.Allowance != nil && p.Allowance.Step != GuidedAllowanceBlocked {
		done, note, err := p.Allowance.apply()
		add(done, "The claude mod could not be set up", err)
		if err == nil && note != "" {
			report.Notes = append(report.Notes, note)
		}
	}
	if err := p.AdoptCurrentHooks(); err != nil {
		report.Errors = append(report.Errors, err)
	}
	return report
}

// AdoptCurrentHooks only records file hooks whose settings are already exact.
func (p GuidedSetupHooks) AdoptCurrentHooks() error {
	for _, hook := range p.Files {
		change := hook.Preview()
		if change.Changed {
			continue
		}
		entry := usage.SetupHookConsent{Driver: change.Provider, Settings: change.SettingsPath,
			Launcher: change.Launcher, Usage: &change.Usage}
		if err := changeSetupRecord(p.root, func(record *usage.SetupRecord) error {
			if err := hook.file.confirm(); err != nil {
				return err
			}
			rememberSetupHook(record, entry, false)
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (a GuidedSetupAllowance) apply() (done, note string, err error) {
	mod := a.mod
	if !filepath.IsAbs(mod.target) || mod.target != a.Path {
		return "", "", errors.New("The approved Claude allowance target is invalid.")
	}
	mod.strictTree = true
	if err := requireUnlinkedSetupPath(mod.target); err != nil {
		return "", "", err
	}
	state, err := mod.state()
	if err != nil {
		return "", "", err
	}
	if a.Step == GuidedAllowanceRemove {
		if state == modCurrent || state == modStale {
			err = mod.removeClaudeSetup()
		}
		return "Removed the claude mod", "", err
	}
	switch state {
	case modForeign:
		return "Blocked the claude mod", "", nil
	case modCurrent:
		return "Installed the claude mod", a.ActivationNote(), nil
	default:
		parent, err := openOrCreateUnlinkedSetupRoot(filepath.Dir(filepath.Dir(mod.target)))
		if err != nil {
			return "", "", err
		}
		if err := parent.Close(); err != nil {
			return "", "", err
		}
		done = "Installed the claude mod"
		if state == modStale {
			done = "Refreshed the claude mod"
		}
		return done, a.ActivationNote(), mod.publish(state)
	}
}
