package install

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// RefreshedGuidance reports an existing skill publication.
type RefreshedGuidance struct {
	Target  string `json:"target"`
	Changed bool   `json:"changed"`
}

type GuidanceRefresh struct {
	Refreshed []RefreshedGuidance `json:"refreshed"`
	Skipped   []string            `json:"skipped"`
	Conflicts []string            `json:"conflicts"`
}

// RefreshGuidance follows skill_installation/refresh.rs over recorded
// targets. In managed mode the active binary is held through publication.
func RefreshGuidance(root home.Root, executable string, managed bool) (GuidanceRefresh, error) {
	report := GuidanceRefresh{Refreshed: []RefreshedGuidance{}, Skipped: []string{}, Conflicts: []string{}}
	refresh := func() error {
		if err := refreshGuidance(root, &report); err != nil {
			return fmt.Errorf("Skill refresh failed: %w", skillCause(err))
		}
		return nil
	}
	var err error
	if managed {
		err = withActiveNativeRelease(executable, refresh)
	} else {
		err = refresh()
	}
	return report, err
}

func withActiveNativeRelease(executable string, refresh func() error) error {
	observed, err := ReadNativeInstallation(executable)
	if err != nil {
		return err
	}
	directory, err := sys.OpenReadOnlyNoFollow(observed.root)
	if err != nil {
		return err
	}
	defer directory.Close()
	lock, err := openNativeInstallLock(directory)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := confirmNativeCurrent(observed); err != nil {
		return err
	}
	return refresh()
}

func refreshGuidance(root home.Root, report *GuidanceRefresh) error {
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return err
	}
	dir, err := sys.OpenReadOnlyNoFollow(global)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	intent, err := readGuideIntent(dir)
	if err = errors.Join(err, dir.Close()); err != nil || len(intent) == 0 {
		return err
	}
	root.Dir = global
	return withSkillInstallLock(global, func(state *os.Root, dir *os.File) error {
		intent, err := readGuideIntent(dir)
		if err != nil {
			return err
		}
		return refreshRecordedGuidance(state, root, intent, report)
	})
}

func refreshRecordedGuidance(state *os.Root, root home.Root, intent []string, report *GuidanceRefresh) error {
	owners, err := skills.ReadOwners(root.Dir)
	if err != nil {
		return err
	}
	names := skills.Names()
	var generation string
	var entries []string
	for _, target := range intent {
		switch filepath.Base(target) {
		case "tmt-office", "tmt-prop-create", "tmt-avatar-create":
			report.Skipped = append(report.Skipped, target)
			continue
		}
		if replacesOccupiedSkillTargets() {
			// Native refresh.rs: a second recorded spelling of one entry is dropped.
			parent, err := resolveExistingAncestors(filepath.Dir(target))
			if err != nil {
				return err
			}
			entry := filepath.Join(parent, filepath.Base(target))
			if slices.Contains(entries, entry) {
				continue
			}
			entries = append(entries, entry)
		}
		if _, held := owners[filepath.Base(target)]; held {
			report.Skipped = append(report.Skipped, target)
			continue
		}
		if filepath.Base(target) == skills.FormerMain {
			intent, err = refreshRecordedFormerGuidance(state, root, target, intent, &generation, report)
			if err != nil {
				return err
			}
			continue
		}
		if err := refreshRecordedGuidanceTarget(root, target, names, &generation, report); err != nil {
			return err
		}
	}
	if len(report.Conflicts) != 0 {
		return errors.New("Unmanaged or modified skill targets were preserved; inspect the conflicts before reinstalling.")
	}
	return nil
}

func openRecordedGuidanceParent(target string, report *GuidanceRefresh) (*os.Root, error) {
	parent := filepath.Dir(target)
	// Recorded coordinates do not authorize following a linked directory.
	if err := requireUnlinkedSetupPath(parent); err != nil || target != filepath.Clean(target) {
		report.Conflicts = append(report.Conflicts, target)
		return nil, nil
	}
	dir, err := openUnlinkedSetupRoot(parent)
	if errors.Is(err, fs.ErrNotExist) {
		report.Skipped = append(report.Skipped, target)
		return nil, nil
	}
	return dir, err
}

