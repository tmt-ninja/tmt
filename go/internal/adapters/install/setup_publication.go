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
	recorded    bool
	newScope    bool
	// plannedDir is the settings directory as the plan resolved it, for a
	// provider followed through a linked ancestor. The publication goes
	// through a link that was there at planning; a directory that is no
	// longer the planned one (a parent that BECAME a link, or was swapped)
	// is the changed-after-planning class and refuses. Go only: native's
	// apply publishes into whatever the path names then (labelled).
	plannedDir os.FileInfo
}

// pinSetupDirectory records the directory a followed provider's settings
// resolve to at planning; a directory that does not exist yet has no pin.
func (p *setupFilePlan) pinSetupDirectory() {
	if !followsLinkedSetupAncestors(p.provider.agent) {
		return
	}
	if info, err := os.Stat(filepath.Dir(p.provider.settings)); err == nil && info.IsDir() {
		p.plannedDir = info
	}
}

func prepareSetupFile(provider guidanceProvider, launcher string, removing, keepUsage bool, checkTarget func(string) error) (setupFilePlan, error) {
	before, target, err := readSetupSettingsForTarget(provider, checkTarget)
	if err != nil {
		return setupFilePlan{}, err
	}
	return prepareSetupFileFrom(provider, launcher, removing, keepUsage, before, target)
}

func prepareSetupFileFrom(provider guidanceProvider, launcher string, removing, keepUsage bool, before []byte, target string) (setupFilePlan, error) {
	after, stopBefore, err := planSetupDocument(before, provider.agent, launcher, removing, keepUsage)
	if err != nil {
		return setupFilePlan{}, err
	}
	return setupFilePlan{provider: provider, target: target, before: before, after: after, stopBefore: stopBefore}, nil
}

func (p setupFilePlan) confirm() error {
	if p.strictPaths {
		confirmPaths := confirmUnlinkedSetupPaths
		if followsLinkedSetupAncestors(p.provider.agent) {
			confirmPaths = confirmClaudeSetupPaths
		}
		if err := confirmPaths(p.provider.settings); err != nil {
			return err
		}
	}
	checkTarget := func(target string) error {
		if target != p.target {
			return setupInputChanged
		}
		return nil
	}
	read := func(provider guidanceProvider) ([]byte, string, error) {
		return readSetupSettingsForTarget(provider, checkTarget)
	}
	if p.newScope {
		read = func(provider guidanceProvider) ([]byte, string, error) {
			return readUpgradeSetupSettings(provider, checkTarget)
		}
	}
	current, target, err := read(p.provider)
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

// followsLinkedSetupAncestors is the one place that says for which provider
// a recorded settings path is reached through a link above it (a
// dotfiles-managed ~/.claude), as native does for every provider
// (setup/refresh.rs refresh_one :114 reads with read_settings, which refuses
// only a settings file that is itself a link). Claude by Ben's decision of
// 12-08; the other providers keep Go's refusal until he decides.
func followsLinkedSetupAncestors(driver string) bool { return driver == "claude" }

// apply publishes the approved bytes under the provider's native setup lock.
func (p setupFilePlan) apply() (backup string, err error) {
	unchanged := bytes.Equal(p.before, p.after)
	if unchanged && !p.newScope {
		return "", nil
	}
	parent := filepath.Dir(p.provider.settings)
	var root *os.Root
	switch {
	case p.recorded && followsLinkedSetupAncestors(p.provider.agent):
		root, err = os.OpenRoot(parent)
	case p.recorded:
		root, err = openUnlinkedSetupRoot(parent)
	case p.newScope:
		root, err = openOrCreateUnlinkedSetupRoot(parent)
	default:
		if err := os.MkdirAll(parent, 0755); err != nil {
			return "", err
		}
		root, err = os.OpenRoot(parent)
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	if p.plannedDir != nil {
		if info, err := root.Stat("."); err != nil || !os.SameFile(info, p.plannedDir) {
			return "", setupInputChanged
		}
	}
	directory, err := root.Open(".")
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
		return "", errors.New(publicationLockHeld())
	}
	confirm := p.confirm
	if p.newScope {
		confirm = func() error {
			if err := confirmUnlinkedSetupRoot(root, parent); err != nil {
				return err
			}
			return p.confirm()
		}
	}
	if p.recorded {
		confirm = func() error {
			// A followed provider's directory was compared with the planned
			// one when it was opened, and the open handle cannot change.
			if !followsLinkedSetupAncestors(p.provider.agent) {
				if err := confirmUnlinkedSetupRoot(root, parent); err != nil {
					return err
				}
			}
			current, err := readSetupInputEntry(directory, filepath.Base(p.target), setupSettingsLimit, true)
			if err != nil {
				return err
			}
			if current == nil || !bytes.Equal(current, p.before) {
				return setupInputChanged
			}
			return nil
		}
	}
	if err := confirm(); err != nil {
		return "", err
	}
	if unchanged {
		return "", nil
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
		backup, err = backupSetupSettings(root, directory, p.before)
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
	stageName := ".tmt-setup-" + installUUID()
	if p.target == p.provider.settings {
		defer root.Remove(stageName)
		if err := writeStagedNativeFile(root, stageName, p.after, 0600); err != nil {
			return backup, err
		}
		if err := confirm(); err != nil {
			return backup, err
		}
		if err := root.Rename(stageName, filepath.Base(p.target)); err != nil {
			return backup, err
		}
		return backup, directory.Sync()
	}
	stage := filepath.Join(targetParent, stageName)
	if err := writeNewSetupFile(stage, p.after); err != nil {
		return backup, err
	}
	defer os.Remove(stage)
	if err := confirm(); err != nil {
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

// openOrCreateUnlinkedSetupRoot creates only missing components below a
// verified parent. A linked or substituted component cannot become a destination.
func openOrCreateUnlinkedSetupRoot(path string) (*os.Root, error) {
	root, err := openUnlinkedSetupRoot(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return root, err
	}
	parent, err := openOrCreateUnlinkedSetupRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err := confirmUnlinkedSetupRoot(parent, filepath.Dir(path)); err != nil {
		return nil, err
	}
	return openNativeChildDirectory(parent, filepath.Base(path), 0755)
}

func backupSetupSettings(root *os.Root, parent *os.File, before []byte) (string, error) {
	dir := filepath.Join(root.Name(), setupBackupDirectory)
	if err := root.Mkdir(setupBackupDirectory, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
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
