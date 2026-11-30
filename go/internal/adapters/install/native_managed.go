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

func (i NativeInstallation) Target() string     { return i.receipt.Target }
func (i NativeInstallation) Executable() string { return i.executable }

// ReadNativeInstallation is read-only and authorizes only the active Go
// executable of the selected flavor in a managed native release layout.
func ReadNativeInstallation(path string) (NativeInstallation, error) {
	return readNativeInstallation(path, false)
}

// ReadActiveNativeCompanion mirrors native_install::active_companion. Only the
// current receipt is read here. The host adapter verifies the approved bytes
// and file incarnation before running the companion.
func ReadActiveNativeCompanion(path, name string) (companionPath, digest string, err error) {
	if name != "tmt-driver-herdr" {
		return "", "", nil
	}
	installation, err := readNativeInstallation(path, true)
	if err != nil {
		return "", "", err
	}
	digest = installation.receipt.FileSHA256[name]
	if digest == "" {
		return "", "", nil
	}
	return filepath.Join(filepath.Dir(installation.executable), name), digest, nil
}

func readNativeInstallation(path string, receiptOnly bool) (NativeInstallation, error) {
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
	former := receiptOnly && flavor.NativeCompatible && namespace == "tmux-team"
	if !core.ValidUUID(id) || filepath.Base(releases) != "releases" ||
		(namespace != flavor.Binary && !former) || filepath.Base(lib) != "lib" || prefix == lib {
		return NativeInstallation{}, errNativeUpgradeUnmanaged
	}
	current, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil || current != filepath.Join("releases", id) {
		return NativeInstallation{}, errNativeUpgradeInactive
	}
	if receiptOnly {
		for _, path := range []string{prefix, lib, filepath.Join(prefix, "bin"), root, releases} {
			info, err := os.Lstat(path)
			if err != nil || !info.IsDir() {
				return NativeInstallation{}, errNativeUpgradeUnmanaged
			}
		}
		if former {
			if _, err := os.Lstat(filepath.Join(lib, flavor.Binary, "current")); !errors.Is(err, fs.ErrNotExist) {
				return NativeInstallation{}, errNativeUpgradeInactive
			}
		}
	} else if err := checkNativeLauncher(prefix); err != nil {
		return NativeInstallation{}, err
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
	if receiptOnly {
		_, err = nativeInstallFiles(read)
	} else {
		err = verifyNativeInstallInventory(directory, read)
	}
	if err != nil {
		return NativeInstallation{}, err
	}
	return installation, nil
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
	return state, state.Validate()
}

func checkNativeLauncher(prefix string) error {
	bin := filepath.Join(prefix, "bin")
	info, err := os.Lstat(bin)
	if err != nil || !info.IsDir() {
		return errNativeUpgradeUnmanaged
	}
	launcher := filepath.Join(bin, flavor.Binary)
	target, err := os.Readlink(launcher)
	if err == nil && target == nativeManagedLinkTarget() {
		return nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("Refusing to replace %s. Remove it using its original package manager or choose another prefix.", launcher)
}

func readNativeInstallReceipt(directory *os.File, prefix, id string) (nativeInstallReceipt, error) {
	var receipt nativeInstallReceipt
	data := readProviderFile(directory, nativeReceiptName, nativeReceiptLimit)
	if err := json.Unmarshal(data, &receipt, json.RejectUnknownMembers(true)); err != nil {
		return receipt, errors.New("Invalid native installation receipt.")
	}
	if receipt.SchemaVersion != 1 || receipt.ReleaseID != id || receipt.Prefix != prefix {
		return receipt, errors.New("Native receipt ownership does not match its installation.")
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok || target != receipt.Target || receipt.Archive != "tmt-cli-"+target+".tar.gz" || !nativeInstallDigest(receipt.ArchiveSHA256) {
		return receipt, errors.New("Native receipt digest or target metadata is invalid.")
	}
	var local string
	if err := json.Unmarshal(receipt.Source, &local); err == nil && local == "local-archive" {
		return receipt, nil
	}
	var source nativeInstallSource
	if err := json.Unmarshal(receipt.Source, &source, json.RejectUnknownMembers(true)); err != nil ||
		source.Kind != "github-release" || (source.Repository != "tmt-ninja/tmt" && source.Repository != "pj-tmt/tmt") ||
		source.ReleaseID == 0 || !nativeInstallDigest(source.ManifestSHA256) {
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

func verifyNativeInstallInventory(directory *os.File, receipt nativeInstallReceipt) error {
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
		if err := verifyNativeInstalledFile(directory, name, receipt.FileSHA256[name]); err != nil {
			return err
		}
	}
	return nil
}

func verifyNativeInstalledFile(directory *os.File, name, expected string) error {
	executable := name == flavor.Binary || name == "tmt-driver-herdr"
	return verifyNativeFileDigest(directory, name, expected, nativeInstalledFileLimit, executable, name == flavor.Binary)
}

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
		(executable && mode.Perm()&0111 == 0) || info.Size() > limit {
		return errors.New("Installed release file metadata has changed.")
	}
	digest := sha256.New()
	count, err := io.Copy(digest, io.LimitReader(file, limit+1))
	if err != nil {
		return err
	}
	if count > limit || hex.EncodeToString(digest.Sum(nil)) != expected {
		return errors.New("Installed release file has changed; refusing replacement.")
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
