package install

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const setupBackupDirectory = ".tmt-setup-backups"

var setupInputChanged = errors.New("Provider settings changed after planning; run setup again to review the new plan.")

type setupFilePlan struct {
	provider    guidanceProvider
	target      string
	before      []byte
	after       []byte
	stopBefore  bool
	strictPaths bool
}

func prepareSetupFile(provider guidanceProvider, launcher string, removing, keepUsage bool) (setupFilePlan, error) {
	before, target, err := readSetupSettingsEvidence(provider)
	if err != nil {
		return setupFilePlan{}, err
	}
	after, stopBefore, err := planSetupDocument(before, provider.agent, launcher, removing, keepUsage)
	if err != nil {
		return setupFilePlan{}, err
	}
	return setupFilePlan{provider: provider, target: target, before: before, after: after, stopBefore: stopBefore}, nil
}

func (p setupFilePlan) confirm() error {
	if p.strictPaths {
		if err := confirmClaudeSetupPaths(p.provider.settings); err != nil {
			return err
		}
	}
	current, target, err := readSetupSettingsEvidence(p.provider)
	if err != nil {
		return err
	}
	if target != p.target || (current == nil) != (p.before == nil) || !bytes.Equal(current, p.before) {
		return setupInputChanged
	}
	if base := filepath.Base(p.target); base == "tmt" || base == flavor.Binary {
		return fmt.Errorf("Refusing to replace a TMT executable: %s", p.target)
	}
	if info, err := os.Stat(p.target); err == nil && info.Mode().Perm()&0111 != 0 {
		return fmt.Errorf("Refusing to replace executable settings: %s", p.target)
	}
	return nil
}

// apply publishes the approved bytes under the provider's native setup lock.
func (p setupFilePlan) apply() (backup string, err error) {
	if bytes.Equal(p.before, p.after) {
		return "", nil
	}
	parent := filepath.Dir(p.provider.settings)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return "", err
	}
	directory, err := os.Open(parent)
	if err != nil {
		return "", err
	}
	defer directory.Close()
	lock, err := sys.OpenEntryNoFollow(directory, ".tmt-setup.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) {
		return "", errors.New("Publication lock is not a regular file owned by the current user.")
	}
	held, err := sys.TryLockExclusive(lock)
	if err != nil {
		return "", err
	}
	if !held {
		return "", errors.New("Cannot acquire publication lock; another installer may be running.")
	}
	if err := p.confirm(); err != nil {
		return "", err
	}

	targetParent := filepath.Dir(p.target)
	if p.target != p.provider.settings {
		probe := filepath.Join(targetParent, ".tmt-setup-probe-"+installUUID())
		if err := writeNewSetupFile(probe, nil); err != nil {
			return "", fmt.Errorf("Cannot write beside the settings target %s: %w", p.target, err)
		}
		if err := os.Remove(probe); err != nil {
			return "", err
		}
	}
	if p.before != nil {
		backup, err = backupSetupSettings(directory, parent, p.before)
		if err != nil {
			return backup, err
		}
	}

	defer func() {
		if err != nil {
			recovery := backup
			if recovery == "" {
				recovery = "none (new settings)"
			}
			err = fmt.Errorf("Setup publication failed: %w. Recoverable backup: %s", err, recovery)
		}
	}()
	stage := filepath.Join(targetParent, ".tmt-setup-"+installUUID())
	if err := writeNewSetupFile(stage, p.after); err != nil {
		return backup, err
	}
	defer os.Remove(stage)
	if err := p.confirm(); err != nil {
		return backup, err
	}
	if err := os.Rename(stage, p.target); err != nil {
		return backup, err
	}
	written, err := os.Open(targetParent)
	if err != nil {
		return backup, err
	}
	return backup, errors.Join(written.Sync(), written.Close())
}

func backupSetupSettings(parent *os.File, path string, before []byte) (string, error) {
	dir := filepath.Join(path, setupBackupDirectory)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	refusal := fmt.Errorf("Settings backup directory %s must be a private directory owned by the current user, without a symlink.", dir)
	handle, err := sys.OpenEntryNoFollow(parent, setupBackupDirectory, os.O_RDONLY, 0)
	if err != nil {
		return "", refusal
	}
	defer handle.Close()
	info, err := handle.Stat()
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || !sys.FileOwnedByEffectiveUser(info) {
		return "", refusal
	}
	name := "settings.tmt-backup-" + installUUID() + ".json"
	backup := filepath.Join(dir, name)
	file, err := sys.OpenEntryNoFollow(handle, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(before)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return backup, err
	}
	return backup, errors.Join(handle.Sync(), parent.Sync())
}

func writeNewSetupFile(path string, body []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(body)
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}
