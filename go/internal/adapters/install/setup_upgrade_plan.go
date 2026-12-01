package install

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// SetupUpgradeOffer contains only the scope of an optional provider integration.
type SetupUpgradeOffer struct {
	Provider, Status, Hint, Message string
	Skills                          []SetupUpgradeSkill
	Hooks                           []SetupUpgradeHook
}

type SetupUpgradeSkill struct {
	Name, Path string
}

type SetupUpgradeHook struct {
	Path, Launcher, After, Events string
	Before                        *string
	Usage                         bool
}

var occupiedUpgradeSkill = errors.New("An unrecorded provider skill target is occupied; review setup manually.")

// ReadSetupUpgradeOffers mirrors guided/upgrade.rs::plans_with for new scope.
// It uses filesystem-only detection and never invokes a provider or publishes.
func ReadSetupUpgradeOffers(root home.Root, prefix string) ([]SetupUpgradeOffer, error) {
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
	var offers []SetupUpgradeOffer
	for _, provider := range providers {
		offer := SetupUpgradeOffer{Provider: provider.agent, Hint: "tmt setup"}
		executable := findProviderCommand(cwd, path, provider.agent)
		switch {
		case executable != "" && !invoke.IsExecutable(executable):
			offer.Status, offer.Message = "skipped", "it is not executable"
			offers = append(offers, offer)
			continue
		case executable == "" && !setupProviderConfigExists(provider):
			continue
		}
		var err error
		if executable != "" && provider.settings != "" {
			offer.Hint += " " + provider.agent
			offer.Hooks, err = readUpgradeHookScope(provider, launcher, record.Hooks)
		}
		if err == nil {
			offer.Skills, err = readUpgradeSkillScope(provider.directory, source, registered)
		}
		if err != nil {
			offer.Status, offer.Message = "needsApproval", err.Error()
			offers = append(offers, offer)
			continue
		}
		offer.Skills = slices.DeleteFunc(offer.Skills, func(skill SetupUpgradeSkill) bool {
			duplicate := seen[skill.Path]
			seen[skill.Path] = true
			return duplicate
		})
		if len(offer.Skills) != 0 || len(offer.Hooks) != 0 {
			offer.Status = "pending"
			offers = append(offers, offer)
		}
	}
	return offers, nil
}

func setupProviderConfigExists(provider guidanceProvider) bool {
	return slices.ContainsFunc(provider.config, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.IsDir()
	})
}

func readUpgradeSkillScope(directory, source string, registered []string) ([]SetupUpgradeSkill, error) {
	root, err := openUnlinkedSetupRoot(directory)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if root != nil {
		defer root.Close()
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
		missing = append(missing, SetupUpgradeSkill{Name: name, Path: path})
	}
	return missing, nil
}

func readUpgradeHookScope(provider guidanceProvider, launcher string, recorded []usage.SetupHookConsent) ([]SetupUpgradeHook, error) {
	// Native Agy allows a linked hooks file. An automatic offer may inspect
	// linked hooks.json only, leaving other targets for explicit setup review.
	before, target, err := readSetupSettingsForTarget(provider, func(target string) error {
		if filepath.Base(target) != setupSettingsName(provider.agent) {
			return errors.New("The linked settings target is outside the upgrade preview scope; review setup manually.")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	saved := slices.IndexFunc(recorded, func(entry usage.SetupHookConsent) bool {
		return entry.Driver == provider.agent && entry.Settings == provider.settings
	})
	keep := saved >= 0 && recorded[saved].Usage == nil
	file, err := prepareSetupFileFrom(provider, launcher, false, keep, before, target)
	if err != nil {
		return nil, err
	}
	if saved >= 0 {
		return nil, nil
	}
	plan := SetupPlan{file: file, usageAfter: true, launcher: launcher}
	hook := SetupUpgradeHook{
		Path: provider.settings, Launcher: launcher, Usage: true,
		After: fmt.Sprintf("%x", sha256.Sum256(file.after)), Events: plan.Events(),
	}
	if file.before != nil {
		hook.Before = new(fmt.Sprintf("%x", sha256.Sum256(file.before)))
	}
	return []SetupUpgradeHook{hook}, nil
}
