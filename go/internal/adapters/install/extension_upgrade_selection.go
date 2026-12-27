//go:build darwin || linux

package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var ErrExtensionNotInstalled = errors.New("Extension is not installed.")
var ErrExtensionUpgradePlanChanged = errors.New("Extension installation changed after approval.")

// ErrExtensionCommandMissing indicates an activation without its command leaf.
var ErrExtensionCommandMissing = errors.New("Extension activation has no command link.")

// InspectExtensionUpgradePresence mirrors the standalone pre-consent lstat
// checks. Presence does not verify a receipt or grant publication authority.
func InspectExtensionUpgradePresence(prefix, product string) (bool, error) {
	binary := "tmt-" + product
	_, err := os.Lstat(filepath.Join(prefix, "bin", binary))
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, errors.New(sys.NativeFileErrorText(err))
	}
	_, err = os.Lstat(filepath.Join(prefix, "lib", binary, "current"))
	switch {
	case err == nil:
		return false, ErrExtensionCommandMissing
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	default:
		return false, errors.New(sys.NativeFileErrorText(err))
	}
}

// PreviousPageExtension reads the former installation without making it a selectable product.
// A missing command with a current link can be an interrupted removal.
func PreviousPageExtension(prefix string) (ExtensionInstallation, error) {
	present, err := InspectExtensionUpgradePresence(prefix, "colab")
	if !present && !errors.Is(err, ErrExtensionCommandMissing) {
		return ExtensionInstallation{Missing: err == nil}, err
	}
	old, err := inspectExtensionReceipt(prefix, "colab")
	if err != nil {
		return ExtensionInstallation{}, fmt.Errorf("Cannot verify the former colab installation: %w", err)
	}
	return ExtensionInstallation{Version: &old.versionText, Channel: &old.channel, Pinned: old.pinned}, nil
}

// PageReplacement binds consent to the former installation and the target
// pin policy. An empty version selects the channel head for --unpin.
type PageReplacement struct {
	Previous    string
	PreviousPin *string
	Channel     release.NativeChannel
	Version     string
	Pin, Resume bool
}

