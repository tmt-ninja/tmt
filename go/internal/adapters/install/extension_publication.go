//go:build darwin || linux

package install

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

type LocalExtensionInstallation struct {
	Executable, Version string
	Skills              []string
	PreviousSkills      []string
	RestartHint         string
	Changed, Fresh      bool
	previousVersion     string
	activeExecutable    string
	activeReceipt       [sha256.Size]byte
}

type LocalExtensionCLIRequired struct {
	Product, Requirement, Running string
}

func (e *LocalExtensionCLIRequired) Error() string {
	return fmt.Sprintf("%s requires tmt %s or newer; running tmt %s. No files were changed.", e.Product, strings.TrimPrefix(e.Requirement, ">="), e.Running)
}

type LocalExtensionSlotConflict struct {
	message string
	cause   error
}

func (e *LocalExtensionSlotConflict) Error() string { return e.message }

// Unwrap keeps the verification failure, so a damaged release still names
// its repair (RepairRequiredFrom).
func (e *LocalExtensionSlotConflict) Unwrap() error { return e.cause }

// InstallLocalExtension publishes a consented local archive into a fresh slot
// or into an exact existing installation, subject to installed version policy.
// The caller owns consent and selection of the install prefix.
func InstallLocalExtension(ctx context.Context, product, prefix, archive, manifest string,
	channel release.NativeChannel, running string, remote *RemoteUpgradeHooks) (LocalExtensionInstallation, error) {
	if flavor.Trial {
		return LocalExtensionInstallation{}, ErrTrialInstallation
	}
	if err := ctx.Err(); err != nil {
		return LocalExtensionInstallation{}, err
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return LocalExtensionInstallation{}, errors.New("No official extension artifact supports this platform.")
	}
	if !officialExtension(product) {
		return LocalExtensionInstallation{}, errors.New("Unknown official extension.")
	}
	if prefix == "" {
		return LocalExtensionInstallation{}, errors.New("Installation prefix must not be empty.")
	}
	binary := "tmt-" + product
	command := filepath.Join(prefix, "bin", binary)
	var selected *localExtensionSelection
	if link, err := os.Readlink(command); err == nil && link == localExtensionCommandTarget(binary) {
		selected, err = observeLocalExtensionSelection(prefix, product, binary)
		if err != nil {
			return LocalExtensionInstallation{}, &LocalExtensionSlotConflict{message: err.Error(), cause: err}
		}
	} else if err := requireFreshExtensionSlot(filepath.Join(prefix, "lib", binary, "current"), command); err != nil {
		return LocalExtensionInstallation{}, err
	}
	if channel == "" {
		channel = release.NativeAlpha
		if selected != nil {
			channel = release.NativeChannel(selected.receipt.channel)
		}
	}
	finishRemote := remote.observe(ctx, product, selected)
	candidate, err := verifyLocalExtensionArchive(product, manifest, archive, target)
	if err != nil {
		return LocalExtensionInstallation{}, err
	}
	if err := admitLocalExtensionCLI(product, running, candidate); err != nil {
		return LocalExtensionInstallation{}, err
	}
	if err := admitExtensionChannel(candidate.version, channel); err != nil {
		return LocalExtensionInstallation{}, err
	}
	if selected != nil {
		result, err := updateLocalExtension(ctx, selected, product, binary, channel, candidate)
		result.PreviousSkills = extensionSkillNames(maps.Keys(selected.receipt.fileDigests))
		result.previousVersion = selected.receipt.versionText
		if finishRemote != nil {
			result.RestartHint = finishRemote(result)
		}
		return result, err
	}
	return publishFreshExtension(ctx, product, prefix, channel, nil, candidate)
}

func admitExtensionChannel(text string, channel release.NativeChannel) error {
	version, valid := parseExtensionVersion(text)
	if !valid || !channel.Accepts(version) {
		return errors.New("The selected version does not belong to the selected channel.")
	}
	return nil
}

func admitLocalExtensionCLI(product, running string, candidate localExtensionArchive) error {
	if requirement := candidate.requiresCLI; requirement != "" {
		minimum, _ := parseExtensionMinimum(requirement)
		current, valid := parseExtensionVersion(running)
		if !valid || current.Precedence(minimum) < 0 {
			return &LocalExtensionCLIRequired{Product: product, Requirement: requirement, Running: running}
		}
	}
	return nil
}

