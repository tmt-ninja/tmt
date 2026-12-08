package install

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var errNativeReleaseChanged = errors.New("Native current release changed during installation.")

// errNativeEqualVersionIntegrity is native activate's refusal of a candidate
// for another target, or of other bytes at the installed version.
var errNativeEqualVersionIntegrity = errors.New("Installed target or equal-version artifact integrity does not match.")

// nativeExpectedReleaseChanged is native activate's answer when the release
// the updater expected is no longer the current one (native_install/mod.rs
// :352-356). It is still a changed release to errors.Is.
type nativeExpectedReleaseChanged struct{}

func (nativeExpectedReleaseChanged) Error() string {
	return "The installed release or pin changed while downloading. Retry from the active executable."
}
func (nativeExpectedReleaseChanged) Is(target error) bool { return target == errNativeReleaseChanged }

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
	// Native activate has one text for an installed target or an equal
	// version that the candidate does not match (native_install/mod.rs
	// :373-386); the other conditions here are Go's own.
	if evidence.Target != current.Target() {
		return NativeActivation{}, errNativeEqualVersionIntegrity
	}
	if !nativeInstallDigest(evidence.ArchiveSHA256) ||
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
		return NativeActivation{}, errNativeEqualVersionIntegrity
	}
	if current.RequiresLayoutMove() {
		if flavor.Trial {
			return NativeActivation{}, ErrTrialInstallation
		}
		if sameVersion && (evidence.ArchiveName != current.receipt.Archive || !equalNativePayload(current.receipt, files)) {
			return NativeActivation{}, errNativeEqualVersionIntegrity
		}
		return publishNativeMove(ctx, current, next, evidence, files, observe)
	}
	unchanged := NativeActivation{ActiveExecutable: current.Executable(), State: current.State()}
	if next == current.State() {
		return unchanged, confirmNativeCurrent(current)
	}
	return publishNativeRelease(ctx, current, next, evidence, files, observe, false)
}