// openFormerGuidanceParent opens the directory of a recorded former-name
// link and returns the path it was opened by. In the merged build a link
// above it is followed, as native's retired::replace follows it
// (skill_installation/retired.rs :20-62, files.rs resolved :46-66): the
// directory is opened by its resolved path, which holds no link, so every
// later check against that path still pins the directory that was opened.
// The recorded spelling stays the name in reports and in the registry, as
// native's. The isolated build and the trial flavor keep their own policy.
func openFormerGuidanceParent(former string, report *GuidanceRefresh) (*os.Root, string, error) {
	parent := filepath.Dir(former)
	if !replacesOccupiedSkillTargets() {
		dir, err := openRecordedGuidanceParent(former, report)
		return dir, parent, err
	}
	if former != filepath.Clean(former) {
		report.Conflicts = append(report.Conflicts, former)
		return nil, "", nil
	}
	real, err := resolveExistingAncestors(parent)
	if err != nil {
		return nil, "", err
	}
	dir, err := openUnlinkedSetupRoot(real)
	if errors.Is(err, fs.ErrNotExist) {
		report.Skipped = append(report.Skipped, former)
		return nil, "", nil
	}
	return dir, real, err
}

// republishRecordedGuidanceTarget is native refresh.rs for one recorded
// target in the merged build: an absent entry is skipped, a name outside the
// current bundle is a conflict, and anything else at a bundled name is
// published over by the writer install uses (files.rs replace_link).
func republishRecordedGuidanceTarget(root home.Root, target string, names []string, generation *string, report *GuidanceRefresh) error {
	name := filepath.Base(target)
	if _, err := os.Lstat(target); errors.Is(err, fs.ErrNotExist) {
		report.Skipped = append(report.Skipped, target)
		return nil
	} else if err != nil {
		return err
	}
	parent, err := resolveExistingAncestors(filepath.Dir(target))
	if err != nil {
		return err
	}
	source, err := resolveExistingAncestors(filepath.Join(root.Dir, "skill-assets"))
	if err != nil {
		return err
	}
	if entry := filepath.Join(parent, name); containsPath(entry, source) || containsPath(source, entry) {
		return fmt.Errorf("Skill target overlaps bundled source: %s", target)
	}
	if !slices.Contains(names, name) {
		report.Conflicts = append(report.Conflicts, target)
		return nil
	}
	if *generation == "" {
		*generation, err = skills.Install(root)
		if err != nil {
			return err
		}
	}
	dir, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	changed, err := publishGuide(dir, name, filepath.Join(*generation, name), replaceGuideDirectory)
	if err != nil {
		return fmt.Errorf("Could not publish skill at %s: %w", target, skillCause(err))
	}
	report.Refreshed = append(report.Refreshed, RefreshedGuidance{Target: target, Changed: changed})
	return nil
}

func refreshRecordedGuidanceTarget(root home.Root, target string, names []string, generation *string, report *GuidanceRefresh) error {
	if replacesOccupiedSkillTargets() {
		return republishRecordedGuidanceTarget(root, target, names, generation, report)
	}
	parent, name := filepath.Dir(target), filepath.Base(target)
	dir, err := openRecordedGuidanceParent(target, report)
	if err != nil || dir == nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		report.Skipped = append(report.Skipped, target)
		return nil
	}
	if err != nil {
		return err
	}

	// The sole allowed link is the installed pointer to a surviving, unedited
	// Core generation. No refresh follows a foreign leaf or replaces a directory.
	link, linkErr := dir.Readlink(name)
	if !slices.Contains(names, name) || info.Mode()&os.ModeSymlink == 0 || !sys.FileOwnedByEffectiveUser(info) ||
		linkErr != nil || !filepath.IsAbs(link) || link != filepath.Clean(link) ||
		!ownsExistingRefreshSource(root, link, name) {
		report.Conflicts = append(report.Conflicts, target)
		return nil
	}
	if *generation == "" {
		*generation, err = skills.Install(root)
		if err != nil {
			return err
		}
	}
	changed, err := refreshGuidanceLink(dir, parent, name, link, filepath.Join(*generation, name), info)
	if err != nil {
		return fmt.Errorf("Could not publish skill at %s: %w", target, skillCause(err))
	}
	report.Refreshed = append(report.Refreshed, RefreshedGuidance{Target: target, Changed: changed})
	return nil
}