// InstallPublishedExtension installs a published archive into an absent
// slot or updates an existing installation through the published upgrade
// policy. The caller owns consent.
// exact is nil without --to; an empty one is refused where native's
// selection parses it (install.rs passes Some("") on; online.rs :514-519
// for a fresh install, select_upgrade for an installed one).
func InstallPublishedExtension(ctx context.Context, product, prefix string, exact *string, channel release.NativeChannel,
	running string, acquire release.ExtensionArchiveAcquirer, remote *RemoteUpgradeHooks) (LocalExtensionInstallation, error) {
	return installPublishedExtension(ctx, product, prefix, exact, channel, running, acquire, remote, nil, nil)
}

// InstallPublishedExtensionObserved uses ordinary publication admission and
// reports the fresh acquisition and publication events to its caller.
func InstallPublishedExtensionObserved(ctx context.Context, product, prefix, exact string, channel release.NativeChannel,
	running string, acquire release.ExtensionArchiveAcquirer, remote *RemoteUpgradeHooks,
	observe func(release.NativeProgress),
) (LocalExtensionInstallation, error) {
	return installPublishedExtension(ctx, product, prefix, optionalExact(exact), channel, running, acquire, remote, nil, observe)
}

// InstallApprovedMissingExtension installs the exact alpha release from a
// consented offer. A concurrent installation cannot turn it into an upgrade.
func InstallApprovedMissingExtension(ctx context.Context, product, prefix, exact, running string,
	acquire release.ExtensionArchiveAcquirer, observe func(release.NativeProgress)) (LocalExtensionInstallation, error) {
	if flavor.Trial {
		return LocalExtensionInstallation{}, ErrTrialInstallation
	}
	if exact == "" {
		return LocalExtensionInstallation{}, errors.New("Missing-item installation requires an approved exact release.")
	}
	if err := admitExtensionChannel(exact, release.NativeAlpha); err != nil {
		return LocalExtensionInstallation{}, err
	}
	return installPublishedExtension(ctx, product, prefix, &exact, release.NativeAlpha, running, acquire, nil, &freshExtensionApproval{}, observe)
}

func optionalExact(exact string) *string {
	if exact == "" {
		return nil
	}
	return &exact
}

// A fresh approval never authorizes updating an occupied slot. A frozen
// version only pins the new installation when the user requested --to.
type freshExtensionApproval struct {
	pin     bool
	recheck func() error
}

func installPublishedExtension(ctx context.Context, product, prefix string, selected *string, channel release.NativeChannel,
	running string, acquire release.ExtensionArchiveAcquirer, remote *RemoteUpgradeHooks, fresh *freshExtensionApproval,
	observe func(release.NativeProgress)) (LocalExtensionInstallation, error) {
	var result LocalExtensionInstallation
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
	if link, err := os.Readlink(command); err == nil && link == localExtensionCommandTarget(binary) && fresh == nil {
		upgrade, err := UpgradePublishedExtension(ctx, product, prefix, selected, channel, false, running, acquire, remote)
		return upgrade.LocalExtensionInstallation, err
	}
	if err := requireFreshExtensionSlot(filepath.Join(prefix, "lib", binary, "current"), command); err != nil {
		return result, err
	}
	exact := ""
	if selected != nil {
		// Native parses the version first (online.rs :514-519).
		if _, valid := parseExtensionVersion(*selected); !valid {
			return result, errors.New("Select a valid exact version or unpin, not both.")
		}
		exact = *selected
	}
	if channel == "" {
		channel = release.NativeAlpha
	}
	if channel != release.NativeAlpha && channel != release.NativeStable {
		return result, errors.New("Published release channel required.")
	}
	if exact != "" {
		// Then the channel is asked, still before any fetch (:521-525).
		if err := admitExtensionChannel(exact, channel); err != nil {
			return result, err
		}
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return result, errors.New("No official extension artifact supports this platform.")
	}
	if acquire == nil {
		return result, errors.New("Published extension acquisition is unavailable.")
	}

	candidate, err := acquirePublishedExtension(ctx, acquire, product, channel, exact, target, observe, nil)
	if err != nil {
		return result, err
	}
	if err := admitLocalExtensionCLI(product, running, candidate); err != nil {
		return result, err
	}
	var pin *string
	if exact != "" && (fresh == nil || fresh.pin) {
		pin = &exact
	}
	if fresh != nil {
		if fresh.recheck != nil {
			if err := fresh.recheck(); err != nil {
				return result, err
			}
		}
		// Refuse a slot occupied during acquisition before preparing the
		// release directory. The activation still rechecks under its lock.
		if err := requireFreshExtensionSlot(filepath.Join(prefix, "lib", binary, "current"), command); err != nil {
			return result, err
		}
	}
	if observe != nil {
		observe(release.NativeProgress{Kind: "activating"})
	}
	result, err = publishFreshExtension(ctx, product, prefix, channel, pin, candidate)
	if err == nil && observe != nil {
		observe(release.NativeProgress{Kind: "activated"})
	}
	return result, err
}

