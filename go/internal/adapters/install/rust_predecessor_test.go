package install

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// readInstalledOfflineCurrent is the offline installer's read of the
// current release with the Go identity requested, set by the build that
// has that installer.
var readInstalledOfflineCurrent func(layout *os.Root, prefix string) error

// After the merge every existing user upgrades from an installed Rust
// release to a Go archive: the Rust updater hands off to the Go candidate,
// which reads the installed release before it publishes (handoff.rs
// upgrade_observed :499-659). Native admits an installed release by its
// receipt: the exact inventory, regular files without setuid, setgid or
// sticky bits, the executable bit and each SHA-256 (receipt.rs
// verify_identity), with no executable identity check. The merged build
// does the same; the isolated and trial flavors keep refusing an installed
// executable that is not their own Go build, and every CANDIDATE archive
// still has to hold the TMT Go executable.
func TestInstalledRustReleaseIsAdmittedByItsReceiptInTheMergedBuild(t *testing.T) {
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "b28484aa-b05d-45ed-a4da-915f7d943cc6"
	namespace := filepath.Join(prefix, "lib", flavor.Binary)
	directory := filepath.Join(namespace, "releases", id)
	launcher := filepath.Join(prefix, "bin", flavor.Binary)
	executable := filepath.Join(directory, flavor.Binary)
	for _, dir := range []string{directory, filepath.Dir(launcher)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(nativeManagedLinkTarget(), launcher); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", id), filepath.Join(namespace, "current")); err != nil {
		t.Fatal(err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("unsupported fixture target")
	}
	receipt := nativeInstallReceipt{
		SchemaVersion: 1, ReleaseID: id, Prefix: prefix,
		Version: "5.0.0-alpha.8", Channel: release.NativeAlpha, PinnedVersion: []byte(`"5.0.0-alpha.8"`),
		Archive: "tmt-cli-" + target + ".tar.gz", ArchiveSHA256: strings.Repeat("0", 64),
		Target: target, FileSHA256: map[string]string{}, Source: []byte(`"local-archive"`),
	}
	files := map[string][]byte{
		// Not a Go build: what a Rust release's executable is to buildinfo.
		flavor.Binary:             []byte("\x7fELF a Rust tmt release executable"),
		"LICENSE":                 []byte("fixture LICENSE"),
		"NATIVE-INSTALL.md":       []byte("fixture NATIVE-INSTALL.md"),
		"THIRD-PARTY-NOTICES.txt": []byte("fixture THIRD-PARTY-NOTICES.txt"),
	}
	for name, body := range files {
		mode := os.FileMode(0644)
		if name == flavor.Binary {
			mode = 0755
		}
		if err := os.WriteFile(filepath.Join(directory, name), body, mode); err != nil {
			t.Fatal(err)
		}
		receipt.FileSHA256[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, nativeReceiptName), body, 0600); err != nil {
		t.Fatal(err)
	}

	admitted := flavor.NativeCompatible && !flavor.Trial
	check := func(route string, err error) {
		t.Helper()
		if admitted && err != nil {
			t.Errorf("%s refused an installed release whose receipt and digests match: %v", route, err)
		}
		if !admitted && (err == nil || !strings.Contains(err.Error(), "does not contain the TMT Go executable")) {
			t.Errorf("%s = %v, want the Go identity refusal in this flavor", route, err)
		}
	}
	_, err = ReadNativeInstallation(launcher)
	check("the publication read", err)
	if flavor.NativeCompatible {
		_, err = InspectNativeInstallation(executable)
		check("the hand-off's read of the active release", err)
	}
	layout, err := os.OpenRoot(namespace)
	if err != nil {
		t.Fatal(err)
	}
	defer layout.Close()
	check("the uninstall's inventory", verifyNativeUninstallInventory(t.Context(), layout, prefix))
	if offline := readInstalledOfflineCurrent; offline != nil {
		check("the offline installer's read of the current release", offline(layout, prefix))
	}

	// A changed byte is still refused in every flavor: the receipt decides.
	if err := os.WriteFile(executable, []byte("\x7fELF changed"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadNativeInstallation(launcher); err == nil || !strings.Contains(err.Error(), "file has changed") {
		t.Errorf("a changed installed executable = %v, want the digest refusal", err)
	}
}
