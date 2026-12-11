//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

var errLegacyHandoffChanged = errors.New("The installed release or pin changed while downloading. Retry from the active executable.")

// InstallLegacyNativeHandoff serves the published transfer from a legacy
// updater without moving or retiring its installation namespace.
func InstallLegacyNativeHandoff(ctx context.Context, input []byte) (*NativeHandoffInstallation, error) {
	request, err := decodePublishedNativeHandoff(input, nativeLegacyHandoffVersion)
	if err != nil {
		return nil, err
	}
	candidate, err := request.verifyTransfer()
	if err != nil {
		return nil, err
	}
	evidence, files := candidate.VerifiedPayload()
	if err := release.CheckNativeCLIExecutable(bytes.NewReader(files["tmt"])); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	requested := filepath.Clean(request.Prefix)
	if err := requireNativeDirectories(requested); err != nil {
		return nil, err
	}
	prefix, err := filepath.EvalSymlinks(requested)
	if err != nil {
		return nil, err
	}
	former, err := legacyNativeHandoffRoot(prefix)
	if err != nil {
		return nil, err
	}
	current, err := readLegacyHandoffInstallation(prefix, former, request.ExpectedCurrent)
	if err != nil {
		return nil, err
	}
	selection, err := request.selection(current.State())
	if err != nil {
		return nil, err
	}
	next, err := selection.Plan(current.State(), evidence.Version)
	if err != nil {
		return nil, err
	}
	if evidence.Target != current.Target() || evidence.Version == current.State().Version &&
		(evidence.ArchiveName != current.receipt.Archive || evidence.ArchiveSHA256 != current.receipt.ArchiveSHA256 ||
			!equalNativePayload(current.receipt, files)) {
		return nil, errors.New("Installed target or equal-version artifact integrity does not match.")
	}

	var activation NativeActivation
	switch {
	case former != "":
		activation, err = publishLegacyFormerLayout(ctx, current, next, evidence, files)
	case next == current.State():
		err = repairNativeMoveLinks(ctx, current)
		if err == nil {
			activation = NativeActivation{ActiveExecutable: current.Executable(), State: next}
		}
	default:
		activation, err = publishNativeRelease(ctx, current, next, evidence, files, nil, true)
	}
	if activation.ActiveExecutable == "" {
		return nil, err
	}
	return &NativeHandoffInstallation{
		Executable: current.Launcher(), ActiveExecutable: activation.ActiveExecutable,
		Version: activation.State.Version, Changed: activation.Changed,
	}, err
}

func readLegacyHandoffInstallation(prefix, former, expected string) (NativeInstallation, error) {
	if former != "" {
		current, err := readRetainedNativeInstallation(former)
		if err != nil {
			return NativeInstallation{}, err
		}
		if current == nil || current.Prefix() != prefix || current.releaseID != expected {
			return NativeInstallation{}, errLegacyHandoffChanged
		}
		return *current, nil
	}
	pointer := filepath.Join(prefix, "lib", "tmt", "current")
	target, err := os.Readlink(pointer)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return NativeInstallation{}, errLegacyHandoffChanged
	case err != nil:
		return NativeInstallation{}, err
	case target != filepath.Join("releases", expected):
		return NativeInstallation{}, errLegacyHandoffChanged
	}
	current, err := InspectNativeInstallation(filepath.Join(pointer, "tmt"))
	if err == nil && (current.RequiresLayoutMove() || current.Prefix() != prefix || current.releaseID != expected) {
		err = errLegacyHandoffChanged
	}
	return current, err
}

func publishLegacyFormerLayout(ctx context.Context, current NativeInstallation, next release.NativeInstalledVersion,
	evidence release.NativeReleaseEvidence, files map[string][]byte,
) (NativeActivation, error) {
	prefix := current.Prefix()
	if err := checkNativeInspectionLinks(prefix, false); err != nil {
		return NativeActivation{}, err
	}
	directory, lock, err := lockNativeNamespace(current.root)
	if err != nil {
		return NativeActivation{}, err
	}
	defer directory.Close()
	defer lock.Close()

	confirm := func() error {
		if err := confirmNativeDirectory(directory, current.root); err != nil {
			return err
		}
		former, err := legacyNativeHandoffRoot(prefix)
		if err != nil {
			return err
		}
		if former != current.root {
			return errLegacyHandoffChanged
		}
		observed, err := readLegacyHandoffInstallation(prefix, former, current.releaseID)
		if err != nil {
			return err
		}
		if err := confirmNativeReceipt(current, observed); err != nil {
			return errLegacyHandoffChanged
		}
		return checkNativeInspectionLinks(prefix, false)
	}
	if err := confirm(); err != nil {
		return NativeActivation{}, err
	}
	if err := ctx.Err(); err != nil {
		return NativeActivation{}, err
	}
	finalize := func() error { return ensureLegacyNativeLinks(prefix) }
	if next == current.State() {
		if err := finalize(); err != nil {
			return NativeActivation{}, err
		}
		return NativeActivation{ActiveExecutable: current.Executable(), State: next}, nil
	}
	root, err := os.OpenRoot(current.root)
	if err != nil {
		return NativeActivation{}, err
	}
	defer root.Close()
	pinned, err := directory.Stat()
	if err != nil {
		return NativeActivation{}, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(pinned, actual) {
		return NativeActivation{}, errLegacyHandoffChanged
	}
	return publishNativePayload(ctx, root, directory, current, next, evidence, files, nil,
		confirm, finalize, nativePredecessorRetention(current))
}

func ensureLegacyNativeLinks(prefix string) error {
	binPath := filepath.Join(prefix, "bin")
	bin, err := os.OpenRoot(binPath)
	if err != nil {
		return err
	}
	defer bin.Close()
	directory, err := bin.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := confirmNativeDirectory(directory, binPath); err != nil {
		return err
	}
	names := []string{"tmt", "tmux-team"}
	target := nativeFormerLinkTarget()
	for _, name := range names {
		if err := checkNativeCommandLink(filepath.Join(binPath, name), target); err != nil {
			return err
		}
	}
	for _, name := range names {
		got, err := bin.Readlink(name)
		if errors.Is(err, fs.ErrNotExist) {
			err := bin.Symlink(target, name)
			if err == nil {
				continue
			}
			if !errors.Is(err, fs.ErrExist) {
				return err
			}
			got, err = bin.Readlink(name)
		}
		if err != nil || got != target {
			return errLegacyHandoffChanged
		}
	}
	return directory.Sync()
}