func publishFreshExtension(ctx context.Context, product, prefix string, channel release.NativeChannel,
	pin *string, candidate localExtensionArchive) (LocalExtensionInstallation, error) {
	var result LocalExtensionInstallation
	if err := ctx.Err(); err != nil {
		return result, err
	}
	absolute, err := filepath.Abs(prefix)
	if err != nil {
		return result, err
	}
	binary := "tmt-" + product
	parentName := filepath.Dir(absolute)
	if err := createNativePrefixAncestors(parentName); err != nil {
		return result, err
	}
	parent, err := os.OpenRoot(parentName)
	if err != nil {
		return result, err
	}
	defer parent.Close()
	selected := filepath.Base(absolute)
	if selected == string(filepath.Separator) {
		selected = "."
	}
	prefixRoot, err := openNativeChildDirectory(parent, selected, 0700)
	if err != nil {
		return result, err
	}
	defer prefixRoot.Close()
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return result, err
	}
	prefixInfo, err := prefixRoot.Stat(".")
	if err != nil {
		return result, err
	}
	if live, err := os.Lstat(canonical); err != nil || !os.SameFile(live, prefixInfo) {
		return result, errNativeReleaseChanged
	}
	lib, err := openNativeChildDirectory(prefixRoot, "lib", 0700)
	if err != nil {
		return result, err
	}
	defer lib.Close()
	bin, err := openNativeChildDirectory(prefixRoot, "bin", 0700)
	if err != nil {
		return result, err
	}
	defer bin.Close()
	root, err := openNativeChildDirectory(lib, binary, 0700)
	if err != nil {
		return result, err
	}
	defer root.Close()
	control, err := root.Open(".")
	if err != nil {
		return result, err
	}
	defer control.Close()
	if _, err := root.Lstat("releases"); errors.Is(err, fs.ErrNotExist) {
		names, err := control.Readdirnames(-1)
		if err != nil {
			return result, err
		}
		for _, name := range names {
			if name != "current" && name != "install.lock" && !strings.HasPrefix(name, ".current-") {
				return result, errors.New("Native installation directory holds files that TMT did not write; refusing to use it.")
			}
		}
	}
	releases, err := openNativeChildDirectory(root, "releases", 0700)
	if err != nil {
		return result, err
	}
	releases.Close()
	lock, err := openNativeInstallLock(control)
	if err != nil {
		return result, err
	}
	defer lock.Close()

	path := filepath.Join(canonical, "bin", binary)
	confirmDirectories := func() error {
		if live, err := os.Lstat(canonical); err != nil || !os.SameFile(live, prefixInfo) {
			return errNativeReleaseChanged
		}
		for _, pinned := range []*os.Root{prefixRoot, lib, bin, root} {
			info, err := pinned.Stat(".")
			if err != nil {
				return err
			}
			live, err := os.Lstat(pinned.Name())
			if err != nil || !live.IsDir() || !os.SameFile(live, info) {
				return errNativeReleaseChanged
			}
		}
		return nil
	}
	confirm := func() error {
		if err := confirmDirectories(); err != nil {
			return err
		}
		return requireFreshExtensionSlot(filepath.Join(canonical, "lib", binary, "current"), path)
	}
	if err := confirm(); err != nil {
		return result, err
	}
	link := localExtensionCommandTarget(binary)
	finalize := func() error {
		if err := confirmDirectories(); err != nil {
			return err
		}
		if err := bin.Symlink(link, binary); err != nil {
			if !errors.Is(err, fs.ErrExist) {
				return err
			}
			got, err := bin.Readlink(binary)
			if err != nil || got != link {
				return extensionForeignCommand(path)
			}
		}
		return syncNativeDirectory(bin, ".")
	}
	result, err = publishLocalExtensionCandidate(ctx, root, control, canonical, product, binary, channel, pin, candidate, confirm, finalize, "")
	result.Fresh = result.Changed
	return result, err
}