func equalNativePayload(receipt nativeInstallReceipt, files map[string][]byte) bool {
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

func publishNativeRelease(ctx context.Context, current NativeInstallation, next release.NativeInstalledVersion, evidence release.NativeReleaseEvidence,
	files map[string][]byte, observe func(release.NativeProgress), legacyCaller bool,
) (_ NativeActivation, err error) {
	confirm := func() error { return confirmNativeCurrent(current) }
	var finalize func() error
	if legacyCaller {
		confirm = current.ConfirmActive
		finalize = func() error { return finalizeNativeMove(current.receipt.Prefix) }
	} else if flavor.NativeCompatible && !flavor.Trial {
		// The trial build refuses every upgrade before it reaches a publish.
		confirm, finalize = nativePublishLinks(current.receipt.Prefix, confirm)
	}
	if err := confirm(); err != nil {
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
	if err := confirm(); err != nil {
		return NativeActivation{}, err
	}
	former := filepath.Join(current.receipt.Prefix, "lib", "tmux-team")
	formerDirectory, formerLock, err := lockRetainedNativeLayout(current.receipt.Prefix, former)
	if err != nil {
		return NativeActivation{}, err
	}
	if formerDirectory != nil {
		defer formerDirectory.Close()
	}
	retention := nativePredecessorRetention(current)
	result, err := publishNativePayload(ctx, root, directory, current, next, evidence, files, observe,
		confirm, finalize, retention)
	if formerLock != nil {
		_ = formerLock.Close()
		if !legacyCaller && err == nil && result.Changed {
			id := filepath.Base(filepath.Dir(result.ActiveExecutable))
			_ = retireNativeFormerLayout(root, current.receipt.Prefix, former, id, formerDirectory, retention.verify)
		}
	}
	return result, err
}

// nativePublishLinks gives the ordinary publish native's command links
// (publication.rs check_links before activation, ensure_links after it, on
// every publish): a foreign command file refuses before anything is
// activated; afterwards a missing link is created and one that still names
// the former installation is retargeted, then bin is synced. Only the merged
// build that can upgrade: the isolated flavor owns one link and no former
// installation, and the trial build never publishes.
//
// finalizeNativeMove requires bin to be a real directory. That cannot fail
// here for an installation that was fine before: the confirm wrapped below is
// confirmNativeCurrent, whose reader (checkNativeLauncher) already refuses a
// prefix whose bin is a link, before the stage and again before the pointer
// moves. Native refuses a linked bin as well: Layout's directory rule
// (publication.rs :60-75, used by existing_identity :103-115 and open_product
// :163) reads bin without following a link.
func nativePublishLinks(prefix string, confirm func() error) (check, finalize func() error) {
	check = func() error {
		if err := confirm(); err != nil {
			return err
		}
		return checkNativeInspectionLinks(prefix, true)
	}
	return check, func() error { return finalizeNativeMove(prefix) }
}

func nativePredecessorRetention(current NativeInstallation) nativeReleaseRetention {
	return nativeReleaseRetention{
		previous: current.releaseID,
		verify: func(dir *os.File, id string) error {
			receipt, err := readNativeInstallReceipt(dir, current.receipt.Prefix, id)
			if err != nil {
				return err
			}
			if _, err := receipt.state(); err != nil {
				return err
			}
			// Like Receipt::read_product, verify inventory and hashes
			// regardless of the retained executable's implementation.
			return verifyNativeInstallPayload(dir, receipt, false)
		},
	}
}

type nativeReleaseRetention struct {
	previous string
	verify   func(*os.File, string) error
}

// pruneNativeReleases runs after finalization with install.lock still held.
// The active and exact predecessor remain available regardless of age.
func pruneNativeReleases(root *os.Root, active, previous string, verify func(*os.File, string) error) error {
	if flavor.Trial {
		return nil
	}
	if err := checkNativeActiveRelease(root, active, verify); err != nil {
		return err
	}
	info, err := root.Lstat("releases")
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("Release inventory is not a directory.")
	}
	if info.Mode().Perm()&0400 == 0 {
		return fs.ErrPermission
	}
	releases, err := openNativeChildDirectory(root, "releases", 0)
	if err != nil {
		return err
	}
	defer releases.Close()
	inventory, err := releases.Open(".")
	if err != nil {
		return err
	}
	defer inventory.Close()
	for {
		names, err := inventory.Readdirnames(1)
		if errors.Is(err, io.EOF) {
			return inventory.Sync()
		}
		if err != nil {
			return err
		}
		id := names[0]
		if !core.ValidUUID(id) || id == active || id == previous {
			continue
		}
		entry, err := releases.Lstat(id)
		if err != nil {
			return err
		}
		if !entry.IsDir() || verifyNativeReleaseDirectory(releases, id, id, verify) != nil {
			continue
		}
		if !sameNativeStageEntry(root, "releases", info) || !sameNativeStageEntry(releases, id, entry) {
			return errNativeReleaseChanged
		}
		if err := releases.RemoveAll(id); err != nil {
			return err
		}
	}
}

func checkNativeActiveRelease(root *os.Root, active string, verify func(*os.File, string) error) error {
	target, err := root.Readlink("current")
	if err != nil {
		return err
	}
	if !core.ValidUUID(active) || target != filepath.Join("releases", active) {
		return errors.New("Native current release changed before retention.")
	}
	return verifyNativeReleaseDirectory(root, target, active, verify)
}

func verifyNativeReleaseDirectory(parent *os.Root, path, id string, verify func(*os.File, string) error) error {
	release, err := openNativeChildDirectory(parent, path, 0)
	if err != nil {
		return err
	}
	defer release.Close()
	directory, err := release.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	return verify(directory, id)
}

func publishNativePayload(ctx context.Context, root *os.Root, directory *os.File, current NativeInstallation,
	next release.NativeInstalledVersion, evidence release.NativeReleaseEvidence, files map[string][]byte,
	observe func(release.NativeProgress), confirm, finalize func() error, retention nativeReleaseRetention) (NativeActivation, error) {
	return publishNativePayloadWithReceipt(ctx, root, directory, next, files, func(id string) (nativeInstallReceipt, error) {
		return stagedNativeReceipt(current, next, id, evidence)
	}, observe, confirm, finalize, retention)
}

func publishNativePayloadWithReceipt(ctx context.Context, root *os.Root, directory *os.File, next release.NativeInstalledVersion,
	files map[string][]byte, makeReceipt func(string) (nativeInstallReceipt, error),
	observe func(release.NativeProgress), confirm, finalize func() error, retention nativeReleaseRetention) (NativeActivation, error) {
	var receipt nativeInstallReceipt
	write := func(stage *os.Root, id string) error {
		var err error
		receipt, err = makeReceipt(id)
		if err != nil {
			return err
		}
		for name, body := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			mode := fs.FileMode(0644)
			switch name {
			case "tmt":
				name, mode = flavor.Binary, 0755
			case "tmt-driver-herdr":
				mode = 0755
			case "LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt":
				// Native publishes every file but the executable and its
				// companions 0644, whatever the archive's mode bits say
				// (publication.rs :381-407).
			default:
				return errors.New("Unknown staged native release file.")
			}
			if err := writeStagedNativeFile(stage, name, body, mode); err != nil {
				return err
			}
			receipt.FileSHA256[name] = fmt.Sprintf("%x", sha256.Sum256(body))
		}
		body, err := json.Marshal(receipt, json.Deterministic(true), jsontext.WithIndent("  "))
		if err != nil {
			return err
		}
		return writeStagedNativeFile(stage, nativeReceiptName, body, 0600)
	}
	verify := func(stage *os.Root) error {
		staged, err := stage.Open(".")
		if err != nil {
			return err
		}
		defer staged.Close()
		return verifyNativeInstallInventory(staged, receipt)
	}
	relative, err := publishNativeStage(ctx, root, directory, write, verify, confirm, finalize, retention, observe)
	if relative == "" {
		return NativeActivation{}, err
	}
	return NativeActivation{ActiveExecutable: filepath.Join(root.Name(), relative, flavor.Binary), State: next, Changed: true}, err
}

