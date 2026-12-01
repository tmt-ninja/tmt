//go:build darwin || linux

package install

import (
	"errors"
	"maps"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

var ErrExtensionNotInstalled = errors.New("Extension is not installed.")
var ErrPublishedExtensionActivationPending = errors.New("Published upgrades for existing extensions are not available yet.")

type ExtensionPinAction uint8

const (
	ExtensionPinPreserve ExtensionPinAction = iota
	ExtensionPinCandidate
	ExtensionPinClear
)

type PublishedExtensionSelection struct {
	Current       LocalExtensionInstallation
	Channel       release.NativeChannel
	Exact         string
	Pin           ExtensionPinAction
	SkippedPinned bool
}

// SelectPublishedExtensionUpgrade checks an existing managed release and
// resolves stable/alpha update intent before release discovery. Selection
// does not create or change the installation or acquire an archive.
func SelectPublishedExtensionUpgrade(product, prefix string, channel release.NativeChannel, exact string, unpin bool) (PublishedExtensionSelection, error) {
	var result PublishedExtensionSelection
	if !officialExtension(product) {
		return result, errors.New("Unknown official extension.")
	}
	if prefix == "" {
		return result, errors.New("Installation prefix must not be empty.")
	}
	prefix, err := filepath.Abs(prefix)
	if err != nil {
		return result, err
	}
	binary := "tmt-" + product
	command := filepath.Join(prefix, "bin", binary)
	current := filepath.Join(prefix, "lib", binary, "current")
	if target, err := os.Readlink(command); err != nil || target != localExtensionCommandTarget(binary) {
		if err := requireFreshExtensionSlot(current, command); err != nil {
			return result, err
		}
		return result, ErrExtensionNotInstalled
	}
	// The pinned branch needs no writer lock, even when an otherwise
	// verified installation has no lock file yet.
	commandInfo, err := os.Lstat(command)
	if err != nil {
		return result, &LocalExtensionSlotConflict{err.Error()}
	}
	currentInfo, err := os.Lstat(current)
	if err != nil {
		return result, &LocalExtensionSlotConflict{err.Error()}
	}
	receipt, err := inspectExtensionReceipt(prefix, product)
	if err != nil {
		return result, &LocalExtensionSlotConflict{err.Error()}
	}
	for path, before := range map[string]os.FileInfo{command: commandInfo, current: currentInfo} {
		if live, err := os.Lstat(path); err != nil || !os.SameFile(live, before) {
			return result, &LocalExtensionSlotConflict{errNativeReleaseChanged.Error()}
		}
	}
	if link, err := os.Readlink(command); err != nil || link != localExtensionCommandTarget(binary) {
		return result, &LocalExtensionSlotConflict{errNativeReleaseChanged.Error()}
	}
	canonical, err := filepath.EvalSymlinks(prefix)
	if err != nil {
		return result, &LocalExtensionSlotConflict{err.Error()}
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return result, &LocalExtensionSlotConflict{err.Error()}
	}
	result, err = selectPublishedExtensionVersion(receipt, channel, exact, unpin)
	if err != nil {
		return PublishedExtensionSelection{}, err
	}
	result.Current = LocalExtensionInstallation{
		Executable: filepath.Join(canonical, "bin", binary), Version: receipt.versionText,
		Skills: extensionSkillNames(maps.Keys(receipt.fileDigests)),
	}
	return result, nil
}

// selectPublishedExtensionVersion mirrors native_install.rs::select_upgrade
// for already-verified stable/alpha receipts. Installed SemVer admission is
// independent of the published index's canonical version grammar.
func selectPublishedExtensionVersion(receipt installedExtensionReceipt, channel release.NativeChannel, exact string, unpin bool) (PublishedExtensionSelection, error) {
	var result PublishedExtensionSelection
	if exact != "" && unpin {
		return result, errors.New("Select a valid exact version or unpin, not both.")
	}
	if channel == "" {
		channel = release.NativeChannel(receipt.channel)
	}
	if channel != release.NativeStable && channel != release.NativeAlpha {
		return result, errors.New("Published release channel required.")
	}
	result.Channel, result.Exact = channel, exact
	if receipt.pinned != nil && exact == "" && !unpin {
		if string(channel) != receipt.channel {
			return PublishedExtensionSelection{}, errors.New("The installation is pinned; explicitly select a version or unpin it.")
		}
		result.SkippedPinned = true
		return result, nil
	}
	if exact != "" {
		if _, valid := parseExtensionVersion(exact); !valid {
			return PublishedExtensionSelection{}, errors.New("Select a valid exact version or unpin, not both.")
		}
		if err := admitExtensionChannel(exact, channel); err != nil {
			return PublishedExtensionSelection{}, err
		}
		if _, err := compareExtensionUpgradeVersion(receipt, exact); err != nil {
			return PublishedExtensionSelection{}, err
		}
		result.Pin = ExtensionPinCandidate
	} else if unpin {
		result.Pin = ExtensionPinClear
	}
	return result, nil
}