func publishLocalExtensionCandidate(ctx context.Context, root *os.Root, control *os.File, prefix, product, binary string,
	channel release.NativeChannel, pin *string, candidate localExtensionArchive, confirm, finalize func() error, previous string) (LocalExtensionInstallation, error) {
	write := func(stage *os.Root, id string) error {
		return writeLocalExtensionStage(ctx, stage, prefix, binary, id, channel, pin, candidate)
	}
	var fingerprint [sha256.Size]byte
	verify := func(stage *os.Root) error {
		directory, err := stage.Open(".")
		if err != nil {
			return err
		}
		defer directory.Close()
		receipt, err := readExtensionReceipt(directory, prefix, filepath.Base(stage.Name()), product, binary)
		fingerprint = receipt.fingerprint
		return err
	}
	retention := nativeReleaseRetention{
		previous: previous,
		verify: func(release *os.File, id string) error {
			_, err := readExtensionReceipt(release, prefix, id, product, binary)
			return err
		},
	}
	relative, err := publishNativeStage(ctx, root, control, write, verify, confirm, finalize, retention, nil)
	if relative == "" {
		return LocalExtensionInstallation{}, err
	}
	return LocalExtensionInstallation{
		Executable: filepath.Join(prefix, "bin", binary), Version: candidate.version,
		Skills: localExtensionSkills(candidate), Changed: true,
		activeExecutable: filepath.Join(prefix, "lib", binary, relative, binary), activeReceipt: fingerprint,
	}, err
}

func localExtensionCommandTarget(binary string) string {
	return filepath.Join("..", "lib", binary, "current", binary)
}

type localExtensionSelection struct {
	prefix    string
	entries   map[string]fs.FileInfo
	receipt   installedExtensionReceipt
	releaseID string
	damage    *extensionReceiptDamage
}

func (selection *localExtensionSelection) executable(binary string) string {
	return filepath.Join(selection.prefix, "lib", binary, "releases", selection.releaseID, binary)
}

func (selection *localExtensionSelection) installation(binary string) LocalExtensionInstallation {
	return LocalExtensionInstallation{
		Executable: filepath.Join(selection.prefix, "bin", binary), Version: selection.receipt.versionText,
		Skills:           extensionSkillNames(maps.Keys(selection.receipt.fileDigests)),
		activeExecutable: selection.executable(binary), activeReceipt: selection.receipt.fingerprint,
	}
}

// observeLocalExtensionSelection verifies the installed release, and records the
// exact directory, receipt and link identities for the lock-time reread.
func observeLocalExtensionSelection(prefix, product, binary string) (*localExtensionSelection, error) {
	return observeLocalExtension(prefix, product, binary, false)
}

func observeLocalExtension(prefix, product, binary string, repair bool) (*localExtensionSelection, error) {
	return observeExtensionSlot(prefix, product, binary, extensionSlotOptions{repair: repair, missingCommandOK: repair})
}

type extensionSlotOptions struct {
	repair, missingCommandOK, missingLockOK bool
}