// publishNativeStage owns the common release-directory and current-pointer
// transaction. A nonempty return path means activation already happened.
func publishNativeStage(ctx context.Context, root *os.Root, directory *os.File,
	write func(*os.Root, string) error, verify func(*os.Root) error, confirm, finalize func() error,
	retention nativeReleaseRetention, observe func(release.NativeProgress)) (_ string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if observe != nil {
		observe(release.NativeProgress{Kind: "activating"})
	}

	releases, err := openNativeChildDirectory(root, "releases", 0)
	if err != nil {
		return "", err
	}
	defer releases.Close()
	releasesInfo, err := releases.Stat(".")
	if err != nil {
		return "", err
	}
	id := installUUID()
	relative := filepath.Join("releases", id)
	if err := releases.Mkdir(id, 0700); err != nil {
		return "", err
	}
	stageInfo, err := releases.Lstat(id)
	if err != nil || !stageInfo.IsDir() {
		return "", errNativeReleaseChanged
	}
	pointer := ".current-" + id
	var pointerInfo fs.FileInfo
	activated := false
	defer func() {
		if !activated {
			// Both are attempted; the pointer's failure is reported first
			// (publication.rs :455-474).
			var pointerCleanup, stageCleanup error
			if sameNativeStageEntry(root, pointer, pointerInfo) {
				pointerCleanup = root.Remove(pointer)
			}
			if sameNativeStageEntry(releases, id, stageInfo) {
				stageCleanup = releases.RemoveAll(id)
			}
			if pointerCleanup == nil {
				pointerCleanup = stageCleanup
			}
			err = nativePublishCleanup(err, pointerCleanup)
		}
	}()
	stage, err := releases.OpenRoot(id)
	if err != nil {
		return "", err
	}
	defer stage.Close()
	opened, err := stage.Stat(".")
	if err != nil || !os.SameFile(opened, stageInfo) {
		return "", errNativeReleaseChanged
	}
	if err := write(stage, id); err != nil {
		return "", err
	}
	if err := syncNativeDirectory(stage, "."); err != nil {
		return "", err
	}
	if err := syncNativeDirectory(releases, "."); err != nil {
		return "", err
	}
	if err := root.Symlink(relative, pointer); err != nil {
		return "", err
	}
	pointerInfo, err = root.Lstat(pointer)
	if err != nil {
		return "", err
	}
	if verify != nil {
		if err := verify(stage); err != nil {
			return "", err
		}
	}
	if err := confirmNativeDirectory(directory, root.Name()); err != nil {
		return "", err
	}
	if err := confirm(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	target, err := root.Readlink(pointer)
	if err != nil || target != relative ||
		!sameNativeStageEntry(root, pointer, pointerInfo) || !sameNativeStageEntry(root, "releases", releasesInfo) ||
		!sameNativeStageEntry(releases, id, stageInfo) {
		return "", errNativeReleaseChanged
	}
	if err := root.Rename(pointer, "current"); err != nil {
		return "", err
	}
	activated = true
	if err := directory.Sync(); err != nil {
		return relative, nativeActivatedError{err}
	}
	if finalize != nil {
		if err := finalize(); err != nil {
			return relative, nativeActivatedError{err}
		}
	}
	if retention.previous != "" {
		_ = pruneNativeReleases(root, id, retention.previous, retention.verify)
	}
	if observe != nil {
		observe(release.NativeProgress{Kind: "activated"})
	}
	return relative, nil
}

func sameNativeStageEntry(root *os.Root, path string, expected fs.FileInfo) bool {
	if expected == nil {
		return false
	}
	got, err := root.Lstat(path)
	return err == nil && os.SameFile(got, expected)
}

// openNativeChildDirectory opens a real directory relative to a pinned root.
// A nonzero mode creates a missing child and syncs its parent.
func openNativeChildDirectory(root *os.Root, name string, mode fs.FileMode) (*os.Root, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && mode != 0 {
		if err := root.Mkdir(name, mode); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if err := syncNativeDirectory(root, "."); err != nil {
			return nil, err
		}
		info, err = root.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("Native installation directory is occupied by another entry.")
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	pinned, err := child.Stat(".")
	if err != nil || !os.SameFile(pinned, info) || !sameNativeStageEntry(root, name, info) {
		child.Close()
		return nil, errNativeReleaseChanged
	}
	return child, nil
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
	source, err := nativePublishedReceiptSource(evidence)
	if err != nil {
		return nativeInstallReceipt{}, err
	}
	return nativeInstallReceipt{
		SchemaVersion: 1, ReleaseID: id, Prefix: current.receipt.Prefix, Version: state.Version, Channel: state.Channel,
		PinnedVersion: pinned, Archive: evidence.ArchiveName, ArchiveSHA256: evidence.ArchiveSHA256,
		Target: evidence.Target, FileSHA256: make(map[string]string), Source: source,
	}, nil
}

func nativePublishedReceiptSource(evidence release.NativeReleaseEvidence) ([]byte, error) {
	return json.Marshal(nativeInstallSource{
		Kind: "github-release", Repository: "tmt-ninja/tmt", ReleaseID: evidence.ReleaseID, ManifestSHA256: evidence.ManifestSHA256,
	})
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
	return lockNativeInstallation(directory, os.O_CREATE|os.O_RDWR)
}

func lockNativeInstallation(directory *os.File, flags int) (*os.File, error) {
	lock, err := sys.OpenEntryNoFollow(directory, "install.lock", flags, 0600)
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

// nativePublishCleanup is native's report of a failed publish whose own
// staging could not be removed.
func nativePublishCleanup(outcome, cleanup error) error {
	switch {
	case cleanup == nil:
		return outcome
	case outcome == nil:
		return fmt.Errorf("Native installation failed; owned staging cleanup failed: %w", cleanup)
	}
	return fmt.Errorf("%w; owned staging cleanup failed: %w", outcome, cleanup)
}

// nativeActivatedError is native publication.rs ActivatedError: any failure
// after the current pointer moved, the root directory's sync as well as
// finalization, is reported with this one text.
type nativeActivatedError struct{ cause error }

func (e nativeActivatedError) Error() string {
	return "Release activated, but installation finalization failed; retry to repair command links: " + e.cause.Error()
}
func (e nativeActivatedError) Unwrap() error { return e.cause }
