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

type ExtensionRepairResult struct {
	LocalExtensionInstallation
	RetainedRelease *string
}

// RepairLocalExtension verifies the existing managed release and, if damaged,
// stages only the exact original local archive. The caller owns consent.
func RepairLocalExtension(ctx context.Context, product, prefix, archive, manifest, running string) (ExtensionRepairResult, error) {
	return repairExtension(ctx, product, prefix, running, func(old installedExtensionReceipt) (localExtensionArchive, error) {
		if old.publishedSource != nil {
			return localExtensionArchive{}, errors.New("GitHub-provenance repair must acquire the original GitHub release, not a local archive.")
		}
		return verifyLocalExtensionArchive(product, manifest, archive, old.target)
	})
}

// RepairPublishedExtension retrieves only the exact release recorded by a
// damaged installation. The caller owns consent.
func RepairPublishedExtension(ctx context.Context, product, prefix, running string, acquire release.ExtensionArchiveAcquirer) (ExtensionRepairResult, error) {
	return repairExtension(ctx, product, prefix, running, func(old installedExtensionReceipt) (localExtensionArchive, error) {
		source := old.publishedSource
		if source == nil {
			// Native repair_with: a local-archive release names its exact
			// archive repair (RepairRequired with requires_archive).
			return localExtensionArchive{}, &extensionReceiptDamage{requiresArchive: true,
				detail: "Local-archive repair requires the original archive, its matching manifest and the signed release record next to it."}
		}
		if acquire == nil {
			return localExtensionArchive{}, errors.New("Published extension acquisition is unavailable.")
		}
		// Native repair_with checks immutable publication evidence before
		// decoding or verifying the downloaded archive.
		return acquirePublishedExtension(ctx, acquire, product, release.NativeChannel(old.channel), old.versionText, old.target, nil,
			func(evidence release.NativeReleaseEvidence) (bool, error) {
				if evidence.ReleaseID != source.ReleaseID || evidence.ManifestSHA256 != source.ManifestSHA256 {
					return false, errors.New("The original release provenance does not match its receipt; repair was refused.")
				}
				return false, nil
			})
	})
}

// repairExtension observes the existing release under lock, acquires outside
// the lock and uses the same writer to recheck and publish either source.
func repairExtension(ctx context.Context, product, prefix, running string,
	acquire func(installedExtensionReceipt) (localExtensionArchive, error)) (ExtensionRepairResult, error) {
	var result ExtensionRepairResult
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
	if err := withExtensionRepairLock(prefix, product, binary, func(_ *os.Root, _ *os.File, selected *localExtensionSelection) error {
		observed = selected
		return nil
	}); err != nil {
		return result, err
	}
	old := observed.receipt
	if observed.damage == nil {
		result.LocalExtensionInstallation = observed.installation(binary)
		result.Skills = nil // Preserve the healthy repair no-op report.
		return result, nil
	}
	candidate, err := acquire(old)
	if err != nil {
		var damage *extensionReceiptDamage
		if errors.As(err, &damage) && damage.repairPrefix == "" && observed.damage != nil {
			damage.repairPrefix, damage.product, damage.version = observed.damage.repairPrefix, product, old.versionText
		}
		return ExtensionRepairResult{}, err
	}
	if candidate.version != old.versionText || !sameLocalExtensionArtifact(old, candidate) {
		return ExtensionRepairResult{}, errors.New("The original release artifact does not match its receipt; repair was refused.")
	}
	if err := admitLocalExtensionCLI(product, running, candidate); err != nil {
		return ExtensionRepairResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ExtensionRepairResult{}, err
	}

	return publishExtensionRepair(ctx, prefix, product, binary, observed, candidate)
}

func publishExtensionRepair(ctx context.Context, prefix, product, binary string, observed *localExtensionSelection,
	candidate localExtensionArchive) (ExtensionRepairResult, error) {
	var result ExtensionRepairResult
	old := observed.receipt
	err := withExtensionRepairLock(prefix, product, binary, func(control *os.Root, directory *os.File, selected *localExtensionSelection) error {
		if !observed.matches(selected) {
			return errExtensionRepairDrift
		}
		confirm := func() error {
			live, err := observeLocalExtension(prefix, product, binary, true)
			if err != nil {
				return err
			}
			if !observed.matches(live) {
				return errExtensionRepairDrift
			}
			return nil
		}
		finalize := func() error { return finalizeExtensionRepairCommand(observed, binary) }
		var err error
		result.LocalExtensionInstallation, err = publishLocalExtensionCandidate(ctx, control, directory, observed.prefix,
			product, binary, release.NativeChannel(old.channel), old.pinned, candidate, confirm, finalize, "")
		if result.Changed {
			retained := filepath.Join(observed.prefix, "lib", binary, "releases", observed.releaseID)
			result.RetainedRelease = &retained
		}
		return err
	})
	return result, err
}

var errExtensionRepairDrift = errors.New("The installed release or receipt changed while downloading; repair was refused.")

func withExtensionRepairLock(prefix, product, binary string,
	run func(*os.Root, *os.File, *localExtensionSelection) error) error {
	err := withLockedExtensionSlot(prefix, product, binary, os.O_RDWR,
		extensionSlotOptions{repair: true, missingCommandOK: true}, run)
	if errors.Is(err, errNativeReleaseChanged) {
		return errExtensionRepairDrift
	}
	return err
}

func withLockedExtensionSlot(prefix, product, binary string, lockFlags int, options extensionSlotOptions,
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
		return errNativeReleaseChanged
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
	lock, err := lockNativeInstallation(directory, lockFlags)
	if err != nil {
		return err
	}
	defer lock.Close()
	selected, err := observeExtensionSlot(prefix, product, binary, options)
	if err != nil {
		return err
	}
	namespace := filepath.Join(selected.prefix, "lib", binary)
	if pinned, err := directory.Stat(); err != nil || !os.SameFile(pinned, selected.entries[namespace]) {
		return errNativeReleaseChanged
	}
	if pinned, err := lock.Stat(); err != nil || !os.SameFile(pinned, selected.entries[filepath.Join(namespace, "install.lock")]) {
		return errNativeReleaseChanged
	}
	return run(control, directory, selected)
}

func finalizeExtensionRepairCommand(observed *localExtensionSelection, binary string) error {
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
		return errExtensionRepairDrift
	}
	link := localExtensionCommandTarget(binary)
	if observed.entries[path] == nil {
		if err := bin.Symlink(link, binary); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	} else if !sameNativeStageEntry(bin, binary, observed.entries[path]) {
		return errExtensionRepairDrift
	}
	got, err := bin.Readlink(binary)
	if err != nil || got != link {
		return extensionForeignCommand(path)
	}
	return syncNativeDirectory(bin, ".")
}
