//go:build darwin || linux

package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// DeactivateExtension follows native remove.rs::uninstall_extension for an
// official extension. The caller owns consent.
func DeactivateExtension(ctx context.Context, product, prefix string) (bool, error) {
	return deactivateExtension(ctx, product, prefix, nil)
}

// before runs under the product lock, against the verified selection, before either link is removed.
func deactivateExtension(ctx context.Context, product, prefix string, before func(installedExtensionReceipt) error) (bool, error) {
	if flavor.Trial {
		return false, ErrTrialInstallation
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !officialExtension(product) && !(product == "colab" && before != nil) {
		return false, errors.New("Removal is only supported for official extensions.")
	}
	if prefix == "" {
		return false, errors.New("Installation prefix must not be empty.")
	}
	prefix, err := filepath.Abs(prefix)
	if err != nil {
		return false, err
	}
	initial, err := os.Lstat(prefix)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !initial.IsDir() {
		return false, errors.New("Native installation directory is occupied by another entry.")
	}
	root, err := os.OpenRoot(prefix)
	if err != nil {
		return false, err
	}
	defer root.Close()
	if held, err := root.Stat("."); err != nil || !os.SameFile(held, initial) {
		return false, errNativeReleaseChanged
	}
	binary := "tmt-" + product
	lib, err := openNativeChildDirectory(root, "lib", 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, requireAbsentExtensionCommand(root, binary)
	}
	if err != nil {
		return false, err
	}
	defer lib.Close()
	control, err := openNativeChildDirectory(lib, binary, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, requireAbsentExtensionCommand(root, binary)
	}
	if err != nil {
		return false, err
	}
	defer control.Close()
	directory, err := control.Open(".")
	if err != nil {
		return false, err
	}
	defer directory.Close()
	lock, err := lockNativeInstallation(directory, os.O_RDWR)
	if err != nil {
		// An empty slot needs no lock creation. An active slot must have
		// the existing product lock before it can be changed.
		if errors.Is(err, fs.ErrNotExist) {
			if _, currentErr := control.Lstat("current"); errors.Is(currentErr, fs.ErrNotExist) {
				return false, requireAbsentExtensionCommand(root, binary)
			}
		}
		return false, err
	}
	defer lock.Close()
	if _, err := control.Lstat("current"); errors.Is(err, fs.ErrNotExist) {
		return false, requireAbsentExtensionCommand(root, binary)
	} else if err != nil {
		return false, err
	}

	bin, err := openNativeChildDirectory(root, "bin", 0)
	if err != nil {
		return false, err
	}
	defer bin.Close()
	binDirectory, err := bin.Open(".")
	if err != nil {
		return false, err
	}
	defer binDirectory.Close()
	observed, err := observeExtensionSlot(prefix, product, binary, extensionSlotOptions{missingCommandOK: true})
	if err != nil {
		return false, err
	}
	namespace := filepath.Join(observed.prefix, "lib", binary)
	binPath := filepath.Join(observed.prefix, "bin")
	for _, item := range []struct {
		file *os.File
		path string
	}{
		{directory, namespace}, {binDirectory, binPath}, {lock, filepath.Join(namespace, "install.lock")},
	} {
		if held, err := item.file.Stat(); err != nil || !os.SameFile(held, observed.entries[item.path]) {
			return false, errNativeReleaseChanged
		}
	}
	confirmLayout := func() error {
		live, err := os.Lstat(prefix)
		if err != nil || !os.SameFile(live, initial) || !os.SameFile(live, observed.entries[observed.prefix]) ||
			!sameNativeStageEntry(root, "lib", observed.entries[filepath.Dir(namespace)]) ||
			!sameNativeStageEntry(lib, binary, observed.entries[namespace]) ||
			!sameNativeStageEntry(root, "bin", observed.entries[binPath]) ||
			!sameNativeStageEntry(control, "install.lock", observed.entries[filepath.Join(namespace, "install.lock")]) {
			return errNativeReleaseChanged
		}
		return nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := confirmLayout(); err != nil {
		return false, err
	}
	if before != nil {
		if err := before(observed.receipt); err != nil {
			return false, err
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := confirmLayout(); err != nil {
			return false, err
		}
	}
	current := observed.entries[filepath.Join(namespace, "current")]
	currentTarget := filepath.Join("releases", observed.releaseID)
	// Refuse a changed activation before removing its command, and recheck
	// again immediately before removing the current link itself.
	if err := confirmExtensionLink(control, "current", currentTarget, current); err != nil {
		return false, err
	}
	if err := unlinkExtensionLink(bin, binDirectory, binary, localExtensionCommandTarget(binary), observed.entries[filepath.Join(binPath, binary)]); err != nil {
		return false, err
	}
	if err := binDirectory.Sync(); err != nil {
		return false, err
	}
	if err := confirmLayout(); err != nil {
		return false, err
	}
	if err := unlinkExtensionLink(control, directory, "current", currentTarget, current); err != nil {
		return false, err
	}
	return true, directory.Sync()
}

func requireAbsentExtensionCommand(root *os.Root, binary string) error {
	if _, err := root.Lstat(filepath.Join("bin", binary)); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("Unmanaged %s command; refusing removal.", binary)
	}
	return nil
}

func confirmExtensionLink(root *os.Root, name, target string, expected fs.FileInfo) error {
	if expected == nil {
		if _, err := root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return errNativeReleaseChanged
	}
	observed, err := root.Readlink(name)
	if err != nil || observed != target || expected.Mode()&os.ModeSymlink == 0 || !sameNativeStageEntry(root, name, expected) {
		return errNativeReleaseChanged
	}
	return nil
}

func unlinkExtensionLink(root *os.Root, directory *os.File, name, target string, expected fs.FileInfo) error {
	if err := confirmExtensionLink(root, name, target, expected); err != nil {
		return err
	}
	if expected == nil {
		return nil
	}
	return sys.UnlinkEntry(directory, name, false)
}