func observeExtensionSlot(prefix, product, binary string, options extensionSlotOptions) (*localExtensionSelection, error) {
	prefix, err := filepath.Abs(prefix)
	if err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(prefix)
	if err != nil {
		return nil, err
	}
	original, err := os.Lstat(prefix)
	if err != nil || !original.IsDir() {
		return nil, errNativeReleaseChanged
	}
	namespace := filepath.Join(canonical, "lib", binary)
	pointer := filepath.Join(namespace, "current")
	target, err := os.Readlink(pointer)
	id, ok := strings.CutPrefix(target, "releases/")
	if err != nil || !ok || !core.ValidUUID(id) {
		return nil, errors.New("Native current pointer is not an owned release.")
	}
	if options.repair && !extensionRepairLayoutSafe(canonical, binary, id) {
		return nil, errors.New("Repair refused: an installation entry has unsafe ownership, type or permissions.")
	}
	command := filepath.Join(canonical, "bin", binary)
	lock := filepath.Join(namespace, "install.lock")
	paths := []string{canonical, filepath.Dir(namespace), namespace, filepath.Dir(command),
		filepath.Join(namespace, "releases"), filepath.Join(namespace, target),
		filepath.Join(namespace, target, nativeReceiptName), lock, pointer, command}
	entries := make(map[string]fs.FileInfo, len(paths))
	for _, path := range paths {
		info, err := os.Lstat(path)
		if (options.missingCommandOK && path == command || options.missingLockOK && path == lock) && errors.Is(err, fs.ErrNotExist) {
			entries[path] = nil
			continue
		}
		if err != nil {
			return nil, err
		}
		entries[path] = info
	}
	link, err := os.Readlink(command)
	missing := options.missingCommandOK && entries[command] == nil && errors.Is(err, fs.ErrNotExist)
	if !missing && (err != nil || link != localExtensionCommandTarget(binary)) {
		return nil, extensionForeignCommand(command)
	}
	if !os.SameFile(entries[canonical], original) {
		return nil, errNativeReleaseChanged
	}
	if live, err := os.Readlink(pointer); err != nil || live != target {
		return nil, errNativeReleaseChanged
	}
	receipt, err := inspectExtensionReceipt(canonical, product)
	var damage *extensionReceiptDamage
	if err != nil && !(options.repair && errors.As(err, &damage)) {
		return nil, err
	}
	for path, expected := range entries {
		live, err := os.Lstat(path)
		if expected == nil && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || expected == nil || !os.SameFile(live, expected) {
			return nil, errNativeReleaseChanged
		}
	}
	return &localExtensionSelection{prefix: canonical, entries: entries, receipt: receipt, releaseID: id, damage: damage}, nil
}

func (selection *localExtensionSelection) matches(live *localExtensionSelection) bool {
	if live.receipt.fingerprint != selection.receipt.fingerprint || len(live.entries) != len(selection.entries) {
		return false
	}
	for entry, previous := range selection.entries {
		current, present := live.entries[entry]
		if !present || (current == nil || previous == nil) && current != previous ||
			current != nil && previous != nil && !os.SameFile(current, previous) {
			return false
		}
	}
	return true
}

func updateLocalExtension(ctx context.Context, expected *localExtensionSelection, product, binary string,
	channel release.NativeChannel, candidate localExtensionArchive) (LocalExtensionInstallation, error) {
	return activateExtensionReplacement(ctx, expected, product, binary, channel, nil, candidate, func() (bool, error) {
		return planLocalExtensionReplacement(expected.receipt, candidate)
	})
}

