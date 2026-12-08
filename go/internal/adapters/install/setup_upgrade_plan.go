package install

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// SetupUpgradeOffer contains only the scope of an optional provider integration.
type SetupUpgradeOffer struct {
	Provider, Status, Hint, Message string
	Skills                          []SetupUpgradeSkill
	Hooks                           []SetupUpgradeHook
}

type SetupUpgradeSkill struct {
	Name, Path string
	// plannedDir is the skills directory as the offer resolved it; see
	// setupFilePlan.plannedDir.
	plannedDir os.FileInfo
}

type SetupUpgradeHook struct {
	Path, Launcher, After, Events string
	Before                        *string
	Usage                         bool
}

// SetupUpgradePlan holds an independently observed provider scope and the
// exact local inputs to publish if its offer still matches approval.
type SetupUpgradePlan struct {
	Offer  SetupUpgradeOffer
	root   home.Root
	hook   *SetupPlan
	guides []SetupUpgradeSkill
}

var occupiedUpgradeSkill = errors.New("An unrecorded provider skill target is occupied; review setup manually.")

// ReadSetupUpgradeOffers mirrors guided/upgrade.rs::plans_with for new scope.
// It uses filesystem-only detection and never invokes a provider or publishes.
func ReadSetupUpgradeOffers(root home.Root, prefix string) ([]SetupUpgradeOffer, error) {
	plans, err := ReadSetupUpgradePlans(root, prefix)
	if err != nil {
		return nil, err
	}
	offers := make([]SetupUpgradeOffer, 0, len(plans))
	for _, plan := range plans {
		offers = append(offers, plan.Offer)
	}
	return offers, nil
}

// ReadSetupUpgradePlans freezes the whole inventory in native provider order.
// Each shared guide path is allocated at most once before any apply.
func ReadSetupUpgradePlans(root home.Root, prefix string) ([]SetupUpgradePlan, error) {
	userHome, err := invoke.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return nil, err
	}
	root.Dir = global
	record, err := usage.ReadSetupRecord(root)
	if err != nil {
		return nil, err
	}
	registered, err := readGuideIntentAt(global)
	if err != nil {
		return nil, err
	}
	source, err := skills.BundledSourceRoot(root)
	if err != nil {
		return nil, err
	}
	launcher := filepath.Join(prefix, "bin", flavor.Binary)
	providers, _ := providerGuidanceTargets(userHome, cwd, invoke.Getenv)
	path := filepath.SplitList(invoke.Getenv("PATH"))
	seen := make(map[string]bool)
	var plans []SetupUpgradePlan
	for _, provider := range providers {
		plan := SetupUpgradePlan{root: root, Offer: SetupUpgradeOffer{Provider: provider.agent, Hint: "tmt setup"}}
		offer := &plan.Offer
		executable := findProviderCommand(cwd, path, provider.agent)
		switch {
		case executable != "" && !invoke.IsExecutable(executable):
			offer.Status, offer.Message = "skipped", "it is not executable"
			plans = append(plans, plan)
			continue
		case executable == "" && !setupProviderConfigExists(provider):
			continue
		}
		// Native plans the skills first and stops on their I/O error
		// (guided.rs plan_for :122), then tells a settings or hook plan
		// error (upgrade.rs :76-78), and only then an occupied target
		// (:88-96).
		var hook *SetupPlan
		skills, err := readUpgradeSkillScope(provider.directory, source, registered)
		occupied := errors.Is(err, occupiedUpgradeSkill)
		if err != nil && !occupied {
			err = upgradeSkillScopeError(provider.directory, err)
		}
		// Then the owned-skill record (plan_for :126, plan_owned): its
		// result is no part of an upgrade offer, its error is.
		owned := false
		if err == nil || occupied {
			if ownedErr := upgradeOwnedScopeError(global, provider.directory); ownedErr != nil {
				err, owned = ownedErr, true
			}
		}
		if executable != "" && provider.settings != "" {
			offer.Hint += " " + provider.agent
			if err == nil || occupied && !owned {
				var hookErr error
				if offer.Hooks, hook, hookErr = readUpgradeHookScope(root, provider, launcher, record.Hooks); hookErr != nil {
					err = hookErr
				}
			}
		}
		offer.Skills = skills
		if err != nil {
			offer.Skills, offer.Hooks = nil, nil
			offer.Status, offer.Message = "needsApproval", err.Error()
			plans = append(plans, plan)
			continue
		}
		offer.Skills = slices.DeleteFunc(offer.Skills, func(skill SetupUpgradeSkill) bool {
			duplicate := seen[skill.Path]
			seen[skill.Path] = true
			return duplicate
		})
		if len(offer.Skills) != 0 || len(offer.Hooks) != 0 {
			offer.Status = "pending"
			plan.guides, plan.hook = slices.Clone(offer.Skills), hook
			plans = append(plans, plan)
		}
	}
	return plans, nil
}

