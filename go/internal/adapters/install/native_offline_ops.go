//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// InstallOfflineOps is the direct native installer for an explicit Ops archive.
// Only the release namespace and command link are eligible for publication.
func InstallOfflineOps(ctx context.Context, archive, manifest, prefix, target, running string,
	channel release.NativeChannel, pin, unpin bool) (OfflineCLIInstallation, error) {
	const product, binary = "ops", "tmt-ops"
	var report OfflineCLIInstallation
	if err := ctx.Err(); err != nil {
		return report, err
	}
	candidate, err := verifyLocalExtensionArchive(product, manifest, archive, target)
	if err != nil {
		return report, err
	}
	if err := admitLocalExtensionCLI(product, running, candidate); err != nil {
		return report, err
	}
	if _, err := planOfflineNativeVersion(nil, candidate.version, channel, pin, unpin); err != nil {
		return report, err
	}
	if prefix == "" {
		return report, errors.New("Installation prefix must not be empty.")
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}

	var result LocalExtensionInstallation
	var pinned *string
	if pin {
		pinned = &candidate.version
	}
	if _, err := os.Lstat(filepath.Join(prefix, "lib", binary, "current")); errors.Is(err, fs.ErrNotExist) {
		result, err = publishFreshExtension(ctx, product, prefix, channel, pinned, candidate)
		return OfflineCLIInstallation{Executable: result.Executable, Version: result.Version, Changed: result.Changed}, err
	} else if err != nil {
		return report, err
	}
	selected, err := observeExtensionSlot(prefix, product, binary, extensionSlotOptions{
		missingCommandOK: true, missingLockOK: true,
	})
	if err != nil {
		return report, err
	}
	receipt := selected.receipt
	current := release.NativeInstalledVersion{Version: receipt.versionText, Channel: release.NativeChannel(receipt.channel)}
	if receipt.pinned != nil {
		current.PinnedVersion = *receipt.pinned
		if !pin && !unpin {
			pinned = receipt.pinned
		}
	}
	result, err = activateExtensionReplacement(ctx, selected, product, binary, channel, pinned, candidate, func() (bool, error) {
		next, err := planOfflineNativeVersion(&current, candidate.version, channel, pin, unpin)
		if err != nil {
			return false, err
		}
		if receipt.target != candidate.target || receipt.versionText == candidate.version && !sameLocalExtensionArtifact(receipt, candidate) {
			return false, errors.New("Installed target or equal-version artifact integrity does not match.")
		}
		return next != current, nil
	})
	return OfflineCLIInstallation{Executable: result.Executable, Version: result.Version, Changed: result.Changed}, err
}