func sameExtensionPin(a, b *string) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// Apply installs first. Both product locks protect skill transfer and
// ordinary deactivation. The shared data directory and serving lease never move.
func (p PageReplacement) Apply(ctx context.Context, root home.Root, prefix, running string,
	acquire release.ExtensionArchiveAcquirer, observe func(release.NativeProgress)) (PublishedExtensionUpgrade, error) {
	var result PublishedExtensionUpgrade
	if flavor.Trial {
		return result, ErrTrialInstallation
	}
	check := func() error {
		old, err := PreviousPageExtension(prefix)
		if err != nil {
			return err
		}
		if old.Missing || !sameExtensionPin(old.Pinned, p.PreviousPin) || *old.Version != p.Previous || *old.Channel != string(p.Channel) {
			return ErrExtensionUpgradePlanChanged
		}
		return nil
	}
	if err := check(); err != nil {
		return result, err
	}
	if p.Channel != release.NativeAlpha && p.Channel != release.NativeStable {
		return result, ErrExtensionUpgradePlanChanged
	}
	if p.Version != "" || p.Pin {
		if err := admitExtensionChannel(p.Version, p.Channel); err != nil {
			return result, err
		}
	}
	if !p.Resume {
		approval := freshExtensionApproval{pin: p.Pin, recheck: check}
		installed, err := installPublishedExtension(ctx, "page", prefix, optionalExact(p.Version), p.Channel, running, acquire, nil, &approval, observe)
		if err != nil {
			return result, err
		}
		p.Version = installed.Version
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	page := ReadExtensionInstallation(prefix, "page", running)
	// A resumed --unpin finishes the already active channel release.
	// A pinned target must match the requested version and pin exactly.
	var pin *string
	if p.Pin {
		pin = &p.Version
	}
	if page.Version == nil || p.Version != "" && *page.Version != p.Version || *page.Channel != string(p.Channel) ||
		!sameExtensionPin(page.Pinned, pin) || page.CLI != nil && !page.CLI.Compatible {
		return result, ErrExtensionUpgradePlanChanged
	}
	var finishErr error
	err := page.WithActiveSkills(prefix, "page", func(bundle []OwnedSkill) {
		_, finishErr = deactivateExtension(ctx, "colab", prefix, func(live installedExtensionReceipt) error {
			if !sameExtensionPin(live.pinned, p.PreviousPin) || live.versionText != p.Previous || live.channel != string(p.Channel) {
				return ErrExtensionUpgradePlanChanged
			}
			return movePageSkills(root, bundle)
		})
	})
	if err := errors.Join(err, finishErr); err != nil {
		return result, err
	}
	result.LocalExtensionInstallation = page.SelectedRelease()
	result.Changed = true
	return result, nil
}

type ExtensionPinAction uint8

const (
	ExtensionPinPreserve ExtensionPinAction = iota
	ExtensionPinCandidate
	ExtensionPinClear
)

type PublishedExtensionUpgrade struct {
	LocalExtensionInstallation
	SkippedPinned bool
}

type publishedExtensionSelection struct {
	Channel       release.NativeChannel
	Exact         string
	Pin           ExtensionPinAction
	SkippedPinned bool
}

// UpgradePublishedExtension updates a verified managed stable/alpha release.
// The caller owns consent and prefix resolution. A nil exact is no --to; an
// empty one is a version that was given and is not one, as native's
// Option<&str> (native_install.rs select_upgrade :180-185).
func UpgradePublishedExtension(ctx context.Context, product, prefix string, exact *string, channel release.NativeChannel,
	unpin bool, running string, acquire release.ExtensionArchiveAcquirer, remote *RemoteUpgradeHooks) (PublishedExtensionUpgrade, error) {
	return upgradePublishedExtension(ctx, product, prefix, exact, channel, unpin, running, acquire, remote, nil, nil)
}

type frozenExtensionUpgrade struct {
	previous, selected string
	predecessor        *ExtensionUpgradePredecessor
}

// ExtensionUpgradePredecessor is the exact installed release observed
// before prefetching one frozen update.
type ExtensionUpgradePredecessor struct {
	selection *localExtensionSelection
}

// InspectExtensionUpgradePrefetch admits a bounded read of an exact installed
// predecessor, without opening a writer lock or acquiring a release.
func InspectExtensionUpgradePrefetch(prefix, product, previous, selected string) (release.ExtensionArchiveRequest, *ExtensionUpgradePredecessor) {
	if flavor.Trial || !officialExtension(product) || prefix == "" {
		return release.ExtensionArchiveRequest{}, nil
	}
	current, err := observeExtensionSlot(prefix, product, "tmt-"+product, extensionSlotOptions{
		missingCommandOK: true, missingLockOK: true,
	})
	if err != nil || current.receipt.versionText != previous || current.receipt.pinned != nil {
		return release.ExtensionArchiveRequest{}, nil
	}
	channel := release.NativeChannel(current.receipt.channel)
	if _, err := parseExtensionReleaseVersion(selected); err != nil || channel != release.NativeStable && channel != release.NativeAlpha {
		return release.ExtensionArchiveRequest{}, nil
	}
	return release.ExtensionArchiveRequest{Product: product, Version: selected, Target: current.receipt.target, Channel: channel},
		&ExtensionUpgradePredecessor{selection: current}
}

// UpgradeSelectedPublishedExtension applies a frozen update without changing
// the pin policy. Its exact predecessor is checked before acquisition and the
// same selection is carried through the publication CAS.
func UpgradeSelectedPublishedExtension(ctx context.Context, product, prefix, previous, selected, running string,
	acquire release.ExtensionArchiveAcquirer, remote *RemoteUpgradeHooks, observe func(release.NativeProgress),
	predecessor *ExtensionUpgradePredecessor) (PublishedExtensionUpgrade, error) {
	return upgradePublishedExtension(ctx, product, prefix, nil, "", false, running, acquire, remote, observe,
		&frozenExtensionUpgrade{previous: previous, selected: selected, predecessor: predecessor})
}

func upgradePublishedExtension(ctx context.Context, product, prefix string, exact *string, channel release.NativeChannel,
	unpin bool, running string, acquire release.ExtensionArchiveAcquirer, remote *RemoteUpgradeHooks,
	observe func(release.NativeProgress), frozen *frozenExtensionUpgrade) (PublishedExtensionUpgrade, error) {
	var result PublishedExtensionUpgrade
	if flavor.Trial {
		return result, ErrTrialInstallation
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !officialExtension(product) {
		return result, errors.New("Unknown official extension.")
	}
	if prefix == "" {
		return result, errors.New("Installation prefix must not be empty.")
	}
	binary := "tmt-" + product
	command := filepath.Join(prefix, "bin", binary)
	current := filepath.Join(prefix, "lib", binary, "current")
	link, linkErr := os.Readlink(command)
	missingCommand := frozen != nil && errors.Is(linkErr, os.ErrNotExist)
	if missingCommand {
		if _, err := os.Lstat(current); errors.Is(err, os.ErrNotExist) {
			return result, ErrExtensionNotInstalled
		}
	} else if linkErr != nil || link != localExtensionCommandTarget(binary) {
		if err := requireFreshExtensionSlot(current, command); err != nil {
			return result, err
		}
		return result, ErrExtensionNotInstalled
	}
	// Verified pinned or lagging releases do not need a writer lock.
	expected, err := observeExtensionSlot(prefix, product, binary, extensionSlotOptions{
		missingCommandOK: missingCommand, missingLockOK: true,
	})
	if err != nil {
		return result, &LocalExtensionSlotConflict{message: err.Error(), cause: err}
	}
	receipt := expected.receipt
	if frozen != nil && (receipt.versionText != frozen.previous || receipt.pinned != nil ||
		frozen.predecessor != nil && !frozen.predecessor.selection.matches(expected)) {
		return result, ErrExtensionUpgradePlanChanged
	}
	selection, err := selectPublishedExtensionVersion(receipt, channel, exact, unpin)
	if err != nil {
		return result, err
	}
	if frozen != nil {
		if _, err := parseExtensionReleaseVersion(frozen.selected); err != nil {
			return result, err
		}
		selection.Exact = frozen.selected
	}
	currentResult := PublishedExtensionUpgrade{
		LocalExtensionInstallation: expected.installation(binary),
		SkippedPinned:              selection.SkippedPinned,
	}
	currentResult.PreviousSkills = currentResult.Skills
	if selection.SkippedPinned {
		return currentResult, nil
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return result, errors.New("No official extension artifact supports this platform.")
	}
	if frozen != nil && receipt.target != target {
		return result, errors.New("Installed target does not match the supported platform.")
	}
	if acquire == nil {
		return result, errors.New("Published extension acquisition is unavailable.")
	}
	if frozen != nil && frozen.previous == frozen.selected {
		remote = nil
	}
	finishRemote := remote.observe(ctx, product, expected)
	candidate, err := acquirePublishedExtension(ctx, acquire, product, selection.Channel, selection.Exact, target, observe,
		func(evidence release.NativeReleaseEvidence) (bool, error) {
			// native_install/upgrade.rs treats an implicit same-channel
			// pointer as advisory after download, before strict verification.
			version, _ := parseExtensionVersion(evidence.Version)
			if selection.Exact == "" && selection.Pin == ExtensionPinPreserve && string(selection.Channel) == receipt.channel &&
				version.Precedence(receipt.version) < 0 {
				return true, nil
			}
			_, err := compareExtensionUpgradeVersion(receipt, evidence.Version)
			return false, err
		})
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if candidate.files == nil {
		return currentResult, nil
	}
	if err := admitLocalExtensionCLI(product, running, candidate); err != nil {
		return result, err
	}
	pin := receipt.pinned
	switch selection.Pin {
	case ExtensionPinCandidate:
		pin = &candidate.version
	case ExtensionPinClear:
		pin = nil
	}
	if observe != nil {
		observe(release.NativeProgress{Kind: "activating"})
	}
	installed, err := activateExtensionReplacement(ctx, expected, product, binary, selection.Channel, pin, candidate,
		func() (bool, error) {
			if receipt.target != candidate.target || receipt.versionText == candidate.version && !sameLocalExtensionArtifact(receipt, candidate) {
				return false, errors.New("Installed target or equal-version artifact integrity does not match.")
			}
			samePin := sameExtensionPin(receipt.pinned, pin)
			return receipt.versionText != candidate.version || receipt.channel != string(selection.Channel) || !samePin, nil
		})
	if observe != nil && err == nil {
		observe(release.NativeProgress{Kind: "activated"})
	}
	installed.PreviousSkills = currentResult.PreviousSkills
	installed.previousVersion = receipt.versionText
	if finishRemote != nil {
		installed.RestartHint = finishRemote(installed)
	}
	return PublishedExtensionUpgrade{LocalExtensionInstallation: installed}, err
}

// selectPublishedExtensionVersion mirrors native_install.rs::select_upgrade
// for already-verified stable/alpha receipts. Installed SemVer admission is
// independent of the published index's canonical version grammar.
func selectPublishedExtensionVersion(receipt installedExtensionReceipt, channel release.NativeChannel, exact *string, unpin bool) (publishedExtensionSelection, error) {
	var result publishedExtensionSelection
	if exact != nil && unpin {
		return result, errors.New("Select a valid exact version or unpin, not both.")
	}
	if channel == "" {
		channel = release.NativeChannel(receipt.channel)
	}
	if channel != release.NativeStable && channel != release.NativeAlpha {
		return result, errors.New("Published release channel required.")
	}
	result.Channel = channel
	if receipt.pinned != nil && exact == nil && !unpin {
		if string(channel) != receipt.channel {
			return publishedExtensionSelection{}, errors.New("The installation is pinned; explicitly select a version or unpin it.")
		}
		result.SkippedPinned = true
		return result, nil
	}
	if exact != nil {
		if _, valid := parseExtensionVersion(*exact); !valid {
			return publishedExtensionSelection{}, errors.New("Select a valid exact version or unpin, not both.")
		}
		if err := admitExtensionChannel(*exact, channel); err != nil {
			return publishedExtensionSelection{}, err
		}
		if _, err := compareExtensionUpgradeVersion(receipt, *exact); err != nil {
			return publishedExtensionSelection{}, err
		}
		result.Exact, result.Pin = *exact, ExtensionPinCandidate
	} else if unpin {
		result.Pin = ExtensionPinClear
	}
	return result, nil
}