func refreshRecordedFormerGuidance(state *os.Root, root home.Root, former string, intent []string,
	generation *string, report *GuidanceRefresh,
) ([]string, error) {
	dir, real, err := openFormerGuidanceParent(former, report)
	if err != nil || dir == nil {
		return intent, err
	}
	defer dir.Close()
	if _, err := dir.Lstat(skills.FormerMain); errors.Is(err, fs.ErrNotExist) {
		report.Skipped = append(report.Skipped, former)
		return intent, nil
	} else if err != nil {
		return intent, err
	}
	if *generation == "" {
		*generation, err = skills.Install(root)
		if err != nil {
			return intent, err
		}
	}
	parent := filepath.Dir(former)
	main := skills.Names()[0]
	assetRoot := filepath.Dir(*generation)
	observed, conflict, err := observeFormerGuidance(dir, root, parent, assetRoot, main)
	if err != nil {
		return intent, err
	}
	if conflict != "" {
		report.Conflicts = append(report.Conflicts, conflict)
		return intent, nil
	}
	if observed.link == "" {
		report.Skipped = append(report.Skipped, former)
		return intent, nil
	}
	var priorInfo fs.FileInfo
	if observed.prior != "" {
		priorInfo, err = dir.Lstat(main)
		if err != nil {
			return intent, err
		}
	}
	target, source := filepath.Join(parent, main), filepath.Join(*generation, main)
	result, err := settleFormerGuidance(state, dir, root, target, intent, observed, func() (bool, error) {
		if err := confirmUnlinkedSetupRoot(dir, real); err != nil {
			return false, err
		}
		if priorInfo == nil {
			err := dir.Symlink(source, main)
			return err == nil, err
		}
		priorSource, _ := resolveExistingAncestors(absoluteFrom(real, observed.prior))
		if priorSource == source {
			current, err := dir.Lstat(main)
			link, readErr := dir.Readlink(main)
			if err != nil || readErr != nil || !os.SameFile(priorInfo, current) || link != observed.prior {
				return false, errors.New("skill target changed during refresh")
			}
			return false, nil
		}
		return refreshGuidanceLink(dir, real, main, observed.prior, source, priorInfo)
	})
	if err != nil {
		return result.intent, err
	}
	if result.conflict != "" {
		report.Conflicts = append(report.Conflicts, result.conflict)
	} else if !slices.ContainsFunc(report.Refreshed, func(item RefreshedGuidance) bool { return item.Target == target }) {
		report.Refreshed = append(report.Refreshed, RefreshedGuidance{Target: target, Changed: result.changed})
	}
	return result.intent, nil
}

func ownsExistingRefreshSource(root home.Root, path, name string) bool {
	if filepath.Base(path) != name || !skills.OwnsSource(root, path) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func refreshGuidanceLink(dir *os.Root, parent, name, link, source string, expected fs.FileInfo) (bool, error) {
	if link == source {
		return false, nil
	}
	stage := ".tmt-install-" + rand.Text()
	if err := dir.Symlink(source, stage); err != nil {
		return false, err
	}
	defer dir.Remove(stage)
	if err := confirmUnlinkedSetupRoot(dir, parent); err != nil {
		return false, err
	}
	current, err := dir.Lstat(name)
	if err != nil {
		return false, err
	}
	seen, err := dir.Readlink(name)
	if err != nil || !os.SameFile(expected, current) || link != seen {
		return false, errors.New("skill target changed during refresh")
	}
	err = dir.Rename(stage, name)
	return err == nil, err
}