func activateExtensionReplacement(ctx context.Context, expected *localExtensionSelection, product, binary string,
	channel release.NativeChannel, pin *string, candidate localExtensionArchive, plan func() (bool, error)) (LocalExtensionInstallation, error) {
	var result LocalExtensionInstallation
	namespace := filepath.Join(expected.prefix, "lib", binary)
	path := filepath.Join(expected.prefix, "bin", binary)
	command := expected.entries[path]
	root, err := os.OpenRoot(expected.prefix)
	if err != nil {
		return result, err
	}
	defer root.Close()
	lib, err := openNativeChildDirectory(root, "lib", 0)
	if err != nil {
		return result, err
	}
	defer lib.Close()
	control, err := openNativeChildDirectory(lib, binary, 0)
	if err != nil {
		return result, err
	}
	defer control.Close()
	directory, err := control.Open(".")
	if err != nil {
		return result, err
	}
	defer directory.Close()
	if held, err := directory.Stat(); err != nil || !os.SameFile(held, expected.entries[namespace]) {
		return result, errNativeReleaseChanged
	}
	lockPath := filepath.Join(namespace, "install.lock")
	flags := os.O_RDWR
	if expected.entries[lockPath] == nil {
		live, err := observeExtensionSlot(expected.prefix, product, binary, extensionSlotOptions{
			missingCommandOK: command == nil, missingLockOK: true,
		})
		if err != nil || !expected.matches(live) {
			return result, errNativeReleaseChanged
		}
		flags |= os.O_CREATE | os.O_EXCL
	}
	lock, err := lockNativeInstallation(directory, flags)
	if err != nil {
		return result, err
	}
	defer lock.Close()
	held, err := lock.Stat()
	if err != nil {
		return result, err
	}
	if flags&os.O_EXCL != 0 {
		observed := *expected
		observed.entries = maps.Clone(expected.entries)
		observed.entries[lockPath] = held
		expected = &observed
	} else if !os.SameFile(held, expected.entries[lockPath]) {
		return result, errNativeReleaseChanged
	}
	confirm := func() error {
		live, err := observeExtensionSlot(expected.prefix, product, binary, extensionSlotOptions{missingCommandOK: command == nil})
		if err != nil {
			return err
		}
		if !expected.matches(live) {
			return errNativeReleaseChanged
		}
		return nil
	}
	if err := confirm(); err != nil {
		return result, err
	}
	changed, err := plan()
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	bin, err := openNativeChildDirectory(root, "bin", 0)
	if err != nil {
		return result, err
	}
	defer bin.Close()
	finalize := func() error {
		held, err := bin.Stat(".")
		if err != nil || !os.SameFile(held, expected.entries[filepath.Dir(path)]) {
			return errNativeReleaseChanged
		}
		live, err := os.Lstat(filepath.Dir(path))
		if err != nil || !os.SameFile(live, held) {
			return errNativeReleaseChanged
		}
		target := localExtensionCommandTarget(binary)
		if err := confirmExtensionLink(bin, binary, target, command); err != nil {
			return err
		}
		// Native ensure_links creates an absent leaf in place. Symlink is
		// exclusive, so an entry that arrives after the check stays intact.
		if command == nil {
			if err := bin.Symlink(target, binary); err != nil {
				return err
			}
		}
		return syncNativeDirectory(bin, ".")
	}
	if changed {
		return publishLocalExtensionCandidate(ctx, control, directory, expected.prefix, product, binary,
			channel, pin, candidate, confirm, finalize, expected.releaseID)
	}
	if err := finalize(); err != nil {
		return result, err
	}
	return expected.installation(binary), nil
}

// planLocalExtensionReplacement is the stable/alpha Preserve branch of
// native_install.rs::plan_numeric_version and its installed-target check.
func planLocalExtensionReplacement(receipt installedExtensionReceipt, candidate localExtensionArchive) (bool, error) {
	if receipt.pinned != nil && *receipt.pinned != candidate.version {
		return false, errors.New("The installation is pinned; explicitly select a version or unpin it.")
	}
	order, err := compareExtensionUpgradeVersion(receipt, candidate.version)
	if err != nil {
		return false, err
	}
	if receipt.target != candidate.target || order == 0 && !sameLocalExtensionArtifact(receipt, candidate) {
		return false, errors.New("Installed target or equal-version artifact integrity does not match.")
	}
	return order > 0, nil
}

func compareExtensionUpgradeVersion(receipt installedExtensionReceipt, text string) (int, error) {
	version, ok := parseExtensionVersion(text)
	if !ok {
		return 0, errors.New("Select a valid exact version or unpin, not both.")
	}
	order := version.Precedence(receipt.version)
	switch {
	case order < 0:
		return 0, errors.New("Native installation does not permit a version downgrade.")
	case order == 0 && text != receipt.versionText:
		return 0, errors.New("Build metadata alone cannot select a different installed release.")
	}
	return order, nil
}

func sameLocalExtensionArtifact(receipt installedExtensionReceipt, candidate localExtensionArchive) bool {
	if receipt.target != candidate.target || receipt.archiveName != candidate.name ||
		receipt.archiveSHA256 != candidate.digest || len(receipt.fileDigests) != len(candidate.files) {
		return false
	}
	for path, file := range candidate.files {
		if receipt.fileDigests[path] != fmt.Sprintf("%x", sha256.Sum256(file.body)) {
			return false
		}
	}
	return true
}

