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
			return fmt.Errorf("Skill refresh failed: %w", err)
		}
		return nil
	}
	var err error
	if managed {
		err = withActiveGuidanceRelease(executable, refresh)
	} else {
		err = refresh()
	}
	return report, err
}

func withActiveGuidanceRelease(executable string, refresh func() error) error {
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
	return withSkillInstallLock(global, func(_ *os.Root, dir *os.File) error {
		intent, err := readGuideIntent(dir)
		if err != nil {
			return err
		}
		return refreshRecordedGuidance(root, intent, report)
	})
}

func refreshRecordedGuidance(root home.Root, intent []string, report *GuidanceRefresh) error {
	owners, err := skills.ReadOwners(root.Dir)
	if err != nil {
		return err
	}
	names := skills.Names()
	var generation string
	for _, target := range intent {
		switch filepath.Base(target) {
		case "tmt-office", "tmt-prop-create", "tmt-avatar-create":
			report.Skipped = append(report.Skipped, target)
			continue
		}
		if _, held := owners[filepath.Base(target)]; held {
			report.Skipped = append(report.Skipped, target)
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

func refreshRecordedGuidanceTarget(root home.Root, target string, names []string, generation *string, report *GuidanceRefresh) error {
	parent, name := filepath.Dir(target), filepath.Base(target)
	// Reuse setup's component-wise no-follow proof and pin the directory
	// before inspecting the leaf. Registry entries alone confer no authority.
	if err := requireUnlinkedSetupPath(parent); err != nil || target != filepath.Clean(target) {
		report.Conflicts = append(report.Conflicts, target)
		return nil
	}
	dir, err := openUnlinkedSetupRoot(parent)
	if errors.Is(err, fs.ErrNotExist) {
		report.Skipped = append(report.Skipped, target)
		return nil
	}
	if err != nil {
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
		return fmt.Errorf("Could not publish skill at %s: %w", target, err)
	}
	report.Refreshed = append(report.Refreshed, RefreshedGuidance{Target: target, Changed: changed})
	return nil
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
