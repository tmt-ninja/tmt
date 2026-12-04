package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func retireFormerGuidance(state *os.Root, root home.Root, assetRoot, generation string, intent []string,
	selected []checkedGuidanceTarget, report *GuidanceReport,
) ([]string, error) {
	var directories []string
	for _, target := range intent {
		directories = append(directories, filepath.Dir(target))
	}
	for _, directory := range selected {
		directories = append(directories, directory.directory)
		directories = append(directories, directory.formerDirectories...)
	}
	slices.Sort(directories)
	main := skills.Names()[0]
	current := filepath.Join(generation, main)
	var conflicts []string
	for _, path := range slices.Compact(directories) {
		next, conflict, err := retireFormerEntry(state, root, path, assetRoot, current, main, intent, report)
		if err != nil {
			return intent, err
		}
		intent = next
		if conflict != "" {
			conflicts = append(conflicts, conflict)
		}
	}
	if len(conflicts) != 0 {
		return intent, fmt.Errorf("Unmanaged or modified former skill targets were preserved: %s", strings.Join(conflicts, ", "))
	}
	return intent, nil
}

func retireFormerEntry(state *os.Root, root home.Root, path, assetRoot, current, main string, intent []string,
	report *GuidanceReport,
) ([]string, string, error) {
	former := filepath.Join(path, skills.FormerMain)
	info, err := os.Lstat(former)
	if errors.Is(err, fs.ErrNotExist) {
		return intent, "", nil
	}
	if err != nil {
		return intent, "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return intent, former, nil
	}
	directoryPath, err := resolveExistingAncestors(path)
	if err != nil {
		return intent, "", err
	}
	directory, err := os.OpenRoot(directoryPath)
	if err != nil {
		return intent, "", err
	}
	defer directory.Close()
	observed, conflict, err := observeFormerGuidance(directory, root, path, assetRoot, main)
	if err != nil || conflict != "" || observed.link == "" {
		return intent, conflict, err
	}
	target := filepath.Join(path, main)

	retained := mergedGuideIntent(intent, []string{target})
	if err := writeGuideIntent(state, intent, retained); err != nil {
		return intent, "", err
	}
	changed := false
	priorSource, _ := resolveExistingAncestors(absoluteFrom(directoryPath, observed.prior))
	if priorSource != current {
		changed, err = publishGuide(directory, main, current, replaceGuideLeaf)
		if err != nil {
			return retained, "", err
		}
	}
	if seen, err := directory.Readlink(skills.FormerMain); err != nil || seen != observed.link ||
		!ownsGuidanceLink(root, directoryPath, observed.link, skills.FormerMain) {
		return retained, former, nil
	}
	if err := directory.Remove(skills.FormerMain); err != nil {
		return retained, "", err
	}
	remainder := slices.DeleteFunc(slices.Clone(retained), func(target string) bool { return target == former })
	if err := writeGuideIntent(state, retained, remainder); err != nil {
		return retained, "", err
	}
	report.Installed = append(report.Installed, GuidePublication{Skill: main, Target: target, Changed: changed})
	return remainder, "", nil
}

type formerGuidanceObservation struct {
	link  string
	prior string
}

// observeFormerGuidance only classifies the former leaf and its replacement.
// Empty link and conflict with no error means the former leaf is missing.
func observeFormerGuidance(directory *os.Root, root home.Root, path, assetRoot, main string) (formerGuidanceObservation, string, error) {
	former := filepath.Join(path, skills.FormerMain)
	info, err := directory.Lstat(skills.FormerMain)
	if errors.Is(err, fs.ErrNotExist) {
		return formerGuidanceObservation{}, "", nil
	}
	if err != nil {
		return formerGuidanceObservation{}, "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return formerGuidanceObservation{}, former, nil
	}
	link, err := directory.Readlink(skills.FormerMain)
	if err != nil {
		return formerGuidanceObservation{}, "", err
	}
	directoryPath := directory.Name()
	if !ownsGuidanceLink(root, directoryPath, link, skills.FormerMain) {
		return formerGuidanceObservation{}, former, nil
	}
	target := filepath.Join(path, main)
	entry := filepath.Join(directoryPath, main)
	if containsPath(entry, assetRoot) || containsPath(assetRoot, entry) {
		return formerGuidanceObservation{}, "", fmt.Errorf("Skill target overlaps bundled source: %s", target)
	}
	prior, err := directory.Readlink(main)
	switch {
	case err == nil:
		if !ownsGuidanceLink(root, directoryPath, prior, main) {
			return formerGuidanceObservation{}, target, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		if _, statErr := directory.Lstat(main); statErr == nil {
			return formerGuidanceObservation{}, target, nil
		}
		return formerGuidanceObservation{}, "", err
	}
	return formerGuidanceObservation{link: link, prior: prior}, "", nil
}

func ownsGuidanceLink(root home.Root, directory, link, name string) bool {
	source, err := resolveExistingAncestors(absoluteFrom(directory, link))
	if err != nil || filepath.Base(source) != name {
		return false
	}
	if skills.OwnsSource(root, source) {
		return true
	}
	if filepath.Base(root.Dir) != "tmt" {
		return false
	}
	parent := filepath.Dir(root.Dir)
	formerHomes := []string{filepath.Join(parent, "tmux-team")}
	if filepath.Base(parent) == ".config" {
		formerHomes = append(formerHomes, filepath.Join(filepath.Dir(parent), ".tmux-team"))
	}
	for _, former := range formerHomes {
		if _, err := os.Lstat(former); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		store := filepath.Join(former, "skill-assets")
		suffix, err := filepath.Rel(store, source)
		if err == nil && containsPath(store, source) {
			return skills.OwnsSource(root, filepath.Join(root.Dir, "skill-assets", suffix))
		}
	}
	return false
}