func requireFreshExtensionSlot(current, command string) error {
	if _, err := os.Lstat(command); err == nil {
		binary := filepath.Base(command)
		link, linkErr := os.Readlink(command)
		if linkErr == nil && link == localExtensionCommandTarget(binary) {
			if _, err := os.Lstat(current); err == nil {
				return &LocalExtensionSlotConflict{message: "The extension already has an activation. Fresh local installation requires an unused product slot."}
			}
		}
		return extensionForeignCommand(command)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(current); err == nil {
		product := strings.TrimPrefix(filepath.Base(command), "tmt-")
		return &LocalExtensionSlotConflict{message: fmt.Sprintf("%s has an activation but no command link. Finish removal with: %s extension rm %s --yes",
			product, flavor.Binary, product)}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func extensionForeignCommand(path string) error {
	return &LocalExtensionSlotConflict{message: fmt.Sprintf("Refusing to replace %s. Remove it using its original package manager or choose another prefix.", path)}
}

// The requested prefix leaf must be a real directory. Native permits aliases
// in its ancestors, and syncs the parent of each ancestor it creates.
func createNativePrefixAncestors(path string) error {
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return nil
		}
		return errors.New("Native installation directory is occupied by another entry.")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(path)
	if err := createNativePrefixAncestors(parent); err != nil {
		return err
	}
	// An ancestor of the prefix is not TMT's own: native makes a missing one
	// with fs::create_dir_all, the process default mode (publication.rs
	// :491-506). 0755 less the umask is that under the usual umask; the
	// prefix itself and what is inside it are made 0700 by their own callers.
	if err := os.Mkdir(path, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	directory, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func writeLocalExtensionStage(ctx context.Context, stage *os.Root, prefix, binary, id string, channel release.NativeChannel,
	pin *string, candidate localExtensionArchive) error {
	pinned, err := json.Marshal(pin)
	if err != nil {
		return err
	}
	source := jsontext.Value(`"local-archive"`)
	if candidate.provenance != nil {
		source, err = nativePublishedReceiptSource(*candidate.provenance)
		if err != nil {
			return err
		}
	}

	receipt := struct {
		nativeInstallReceipt
		RequiresCLI string `json:"requires_cli,omitempty"`
	}{
		nativeInstallReceipt: nativeInstallReceipt{
			SchemaVersion: 1, ReleaseID: id, Prefix: prefix, Version: candidate.version, Channel: channel,
			PinnedVersion: pinned, Archive: candidate.name, ArchiveSHA256: candidate.digest,
			Target: candidate.target, FileSHA256: make(map[string]string, len(candidate.files)), Source: source,
		},
		RequiresCLI: candidate.requiresCLI,
	}
	order := extensionRequiredFiles(binary)
	if _, declared := candidate.files[extensionUsesFile]; declared {
		order = append(order, extensionUsesFile)
	}
	for _, name := range slices.Sorted(maps.Keys(candidate.files)) {
		if strings.Contains(name, "/") {
			order = append(order, name)
		}
	}
	for _, name := range order {
		if err := ctx.Err(); err != nil {
			return err
		}
		if directory := filepath.Dir(name); directory != "." {
			if err := stage.MkdirAll(directory, 0755); err != nil {
				return err
			}
		}
		file := candidate.files[name]
		mode := fs.FileMode(0644)
		if name == binary {
			mode = 0755
		}
		if err := writeStagedNativeFile(stage, name, file.body, mode); err != nil {
			return err
		}
		receipt.FileSHA256[name] = fmt.Sprintf("%x", sha256.Sum256(file.body))
	}
	body, err := json.Marshal(receipt, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	return writeStagedNativeFile(stage, nativeReceiptName, body, 0600)
}

func localExtensionSkills(candidate localExtensionArchive) []string {
	return extensionSkillNames(maps.Keys(candidate.files))
}

func extensionSkillNames(paths iter.Seq[string]) []string {
	names := []string{}
	for path := range paths {
		rest, ok := strings.CutPrefix(path, "skills/")
		if name, file, found := strings.Cut(rest, "/"); ok && found && file == "SKILL.md" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
