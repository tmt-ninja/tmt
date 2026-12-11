package install

import (
	"bytes"
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type hookStepKind uint8

const (
	hookStepRemove hookStepKind = iota
	hookStepForget
	hookStepKeep
)

// hookStep is native setup::removal::HookStep.
type hookStep struct {
	kind     hookStepKind
	driver   string
	settings string
	reason   string
	file     setupFilePlan
	mod      *providerMod
}

// planHookRemoval is native plan_hook_removal: read-only. It fails on an
// unreadable record; a settings file that cannot be planned is kept.
func planHookRemoval(root home.Root, userHome string) ([]hookStep, error) {
	record, err := usage.ReadSetupRecord(root)
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	providers, _ := providerGuidanceTargets(userHome, cwd, invoke.Getenv)
	var steps []hookStep
	for _, c := range hookRemovalCandidates(record.Hooks, providers) {
		recorded := c.recorded
		keep := func(reason string) {
			steps = append(steps, hookStep{kind: hookStepKeep, driver: c.driver, settings: c.settings, reason: reason})
		}
		index := slices.IndexFunc(providers, func(p guidanceProvider) bool { return p.agent == c.driver && p.settings != "" })
		if index < 0 {
			keep("its driver is not known to this TMT")
			continue
		}
		provider := providers[index]
		provider.settings = c.settings
		file, err := prepareSetupFile(provider, "/", true, true, nil)
		switch {
		case errors.Is(err, editedSetupHook):
			keep("a TMT hook in it was edited")
			continue
		case err != nil:
			keep(err.Error())
			continue
		}
		step := hookStep{driver: c.driver, settings: c.settings, file: file}
		if c.driver == "claude" {
			if mod, err := claudeAllowanceMod(provider); err == nil {
				if state, err := mod.state(); err == nil && (state == modCurrent || state == modStale) {
					step.mod = &mod
				}
			}
		}
		switch {
		case !bytes.Equal(file.before, file.after):
			step.kind = hookStepRemove
		case recorded:
			step.kind = hookStepForget
		default:
			continue
		}
		steps = append(steps, step)
	}
	return steps, nil
}

type hookRemovalCandidate struct {
	driver, settings string
	recorded         bool
}

// hookRemovalCandidates is native plan_hook_removal's candidate list
// (setup/removal.rs :44-57): every recorded entry and every provider's
// settings file as (driver, settings path), sorted and deduplicated, the
// paths ordered and compared by components; the first of equals stays, so
// a recorded spelling wins over the provider's own.
func hookRemovalCandidates(recorded []usage.SetupHookConsent, providers []guidanceProvider) []hookRemovalCandidate {
	var candidates []hookRemovalCandidate
	for _, hook := range recorded {
		candidates = append(candidates, hookRemovalCandidate{driver: hook.Driver, settings: hook.Settings})
	}
	for _, provider := range providers {
		if provider.settings != "" {
			candidates = append(candidates, hookRemovalCandidate{driver: provider.agent, settings: provider.settings})
		}
	}
	order := func(a, b hookRemovalCandidate) int {
		return cmp.Or(cmp.Compare(a.driver, b.driver), core.ComparePaths(a.settings, b.settings))
	}
	slices.SortStableFunc(candidates, order)
	candidates = slices.CompactFunc(candidates, func(a, b hookRemovalCandidate) bool { return order(a, b) == 0 })
	for i, c := range candidates {
		candidates[i].recorded = slices.ContainsFunc(recorded, func(hook usage.SetupHookConsent) bool {
			return hook.For(c.driver, c.settings)
		})
	}
	return candidates
}

// settingsBackups is the native plan's backups(): settings backups beside
// each planned settings file and in its private backup directory, as they
// are on disk now.
func settingsBackups(steps []hookStep) []string {
	var directories []string
	for _, step := range steps {
		directories = append(directories, filepath.Dir(step.settings))
	}
	for _, directory := range slices.Clone(directories) {
		private := filepath.Join(directory, setupBackupDirectory)
		if info, err := os.Lstat(private); err == nil && info.IsDir() {
			directories = append(directories, private)
		}
	}
	slices.Sort(directories)
	directories = slices.Compact(directories)
	var backups []string
	for _, directory := range directories {
		entries, err := os.ReadDir(directory)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if name := entry.Name(); strings.HasPrefix(name, "settings.tmt-backup-") && strings.HasSuffix(name, ".json") {
				backups = append(backups, filepath.Join(directory, name))
			}
		}
	}
	slices.Sort(backups)
	return backups
}

// removeHooks is native remove_hooks for one step, returning the removed
// paths: the settings file (when changed) and then the managed mod.
func removeHooks(root home.Root, step hookStep) ([]string, error) {
	if step.kind == hookStepKeep {
		return nil, nil
	}
	var removed []string
	removeMod := func() error {
		if step.mod == nil {
			return nil
		}
		if err := step.mod.removeClaudeSetup(); err != nil {
			return err
		}
		removed = append(removed, step.mod.target)
		return nil
	}
	if step.kind == hookStepRemove {
		if err := removeMod(); err != nil {
			return removed, err
		}
		info, err := os.Lstat(step.settings)
		linked := err == nil && info.Mode()&fs.ModeSymlink != 0
		if string(step.file.after) == "{}" && !linked {
			if step.file.confirm() != nil {
				return removed, errors.New("Provider settings changed after planning; run uninstall again.")
			}
			if err := os.Remove(step.settings); err != nil {
				return removed, err
			}
		} else if _, err := step.file.apply(); err != nil {
			return removed, err
		}
		removed = append([]string{step.settings}, removed...)
	} else if err := removeMod(); err != nil {
		return removed, err
	}
	err := updateSetupRecord(root, func(record *usage.SetupRecord) {
		rememberSetupHook(record, usage.SetupHookConsent{Driver: step.driver, Settings: step.settings}, true)
	})
	if err != nil {
		return removed, err
	}
	return removed, removeSetupLock(step.settings)
}

// removeSetupLock is native setup/publication.rs remove_lock (:213-224): the
// lock beside settings is unlinked while it is held, so it never disappears
// under a publication that is still running.
func removeSetupLock(settings string) error {
	directory, err := os.Open(filepath.Dir(settings))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer directory.Close()
	lock, err := sys.OpenEntryNoFollow(directory, ".tmt-setup.lock", os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	if info, err := lock.Stat(); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New("Publication lock is not a regular file.")
	}
	if err := takePublicationLock(lock); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(directory.Name(), ".tmt-setup.lock")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// removeSetupRecord deletes setup's record and its lock once every hook is
// gone, as native remove() does after the products.
func removeSetupRecord(root home.Root) error {
	for _, name := range []string{setupRecordName, "setup-record.lock"} {
		if err := os.Remove(filepath.Join(root.Dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
