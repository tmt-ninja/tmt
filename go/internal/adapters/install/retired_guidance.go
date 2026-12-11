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
	"github.com/tmt-ninja/tmt/go/internal/sys"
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

	result, err := settleFormerGuidance(state, directory, root, target, intent, observed, func() (bool, error) {
		priorSource, _ := resolveExistingAncestors(absoluteFrom(directoryPath, observed.prior))
		if priorSource == current {
			return false, nil
		}
		return publishGuide(directory, main, current, replaceGuideLeaf)
	})
	if err == nil && result.conflict == "" {
		report.Installed = append(report.Installed, GuidePublication{Skill: main, Target: target, Changed: result.changed})
	}
	return result.intent, result.conflict, err
}

type formerGuidanceSettlement struct {
	intent   []string
	conflict string
	changed  bool
}

// settleFormerGuidance protects the existing guidance until the successor
// intent and link are durable. Both install and refresh hold the skill lock.
func settleFormerGuidance(state, directory *os.Root, root home.Root, target string, intent []string,
	observed formerGuidanceObservation, publish func() (bool, error),
) (formerGuidanceSettlement, error) {
	result := formerGuidanceSettlement{intent: intent}
	retained := mergedGuideIntent(intent, []string{target})
	if err := writeGuideIntent(state, intent, retained); err != nil {
		return result, err
	}
	result.intent = retained
	changed, err := publish()
	if err != nil {
		return result, err
	}
	dir, err := directory.Open(".")
	if err != nil {
		return result, err
	}
	defer dir.Close()
	path := directory.Name()
	former := filepath.Join(filepath.Dir(target), skills.FormerMain)
	if err := confirmUnlinkedSetupRoot(directory, path); err != nil {
		result.conflict = former
		return result, nil
	}
	current, statErr := directory.Lstat(skills.FormerMain)
	seen, linkErr := directory.Readlink(skills.FormerMain)
	if statErr != nil || linkErr != nil || !os.SameFile(observed.info, current) || seen != observed.link ||
		!ownsGuidanceLink(root, path, observed.link, skills.FormerMain) {
		result.conflict = former
		return result, nil
	}
	if err := sys.UnlinkEntry(dir, skills.FormerMain, false); err != nil {
		return result, err
	}
	remainder := slices.DeleteFunc(slices.Clone(retained), func(target string) bool { return target == former })
	if err := writeGuideIntent(state, retained, remainder); err != nil {
		return result, err
	}
	result.intent, result.changed = remainder, changed
	return result, nil
}

type formerGuidanceObservation struct {
	link  string
	prior string
	info  fs.FileInfo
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
	return formerGuidanceObservation{link: link, prior: prior, info: info}, "", nil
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
