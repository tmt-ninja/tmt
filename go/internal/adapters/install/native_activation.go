package install

import (
	"context"
	"crypto/sha256"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var errNativeReleaseChanged = errors.New("Native current release changed during installation.")

type NativeActivation struct {
	ActiveExecutable string
	State            release.NativeInstalledVersion
	Changed          bool
}

// ActivateNativeUpgrade publishes a verified release into the current Go
// installation. No stage or command link is touched before the write fence.
func ActivateNativeUpgrade(ctx context.Context, current NativeInstallation, selection release.NativeUpgradeSelection, candidate release.NativeCandidate, observe func(release.NativeProgress)) (NativeActivation, error) {
	if flavor.Trial {
		return NativeActivation{}, ErrTrialInstallation
	}
	evidence, files := candidate.VerifiedPayload()
	return activateNativeRelease(ctx, current, selection, evidence, files, observe)
}

func activateNativeRelease(ctx context.Context, current NativeInstallation, selection release.NativeUpgradeSelection, evidence release.NativeReleaseEvidence, files map[string][]byte, observe func(release.NativeProgress)) (NativeActivation, error) {
	if evidence.Target != current.Target() || !nativeInstallDigest(evidence.ArchiveSHA256) ||
		!nativeInstallDigest(evidence.ManifestSHA256) || evidence.ReleaseID == 0 || evidence.Channel != selection.Channel ||
		len(files["tmt"]) == 0 {
		return NativeActivation{}, errors.New("Native activation requires a verified release matching the installed target and selected channel.")
	}
	next, err := selection.Plan(current.State(), evidence.Version)
	if err != nil {
		return NativeActivation{}, err
	}
	if selection.SkippedPinned || next.Version != evidence.Version {
		return NativeActivation{ActiveExecutable: current.Executable(), State: current.State()}, nil
	}
	sameVersion := next.Version == current.State().Version
	if sameVersion && evidence.ArchiveSHA256 != current.receipt.ArchiveSHA256 {
		return NativeActivation{}, errors.New("The installed version matches, but its release archive differs. Refusing replacement.")
	}
	if current.RequiresLayoutMove() {
		if flavor.Trial {
			return NativeActivation{}, ErrTrialInstallation
		}
		if sameVersion && (evidence.ArchiveName != current.receipt.Archive || !equalFormerNativePayload(current.receipt, files)) {
			return NativeActivation{}, errors.New("The installed version matches, but its release files differ. Refusing replacement.")
		}
		return publishNativeMove(ctx, current, next, evidence, files, observe)
	}
	unchanged := NativeActivation{ActiveExecutable: current.Executable(), State: current.State()}
	if next == current.State() {
		return unchanged, confirmNativeCurrent(current)
	}
	return publishNativeRelease(ctx, current, next, evidence, files, observe)
}

func equalFormerNativePayload(receipt nativeInstallReceipt, files map[string][]byte) bool {
	hashes := make(map[string]string, len(files))
	for name, body := range files {
		hashes[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	return maps.Equal(hashes, receipt.FileSHA256)
}

func confirmNativeCurrent(before NativeInstallation) error {
	observed, err := ReadNativeInstallation(before.Executable())
	if err != nil {
		return err
	}
	return confirmNativeReceipt(before, observed)
}

func confirmNativeReceipt(before, observed NativeInstallation) error {
	if observed.executable != before.executable || observed.releaseID != before.releaseID ||
		!reflect.DeepEqual(observed.receipt, before.receipt) {
		return errNativeReleaseChanged
	}
	return nil
}

func publishNativeRelease(ctx context.Context, current NativeInstallation, next release.NativeInstalledVersion, evidence release.NativeReleaseEvidence, files map[string][]byte, observe func(release.NativeProgress)) (_ NativeActivation, err error) {
	if err := confirmNativeCurrent(current); err != nil {
		return NativeActivation{}, err
	}
	root, err := os.OpenRoot(current.root)
	if err != nil {
		return NativeActivation{}, err
	}
	defer root.Close()
	directory, err := root.Open(".")
	if err != nil {
		return NativeActivation{}, err
	}
	defer directory.Close()
	lock, err := openNativeInstallLock(directory)
	if err != nil {
		return NativeActivation{}, err
	}
	defer lock.Close()
	if err := confirmNativeCurrent(current); err != nil {
		return NativeActivation{}, err
	}
	return publishNativePayload(ctx, root, directory, current, next, evidence, files, observe,
		func() error { return confirmNativeCurrent(current) }, nil)
}

func publishNativePayload(ctx context.Context, root *os.Root, directory *os.File, current NativeInstallation,
	next release.NativeInstalledVersion, evidence release.NativeReleaseEvidence, files map[string][]byte,
	observe func(release.NativeProgress), confirm, finalize func() error) (_ NativeActivation, err error) {
	if err := ctx.Err(); err != nil {
		return NativeActivation{}, err
	}
	if observe != nil {
		observe(release.NativeProgress{Kind: "activating"})
	}

	id := installUUID()
	relative := filepath.Join("releases", id)
	if err := root.Mkdir(relative, 0700); err != nil {
		return NativeActivation{}, err
	}
	var activated, ownsPointer bool
	pointer := ".current-" + id
	defer func() {
		if !activated {
			if ownsPointer {
				err = errors.Join(err, root.Remove(pointer))
			}
			err = errors.Join(err, root.RemoveAll(relative))
		}
	}()
	stage, err := root.OpenRoot(relative)
	if err != nil {
		return NativeActivation{}, err
	}
	defer stage.Close()
	receipt, err := stagedNativeReceipt(current, next, id, evidence)
	if err != nil {
		return NativeActivation{}, err
	}
	for name, body := range files {
		if err := ctx.Err(); err != nil {
			return NativeActivation{}, err
		}
		mode := fs.FileMode(0644)
		switch name {
		case "tmt":
			name, mode = flavor.Binary, 0755
		case "tmt-driver-herdr":
			mode = 0755
		case "LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt":
		default:
			return NativeActivation{}, errors.New("Unknown staged native release file.")
		}
		if err := writeStagedNativeFile(stage, name, body, mode); err != nil {
			return NativeActivation{}, err
		}
		receipt.FileSHA256[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return NativeActivation{}, err
	}
	if err := writeStagedNativeFile(stage, nativeReceiptName, body, 0600); err != nil {
		return NativeActivation{}, err
	}
	if err := syncNativeDirectory(stage, "."); err != nil {
		return NativeActivation{}, err
	}
	if err := syncNativeDirectory(root, "releases"); err != nil {
		return NativeActivation{}, err
	}
	if err := root.Symlink(relative, pointer); err != nil {
		return NativeActivation{}, err
	}
	ownsPointer = true
	staged, err := stage.Open(".")
	if err != nil {
		return NativeActivation{}, err
	}
	defer staged.Close()
	if err := verifyNativeInstallInventory(staged, receipt); err != nil {
		return NativeActivation{}, err
	}
	if err := confirmNativeDirectory(directory, root.Name()); err != nil {
		return NativeActivation{}, err
	}
	if err := confirm(); err != nil {
		return NativeActivation{}, err
	}
	if err := ctx.Err(); err != nil {
		return NativeActivation{}, err
	}
	if err := root.Rename(pointer, "current"); err != nil {
		return NativeActivation{}, err
	}
	activated = true
	result := NativeActivation{ActiveExecutable: filepath.Join(root.Name(), relative, flavor.Binary), State: next, Changed: true}
	if err := directory.Sync(); err != nil {
		return result, fmt.Errorf("release activated, but installation durability could not be confirmed: %w", err)
	}
	if finalize != nil {
		if err := finalize(); err != nil {
			return result, fmt.Errorf("release activated, but installation finalization failed: %w", err)
		}
	}
	if observe != nil {
		observe(release.NativeProgress{Kind: "activated"})
	}
	return result, nil
}

func stagedNativeReceipt(current NativeInstallation, state release.NativeInstalledVersion, id string, evidence release.NativeReleaseEvidence) (nativeInstallReceipt, error) {
	var pin *string
	if state.PinnedVersion != "" {
		pin = &state.PinnedVersion
	}
	pinned, err := json.Marshal(pin)
	if err != nil {
		return nativeInstallReceipt{}, err
	}
	source, err := json.Marshal(nativeInstallSource{
		Kind: "github-release", Repository: "tmt-ninja/tmt", ReleaseID: evidence.ReleaseID, ManifestSHA256: evidence.ManifestSHA256,
	})
	if err != nil {
		return nativeInstallReceipt{}, err
	}
	return nativeInstallReceipt{
		SchemaVersion: 1, ReleaseID: id, Prefix: current.receipt.Prefix, Version: state.Version, Channel: state.Channel,
		PinnedVersion: pinned, Archive: evidence.ArchiveName, ArchiveSHA256: evidence.ArchiveSHA256,
		Target: evidence.Target, FileSHA256: make(map[string]string), Source: source,
	}, nil
}

func writeStagedNativeFile(root *os.Root, name string, payload []byte, mode fs.FileMode) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(payload); err != nil {
		return err
	}
	if err := file.Chmod(mode); err != nil {
		return err
	}
	return file.Sync()
}

func syncNativeDirectory(root *os.Root, name string) error {
	directory, err := root.Open(name)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func openNativeInstallLock(directory *os.File) (*os.File, error) {
	lock, err := sys.OpenEntryNoFollow(directory, "install.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	info, err := lock.Stat()
	if err == nil && (!info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info)) {
		err = errors.New("Publication lock is not a regular file owned by the current user.")
	}
	if err == nil {
		held, lockErr := sys.TryLockExclusive(lock)
		err = lockErr
		if err == nil && !held {
			err = errors.New("Cannot acquire publication lock; another installer may be running.")
		}
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}