func setupProviderConfigExists(provider guidanceProvider) bool {
	return slices.ContainsFunc(provider.config, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.IsDir()
	})
}

// upgradeSkillScopeError tells a skills plan failure as native does: the
// error of looking at a target without following it (setup_plan.rs
// core_state :115, files::exists), in std's text. A refusal only Go makes
// keeps its own text.
func upgradeSkillScopeError(directory string, refusal error) error {
	for _, name := range skills.Names() {
		if _, err := os.Lstat(filepath.Join(directory, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return errors.New(sys.IOErrorText(err))
		}
	}
	return refusal
}

// upgradeOwnedScopeError is the failure of native plan_owned
// (skill_installation/setup_plan.rs :194-213) for one provider root: the
// owner registry cannot be read, or the place of a recorded skill in the
// root cannot be looked at.
func upgradeOwnedScopeError(global, directory string) error {
	owners, err := skills.ReadOwners(global)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(owners)) {
		if _, err := os.Lstat(filepath.Join(directory, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return errors.New(sys.IOErrorText(err))
		}
	}
	return nil
}

func readUpgradeSkillScope(directory, source string, registered []string) ([]SetupUpgradeSkill, error) {
	// A link above the skills directory is followed, as native's plan does
	// (setup_command/guided/upgrade.rs plans_with :23-124). The directory
	// opened is pinned for the publication.
	root, err := os.OpenRoot(directory)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var planned os.FileInfo
	if root != nil {
		defer root.Close()
		if planned, err = root.Stat("."); err != nil {
			return nil, err
		}
	}
	var missing []SetupUpgradeSkill
	for _, name := range skills.Names() {
		path := filepath.Join(directory, name)
		if slices.Contains(registered, path) {
			continue
		}
		if root != nil {
			_, err := root.Lstat(name)
			switch {
			case err == nil:
				link, err := root.Readlink(name)
				if err == nil && link == filepath.Join(source, name) {
					continue
				}
				return nil, occupiedUpgradeSkill
			case !errors.Is(err, fs.ErrNotExist):
				return nil, err
			}
		}
		missing = append(missing, SetupUpgradeSkill{Name: name, Path: path, plannedDir: planned})
	}
	return missing, nil
}

func readUpgradeHookScope(root home.Root, provider guidanceProvider, launcher string, recorded []usage.SetupHookConsent) ([]SetupUpgradeHook, *SetupPlan, error) {
	// Native Agy allows a linked hooks file. An automatic offer may inspect
	// linked hooks.json only, leaving other targets for explicit setup review.
	before, target, err := readUpgradeSetupSettings(provider, func(target string) error {
		if filepath.Base(target) != setupSettingsName(provider.agent) {
			return errors.New("The linked settings target is outside the upgrade preview scope; review setup manually.")
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	saved := slices.IndexFunc(recorded, func(entry usage.SetupHookConsent) bool {
		return entry.Driver == provider.agent && entry.Settings == provider.settings
	})
	keep := saved >= 0 && recorded[saved].Usage == nil
	file, err := prepareSetupFileFrom(provider, launcher, false, keep, before, target)
	if err != nil {
		return nil, nil, err
	}
	if saved >= 0 {
		return nil, nil, nil
	}
	file.newScope = true
	file.pinSetupDirectory()
	plan := SetupPlan{root: root, file: file, usageAfter: true, launcher: launcher}
	hook := SetupUpgradeHook{
		Path: provider.settings, Launcher: launcher, Usage: true,
		After: fmt.Sprintf("%x", sha256.Sum256(file.after)), Events: plan.Events(),
	}
	if file.before != nil {
		hook.Before = new(fmt.Sprintf("%x", sha256.Sum256(file.before)))
	}
	return []SetupUpgradeHook{hook}, &plan, nil
}

// Apply publishes only the scope captured by ReadSetupUpgradePlans. The caller
// compares Offer against the exact selected row before calling it.
func (p SetupUpgradePlan) Apply(ctx context.Context) error {
	if flavor.Trial {
		return ErrTrialInstallation
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(p.guides) == 0 && p.hook == nil {
		return errors.New("Provider setup needs separate approval.")
	}

	var failures []string
	if len(p.guides) != 0 {
		if err := publishMissingSetupGuidance(p.root, p.guides); err != nil {
			failures = append(failures, "Core agent skills could not be set up: "+err.Error())
		}
	}
	if p.hook != nil {
		if _, err := p.hook.Apply(); err != nil {
			failures = append(failures, p.Offer.Provider+" hooks could not be set up: "+err.Error())
		}
	}
	if len(failures) != 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}
