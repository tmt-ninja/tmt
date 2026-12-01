//go:build darwin || linux

package install

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

type LocalExtensionRepair struct {
	LocalExtensionInstallation
	RetainedRelease *string
}

// RepairLocalExtension verifies the existing managed release and, if damaged,
// stages only the exact original local archive. The caller owns consent.
func RepairLocalExtension(ctx context.Context, product, prefix, archive, manifest, running string) (LocalExtensionRepair, error) {
	var result LocalExtensionRepair
	if flavor.Trial {
		return result, ErrTrialInstallation
	}
	if !officialExtension(product) {
		return result, errors.New("Repair is only supported for official extensions.")
	}
	if prefix == "" {
		return result, errors.New("Installation prefix must not be empty.")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	binary := "tmt-" + product
	var observed *localExtensionSelection
	if err := withLocalRepairLock(prefix, product, binary, func(_ *os.Root, _ *os.File, selected *localExtensionSelection) error {
		observed = selected
		return nil
	}); err != nil {
		return result, err
	}
	old := observed.receipt
	result.Executable = filepath.Join(observed.prefix, "bin", binary)
	result.Version = old.versionText
	if observed.damage == nil {
		return result, nil
	}
	if !observed.damage.requiresArchive {
		return LocalExtensionRepair{}, errors.New("GitHub-provenance repair must acquire the original GitHub release, not a local archive.")
	}
	candidate, err := verifyLocalExtensionArchive(product, manifest, archive, old.target)
	if err != nil {
		return LocalExtensionRepair{}, err
	}
	if candidate.version != old.versionText || !sameLocalExtensionArtifact(old, candidate) {
		return LocalExtensionRepair{}, errors.New("The original release artifact does not match its receipt; repair was refused.")
	}
	if err := admitLocalExtensionCLI(product, running, candidate); err != nil {
		return LocalExtensionRepair{}, err
	}
	if err := ctx.Err(); err != nil {
		return LocalExtensionRepair{}, err
	}

	return publishLocalRepair(ctx, prefix, product, binary, observed, candidate)
}

func publishLocalRepair(ctx context.Context, prefix, product, binary string, observed *localExtensionSelection,
	candidate localExtensionArchive) (LocalExtensionRepair, error) {
	var result LocalExtensionRepair
	old := observed.receipt
	err := withLocalRepairLock(prefix, product, binary, func(control *os.Root, directory *os.File, selected *localExtensionSelection) error {
		if !observed.matches(selected) {
			return errLocalExtensionRepairDrift
		}
		confirm := func() error {
			live, err := observeLocalExtension(prefix, product, binary, true)
			if err != nil {
				return err
			}
			if !observed.matches(live) {
				return errLocalExtensionRepairDrift
			}
			return nil
		}
		finalize := func() error { return finalizeLocalRepairCommand(observed, binary) }
		var err error
		result.LocalExtensionInstallation, err = publishLocalExtensionCandidate(ctx, control, directory, observed.prefix,
			product, binary, release.NativeChannel(old.channel), old.pinned, candidate, confirm, finalize)
		if result.Changed {
			retained := filepath.Join(observed.prefix, "lib", binary, "releases", observed.releaseID)
			result.RetainedRelease = &retained
		}
		return err
	})
	return result, err
}

var errLocalExtensionRepairDrift = errors.New("The installed release or receipt changed while downloading; repair was refused.")

func withLocalRepairLock(prefix, product, binary string,
	run func(*os.Root, *os.File, *localExtensionSelection) error) error {
	prefix, err := filepath.Abs(prefix)
	if err != nil {
		return err
	}
	original, err := os.Lstat(prefix)
	if err != nil || !original.IsDir() {
		return errors.New("Native installation directory is occupied by another entry.")
	}
	root, err := os.OpenRoot(prefix)
	if err != nil {
		return err
	}
	defer root.Close()
	if pinned, err := root.Stat("."); err != nil || !os.SameFile(pinned, original) {
		return errLocalExtensionRepairDrift
	}
	lib, err := openNativeChildDirectory(root, "lib", 0)
	if err != nil {
		return err
	}
	defer lib.Close()
	control, err := openNativeChildDirectory(lib, binary, 0)
	if err != nil {
		return err
	}
	defer control.Close()
	directory, err := control.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	lock, err := lockNativeInstallation(directory, os.O_RDWR)
	if err != nil {
		return err
	}
	defer lock.Close()
	selected, err := observeLocalExtension(prefix, product, binary, true)
	if err != nil {
		return err
	}
	namespace := filepath.Join(selected.prefix, "lib", binary)
	if pinned, err := directory.Stat(); err != nil || !os.SameFile(pinned, selected.entries[namespace]) {
		return errLocalExtensionRepairDrift
	}
	if pinned, err := lock.Stat(); err != nil || !os.SameFile(pinned, selected.entries[filepath.Join(namespace, "install.lock")]) {
		return errLocalExtensionRepairDrift
	}
	return run(control, directory, selected)
}

func finalizeLocalRepairCommand(observed *localExtensionSelection, binary string) error {
	root, err := os.OpenRoot(observed.prefix)
	if err != nil {
		return err
	}
	defer root.Close()
	bin, err := openNativeChildDirectory(root, "bin", 0)
	if err != nil {
		return err
	}
	defer bin.Close()
	binPath := filepath.Join(observed.prefix, "bin")
	path := filepath.Join(binPath, binary)
	if held, err := bin.Stat("."); err != nil || !os.SameFile(held, observed.entries[binPath]) {
		return errLocalExtensionRepairDrift
	}
	link := localExtensionCommandTarget(binary)
	if observed.entries[path] == nil {
		if err := bin.Symlink(link, binary); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	} else if !sameNativeStageEntry(bin, binary, observed.entries[path]) {
		return errLocalExtensionRepairDrift
	}
	got, err := bin.Readlink(binary)
	if err != nil || got != link {
		return extensionForeignCommand(path)
	}
	return syncNativeDirectory(bin, ".")
}
