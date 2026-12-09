package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const nativeReceiptName = "receipt.json"
const nativeReceiptLimit = 256 << 10

// Native's CLI limit includes room for the two bounded PR schema closures.
const nativePRReceiptLimit = 275456
const nativeInstalledFileLimit = 128 << 20

var errNativeUpgradeUnmanaged = errors.New("This executable is not a managed native installation. Use its original package manager (for example brew upgrade tmux-team), or install the official native release into a separate prefix. Do not overwrite npm/pnpm/brew files.")
var errNativeUpgradeInactive = errors.New("This executable is not the active managed release. Run the current native installation, or update using its original package manager.")

type nativeInstallReceipt struct {
	SchemaVersion uint64                `json:"schema_version"`
	ReleaseID     string                `json:"release_id"`
	Prefix        string                `json:"prefix"`
	Version       string                `json:"version"`
	Channel       release.NativeChannel `json:"channel"`
	PinnedVersion jsontext.Value        `json:"pinned_version"`
	Archive       string                `json:"archive"`
	ArchiveSHA256 string                `json:"archive_sha256"`
	Target        string                `json:"target"`
	FileSHA256    map[string]string     `json:"file_sha256"`
	Source        jsontext.Value        `json:"source"`
}

type nativeInstallSource struct {
	Kind           string `json:"kind"`
	Repository     string `json:"repository"`
	ReleaseID      uint64 `json:"release_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

// decodeNativeReleaseSource reads a receipt's published-release provenance.
// The repository is native official_repository (native_install/mod.rs
// :111-125): the current name, the previous one, and the older organization
// name that historical receipts still carry. Reading only: every new receipt
// is written with the current name. PR provenance admits the first two only
// (native current_or_previous_repository) and has its own readers.
func decodeNativeReleaseSource(raw []byte) (nativeInstallSource, bool) {
	var source nativeInstallSource
	if err := json.Unmarshal(raw, &source, json.RejectUnknownMembers(true)); err != nil || source.Kind != "github-release" ||
		(source.Repository != "tmt-ninja/tmt" && source.Repository != "pj-tmt/tmt" && source.Repository != "wkh237/tmt") ||
		source.ReleaseID == 0 || !nativeInstallDigest(source.ManifestSHA256) {
		return nativeInstallSource{}, false
	}
	return source, true
}

type NativeInstallation struct {
	executable string
	root       string
	releaseID  string
	receipt    nativeInstallReceipt
	state      release.NativeInstalledVersion
}

func (i NativeInstallation) State() release.NativeInstalledVersion { return i.state }

func (i NativeInstallation) Launcher() string {
	return filepath.Join(i.receipt.Prefix, "bin", flavor.Binary)
}

// CallbackExecutable is native core_executable::callback_executable: an
// active managed release's companions call its stable launcher, which
// follows activation; an unmanaged or uncertain executable keeps its path.
// The launcher is intentionally not resolved into a release directory.
func CallbackExecutable(executable string) string {
	if managed, err := InspectNativeInstallation(executable); err == nil {
		return managed.Launcher()
	}
	return executable
}

// Prefix returns the exact prefix verified by installation inspection.
func (i NativeInstallation) Prefix() string { return i.receipt.Prefix }

func (i NativeInstallation) Target() string     { return i.receipt.Target }
func (i NativeInstallation) Executable() string { return i.executable }

// RequiresLayoutMove reports whether publication must create a current layout.
func (i NativeInstallation) RequiresLayoutMove() bool {
	return flavor.NativeCompatible && filepath.Base(i.root) == "tmux-team"
}

func (i NativeInstallation) activationRoot() string {
	return filepath.Join(i.receipt.Prefix, "lib", flavor.Binary)
}

// ReadNativeInstallation is read-only and authorizes only the active Go
// executable of the selected flavor in a managed native release layout.
func ReadNativeInstallation(path string) (NativeInstallation, error) {
	return readNativeInstallation(path, nativeCurrentInstallation)
}

// InspectNativeInstallation verifies the elected release, including an
// eligible former native layout. The publication paths use ReadNativeInstallation.
func InspectNativeInstallation(path string) (NativeInstallation, error) {
	return readNativeInstallation(path, nativeActiveInstallation)
}

// ConfirmActive verifies that the elected executable still has the receipt
// previously inspected, including in the eligible former native layout.
func (i NativeInstallation) ConfirmActive() error {
	observed, err := InspectNativeInstallation(i.Executable())
	if err != nil {
		return err
	}
	return confirmNativeReceipt(i, observed)
}

type nativeInstallationRead uint8

const (
	nativeCurrentInstallation nativeInstallationRead = iota
	nativeActiveInstallation
	nativeCompanionReceipt
	nativeRetainedInstallation
	nativeRemovalInstallation
)

// ReadActiveNativeCompanion mirrors native_install::active_companion. The
// normal path reads the receipt. Falling back from an empty replacement also
// verifies the former payload. The host adapter rechecks the companion before
// running it.
func ReadActiveNativeCompanion(path, name string) (companionPath, digest string, err error) {
	if name != "tmt-driver-herdr" {
		return "", "", nil
	}
	installation, err := readNativeInstallation(path, nativeCompanionReceipt)
	if err != nil {
		return "", "", err
	}
	digest = installation.receipt.FileSHA256[name]
	if digest == "" {
		return "", "", nil
	}
	return filepath.Join(filepath.Dir(installation.executable), name), digest, nil
}

// readNativeInstallationForRemoval is the uninstall's read, for its plan
// and its removal. Native's plan does not inspect the command links: it
// sorts each one itself, the managed target and the former installation's
// being TMT's (remove.rs plan_current_product_removal :127-147). So this
// read looks at the launcher alone, admits it absent, managed or, where the
// plan removes it, naming the former installation, and leaves tmux-team to
// the plan.
func readNativeInstallationForRemoval(path string) (NativeInstallation, error) {
	return readNativeInstallation(path, nativeRemovalInstallation)
}

func readNativeInstallation(path string, readMode nativeInstallationRead) (NativeInstallation, error) {
	// The removal read is the publication read with its own link check.
	removal := readMode == nativeRemovalInstallation
	if removal {
		readMode = nativeCurrentInstallation
	}
	executable, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(executable) || filepath.Base(executable) != flavor.Binary {
		return NativeInstallation{}, errNativeUpgradeUnmanaged
	}
	releaseDir := filepath.Dir(executable)
	id := filepath.Base(releaseDir)
	releases := filepath.Dir(releaseDir)
	root := filepath.Dir(releases)
	lib := filepath.Dir(root)
	prefix := filepath.Dir(lib)
	namespace := filepath.Base(root)
	former := readMode != nativeCurrentInstallation && flavor.NativeCompatible && namespace == "tmux-team"
	if readMode == nativeRetainedInstallation && !former {
		return NativeInstallation{}, errNativeUpgradeUnmanaged
	}
	if !core.ValidUUID(id) || filepath.Base(releases) != "releases" ||
		(namespace != flavor.Binary && !former) || filepath.Base(lib) != "lib" || prefix == lib {
		return NativeInstallation{}, errNativeUpgradeUnmanaged
	}
	current, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil || current != filepath.Join("releases", id) {
		return NativeInstallation{}, errNativeUpgradeInactive
	}
	verifyPayload := readMode != nativeCompanionReceipt
	if readMode != nativeCurrentInstallation {
		if err := requireNativeDirectories(prefix, lib, filepath.Join(prefix, "bin"), root, releases); err != nil {
			return NativeInstallation{}, err
		}
	}
	if former && readMode != nativeRetainedInstallation {
		fallback, err := admitFormerNativeLayout(prefix)
		if err != nil {
			return NativeInstallation{}, err
		}
		// Native verifies the former payload before using it as a fallback
		// from an intact but unactivated replacement layout.
		verifyPayload = verifyPayload || fallback
	} else if removal {
		if err := checkNativeRemovalLauncher(prefix); err != nil {
			return NativeInstallation{}, err
		}
	} else if (readMode == nativeActiveInstallation || readMode == nativeCurrentInstallation) && flavor.NativeCompatible {
		// Native has one inspection of a current layout (managed.rs
		// inspect_layout :112-119): both command links, each absent, the
		// managed target or the former installation's. The publication
		// read keeps the launcher check's own rule that bin is a real
		// directory (the other modes required it above).
		if readMode == nativeCurrentInstallation {
			if err := requireNativeDirectories(filepath.Join(prefix, "bin")); err != nil {
				return NativeInstallation{}, err
			}
		}
		if err := checkNativeInspectionLinks(prefix, true); err != nil {
			return NativeInstallation{}, err
		}
	} else if readMode == nativeCurrentInstallation || readMode == nativeActiveInstallation {
		if err := checkNativeLauncher(prefix); err != nil {
			return NativeInstallation{}, err
		}
	}
	directory, err := sys.OpenReadOnlyNoFollow(releaseDir)
	if err != nil {
		return NativeInstallation{}, err
	}
	defer directory.Close()
	read, err := readNativeInstallReceipt(directory, prefix, id)
	if err != nil {
		return NativeInstallation{}, err
	}
	state, err := read.state()
	if err != nil {
		return NativeInstallation{}, err
	}
	installation := NativeInstallation{executable: executable, root: root, releaseID: id, receipt: read, state: state}
	if verifyPayload {
		err = verifyNativeInstallPayload(directory, read,
			installedReleaseNeedsGoIdentity() && (readMode == nativeCurrentInstallation || readMode == nativeActiveInstallation))
	} else {
		_, err = nativeInstallFiles(read)
	}
	if err != nil {
		return NativeInstallation{}, err
	}
	return installation, nil
}

// Verify the former pointer before resolving the executable. A pointer
// outside this namespace is never authority to inspect another installation.
func readRetainedNativeInstallation(root string) (*NativeInstallation, error) {
	if err := requireNativeDirectories(root, filepath.Join(root, "releases")); err != nil {
		return nil, err
	}
	target, err := os.Readlink(filepath.Join(root, "current"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id := filepath.Base(target)
	if !core.ValidUUID(id) || target != filepath.Join("releases", id) {
		return nil, errNativeUpgradeInactive
	}
	release := filepath.Join(root, target)
	if err := requireNativeDirectories(release); err != nil {
		return nil, err
	}
	observed, err := readNativeInstallation(filepath.Join(release, flavor.Binary), nativeRetainedInstallation)
	if err != nil {
		return nil, err
	}
	if observed.root != root || observed.releaseID != id {
		return nil, errNativeReleaseChanged
	}
	return &observed, nil
}

func requireNativeDirectories(paths ...string) error {
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return errNativeUpgradeUnmanaged
		}
	}
	return nil
}

// admitFormerNativeLayout reports whether an intact but empty replacement
// layout was observed. A present current pointer, even damaged, forbids fallback.
func admitFormerNativeLayout(prefix string) (bool, error) {
	current := filepath.Join(prefix, "lib", flavor.Binary)
	if _, err := os.Lstat(current); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := requireNativeDirectories(current, filepath.Join(current, "releases")); err != nil {
		return false, err
	}
	if _, err := os.Lstat(filepath.Join(current, "current")); !errors.Is(err, fs.ErrNotExist) {
		return false, errNativeUpgradeInactive
	}
	if err := checkNativeInspectionLinks(prefix, false); err != nil {
		return false, err
	}
	return true, nil
}

func checkNativeInspectionLinks(prefix string, hasCurrent bool) error {
	allowed := []string{nativeFormerLinkTarget()}
	if hasCurrent {
		allowed = append(allowed, nativeManagedLinkTarget())
	}
	for _, name := range []string{flavor.Binary, "tmux-team"} {
		if err := checkNativeCommandLink(filepath.Join(prefix, "bin", name), allowed...); err != nil {
			return err
		}
	}
	return nil
}

func (r nativeInstallReceipt) state() (release.NativeInstalledVersion, error) {
	state := release.NativeInstalledVersion{Version: r.Version, Channel: r.Channel}
	var pin *string
	if len(r.PinnedVersion) == 0 || json.Unmarshal(r.PinnedVersion, &pin) != nil || pin != nil && *pin == "" {
		return state, errors.New("Invalid installed pin.")
	}
	if pin != nil {
		state.PinnedVersion = *pin
	}
	var local string
	if err := json.Unmarshal(r.Source, &local); err == nil && local == "local-archive" && flavor.NativeCompatible {
		if admitExtensionChannel(state.Version, state.Channel) != nil ||
			state.PinnedVersion != "" && state.PinnedVersion != state.Version {
			return state, errors.New("Installed version, channel and pin disagree.")
		}
		return state, nil
	}
	if flavor.NativeCompatible && prNumber(r.Channel) != 0 {
		if _, valid := admitNativePRVersion(state.Version, state.Channel); !valid ||
			state.PinnedVersion != "" && state.PinnedVersion != state.Version {
			return state, errors.New("Installed version, channel and pin disagree.")
		}
		return state, nil
	}
	return state, state.Validate()
}

func checkNativeLauncher(prefix string) error {
	bin := filepath.Join(prefix, "bin")
	info, err := os.Lstat(bin)
	if err != nil || !info.IsDir() {
		return errNativeUpgradeUnmanaged
	}
	return checkNativeCommandLink(filepath.Join(bin, flavor.Binary), nativeManagedLinkTarget())
}

// checkNativeRemovalLauncher is checkNativeLauncher for the uninstall: the
// build whose plan removes a link naming the former installation
// (native_uninstall_plan.go) admits that link here too.
func checkNativeRemovalLauncher(prefix string) error {
	if !flavor.NativeCompatible || flavor.Trial {
		return checkNativeLauncher(prefix)
	}
	bin := filepath.Join(prefix, "bin")
	if err := requireNativeDirectories(bin); err != nil {
		return err
	}
	return checkNativeCommandLink(filepath.Join(bin, flavor.Binary), nativeManagedLinkTarget(), nativeFormerLinkTarget())
}

func checkNativeCommandLink(path string, allowed ...string) error {
	target, err := os.Readlink(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && slices.Contains(allowed, target) {
		return nil
	}
	return fmt.Errorf("Refusing to replace %s. Remove it using its original package manager or choose another prefix.", path)
}

func readNativeInstallReceipt(directory *os.File, prefix, id string) (nativeInstallReceipt, error) {
	var receipt nativeInstallReceipt
	limit := nativeReceiptLimit
	if flavor.NativeCompatible {
		limit = nativePRReceiptLimit
	}
	data := readProviderFile(directory, nativeReceiptName, limit)
	if err := json.Unmarshal(data, &receipt, json.RejectUnknownMembers(true)); err != nil {
		return receipt, errors.New("Invalid native installation receipt.")
	}
	if receipt.SchemaVersion != 1 || receipt.ReleaseID != id || receipt.Prefix != prefix {
		return receipt, errors.New("Native receipt ownership does not match its installation.")
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok || target != receipt.Target || !nativeInstallDigest(receipt.ArchiveSHA256) {
		return receipt, errors.New("Native receipt digest or target metadata is invalid.")
	}
	var local string
	if err := json.Unmarshal(receipt.Source, &local); err == nil && local == "local-archive" {
		if !validExtensionArchiveName(receipt.Archive) ||
			!flavor.NativeCompatible && receipt.Archive != "tmt-cli-"+target+".tar.gz" {
			return receipt, errors.New("Native receipt digest or target metadata is invalid.")
		}
		return receipt, nil
	}
	if receipt.Archive != "tmt-cli-"+target+".tar.gz" {
		return receipt, errors.New("Native receipt digest or target metadata is invalid.")
	}
	if flavor.NativeCompatible {
		evidence, err := receipt.prEvidence()
		if err != nil || evidence != nil {
			return receipt, err
		}
	}
	if _, valid := decodeNativeReleaseSource(receipt.Source); !valid {
		return receipt, errors.New("Invalid native release provenance.")
	}
	return receipt, nil
}

func nativeInstallFiles(receipt nativeInstallReceipt) ([]string, error) {
	expected := []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt", flavor.Binary}
	if _, hasCompanion := receipt.FileSHA256["tmt-driver-herdr"]; hasCompanion {
		expected = append(expected, "tmt-driver-herdr")
	}
	if len(receipt.FileSHA256) != len(expected) {
		return nil, errors.New("Unexpected installed file digest inventory.")
	}
	for _, name := range expected {
		if !nativeInstallDigest(receipt.FileSHA256[name]) {
			return nil, errors.New("Invalid installed file digest.")
		}
	}
	return expected, nil
}

// installedReleaseNeedsGoIdentity says whether an INSTALLED release must
// also hold this build's Go executable. The merged build admits an
// installed release by its receipt alone, as native does (receipt.rs
// verify_identity: inventory, file types and modes, SHA-256, no executable
// identity), because every user upgrades from an installed Rust release:
// the Rust updater hands off to the Go candidate, which reads that release
// before it publishes. The isolated and trial flavors keep the check. What
// Go INSTALLS keeps it in every build: the candidate archive
// (release.CheckNativeGoExecutable) and the staged release
// (verifyNativeInstallInventory).
func installedReleaseNeedsGoIdentity() bool {
	return !flavor.NativeCompatible || flavor.Trial
}

func verifyNativeInstallInventory(directory *os.File, receipt nativeInstallReceipt) error {
	return verifyNativeInstallPayload(directory, receipt, true)
}

func verifyNativeInstallPayload(directory *os.File, receipt nativeInstallReceipt, checkGoBinary bool) error {
	expected, err := nativeInstallFiles(receipt)
	if err != nil {
		return err
	}
	expected = append(expected, nativeReceiptName)
	found, err := directory.Readdirnames(len(expected) + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	slices.Sort(found)
	slices.Sort(expected)
	if !slices.Equal(found, expected) {
		return errors.New("Installed release inventory has changed.")
	}
	for _, name := range expected {
		if name == nativeReceiptName {
			continue
		}
		executable := name == flavor.Binary || name == "tmt-driver-herdr"
		if err := verifyNativeFileDigest(directory, name, receipt.FileSHA256[name], nativeInstalledFileLimit,
			executable, checkGoBinary && name == flavor.Binary); err != nil {
			return err
		}
	}
	return nil
}

var (
	errNativeFileMode      = errors.New("Installed release file metadata has changed.")
	errNativeFileLimit     = errors.New("Installed release file metadata has changed.")
	errNativeFileDigest    = errors.New("Installed release file has changed; refusing replacement.")
	errNativeFileReadLimit = errors.New("Installed release file has changed; refusing replacement.")
)

func verifyNativeFileDigest(directory *os.File, name, expected string, limit int64, executable, checkGoBinary bool) error {
	file, err := sys.OpenEntryNoFollow(directory, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	mode := info.Mode()
	if !mode.IsRegular() || mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 ||
		(executable && mode.Perm()&0111 == 0) {
		return errNativeFileMode
	}
	if info.Size() > limit {
		return errNativeFileLimit
	}
	digest := sha256.New()
	count, err := io.Copy(digest, io.LimitReader(file, limit+1))
	if err != nil {
		return err
	}
	if count > limit {
		return errNativeFileReadLimit
	}
	if hex.EncodeToString(digest.Sum(nil)) != expected {
		return errNativeFileDigest
	}
	if checkGoBinary {
		return release.CheckNativeGoExecutable(file)
	}
	return nil
}

func nativeInstallDigest(value string) bool {
	if len(value) != sha256.Size*2 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func nativeFormerLinkTarget() string {
	return filepath.Join("..", "lib", "tmux-team", "current", flavor.Binary)
}

func nativeManagedLinkTarget() string {
	return filepath.Join("..", "lib", flavor.Binary, "current", flavor.Binary)
}

// TimerExecutable verifies an executable when its release ancestry claims the
// managed namespace. Unmanaged binaries stay usable without installing one.
func TimerExecutable(executable string) (string, error) {
	prefix := executable
	for range 5 {
		parent := filepath.Dir(prefix)
		if parent == prefix {
			return executable, nil
		}
		prefix = parent
	}
	_, err := os.Stat(filepath.Join(prefix, "lib", flavor.Binary))
	if errors.Is(err, os.ErrNotExist) {
		return executable, nil
	}
	if err != nil {
		return "", err
	}
	active, err := ReadNativeInstallation(executable)
	if err != nil {
		return "", err
	}
	return active.Executable(), nil
}
