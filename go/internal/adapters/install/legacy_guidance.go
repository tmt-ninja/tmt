package install

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// keepOrBackUpLegacy matches the legacy non-skill targets handled by native
// install_with_publisher. Former skill directories have a separate owner.
func keepOrBackUpLegacy(report *GuidanceReport, directory checkedGuidanceTarget, sourceRoot string, force bool) error {
	for _, path := range directory.legacy {
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		item := &report.Installed[len(report.Installed)-1]
		parent, err := resolveExistingAncestors(filepath.Dir(path))
		if err != nil {
			return err
		}
		entry := filepath.Join(parent, filepath.Base(path))
		if entry == filepath.Join(directory.actual, item.Skill) {
			continue
		}
		if !force {
			report.Warnings = append(report.Warnings, fmt.Sprintf("Legacy %s guidance found at %s; keeping it. Inspect before running %s install %s --force.",
				directory.agent, path, flavor.Binary, directory.agent))
			continue
		}
		if containsPath(sourceRoot, entry) || containsPath(entry, sourceRoot) {
			return fmt.Errorf("Skill target overlaps bundled source: %s", path)
		}
		backup, err := backupLegacyGuidance(path)
		if err != nil {
			return err
		}
		item.LegacyBackups = append(item.LegacyBackups, backup)
	}
	return nil
}

func backupLegacyGuidance(path string) (string, error) {
	directory := filepath.Join(filepath.Dir(filepath.Dir(path)), ".tmt-skill-backups")
	if err := os.MkdirAll(directory, 0755); err != nil {
		return "", err
	}
	backup := filepath.Join(directory, fmt.Sprintf("%s.backup-%d-%s",
		filepath.Base(path), time.Now().UnixMilli(), installUUID()))
	if _, err := os.Lstat(backup); err == nil {
		return "", errors.New("Skill backup path is occupied.")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.Rename(path, backup); err != nil {
		return "", err
	}
	return backup, nil
}

func installUUID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}
