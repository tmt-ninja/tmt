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

// InspectLocalDrift is native skill_installation/drift.rs
// inspect_local_drift: a read-only scan of the fixed provider skill
// directories, never of installation intents or executable search paths.
// It reports, once each and in provider order, every existing bundled skill
// target that is not a managed link to this bundle's source, every existing
// legacy target, and then every existing extension-owned skill target that
// is not linked to its owner's recorded source. Nothing is written.
func InspectLocalDrift(root home.Root, userHome, cwd string, getenv func(string) string) ([]string, error) {
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return nil, err
	}
	resolvedRoot := home.Root{Dir: global}
	source, err := skills.BundledSourceRoot(resolvedRoot)
	if err != nil {
		return nil, err
	}
	providers, _ := providerGuidanceTargets(userHome, cwd, getenv)
	seen := make(map[string]bool)
	var drift []string
	var directories []string
	for _, provider := range providers {
		directory := provider.directory
		if !slices.Contains(directories, directory) {
			directories = append(directories, directory)
		}
		type candidate struct {
			path   string
			legacy bool
		}
		var candidates []candidate
		for _, name := range skills.Names() {
			candidates = append(candidates, candidate{path: filepath.Join(directory, name)})
		}
		for _, legacy := range provider.legacy {
			candidates = append(candidates, candidate{path: legacy, legacy: true})
		}
		for _, former := range provider.formerDirectories {
			// Native codex.rs legacy_skills: each former skills root's
			// tmux-team entry.
			candidates = append(candidates, candidate{path: filepath.Join(former, skills.FormerMain), legacy: true})
		}
		for _, item := range candidates {
			if seen[item.path] {
				continue
			}
			seen[item.path] = true
			exists, err := skillPathExists(item.path)
			if err != nil {
				return nil, err
			}
			if !exists {
				continue
			}
			if item.legacy || !managedBundledLink(resolvedRoot, item.path, filepath.Join(source, filepath.Base(item.path))) {
				drift = append(drift, item.path)
			}
		}
	}
	owned, err := ownedSkillDrift(global, directories)
	if err != nil {
		return nil, err
	}
	for _, path := range owned {
		if !seen[path] {
			seen[path] = true
			drift = append(drift, path)
		}
	}
	return drift, nil
}

// managedBundledLink is native skill_installation managed_link compared with
// the current bundle's source: the target is a link whose source is a Core
// skill generation (the refresh ownership rule) and is exactly expected.
func managedBundledLink(root home.Root, target, expected string) bool {
	info, err := os.Lstat(target)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	link, err := os.Readlink(target)
	if err != nil {
		return false
	}
	source := absoluteFrom(filepath.Dir(target), link)
	if resolved, err := filepath.EvalSymlinks(source); err == nil {
		source = resolved
	}
	return ownsExistingRefreshSource(root, source, filepath.Base(target)) && source == expected
}

// ownedSkillDrift is native owned.rs owned_drift: an unreadable owner
// registry reports nothing.
func ownedSkillDrift(global string, directories []string) ([]string, error) {
	owners, err := skills.ReadOwners(global)
	if err != nil {
		return nil, nil
	}
	var drift []string
	assets := filepath.Join(global, skillAssetDir)
	for _, name := range slices.Sorted(maps.Keys(owners)) {
		record := owners[name]
		expected := ownedSkillPath(assets, record.Owner, record.Digest, name)
		for _, directory := range directories {
			target := filepath.Join(directory, name)
			if slices.Contains(drift, target) {
				continue
			}
			if _, err := os.Lstat(target); errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return nil, err
			}
			// prior() (owned.rs :276-311): only a link whose store source
			// verifies for this owner, at the expected coordinate, is current.
			holder, _, err := ownedTargetHolder(assets, target, owners)
			if err != nil {
				return nil, err
			}
			link, err := os.Readlink(target)
			current := err == nil && holder == record.Owner
			if current {
				resolved, err := resolveExistingAncestors(absoluteFrom(directory, link))
				current = err == nil && resolved == expected
			}
			if !current {
				drift = append(drift, target)
			}
		}
	}
	return drift, nil
}
