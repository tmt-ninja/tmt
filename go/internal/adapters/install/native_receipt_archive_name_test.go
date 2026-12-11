package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// A release installed through a versioned handoff keeps the staged archive
// name in its receipt (native handoff.rs, receipt.rs): the shipped tmt reads
// that installation back, so a later skill refresh or repair works; a name
// archive_root refuses is still invalid, and the isolated build keeps the
// published name only.
func TestNativeReceiptKeepsTheStagedReleaseArchiveName(t *testing.T) {
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("native release target unavailable")
	}
	const id = "b28484aa-b05d-45ed-a4da-915f7d943cc6"
	digest := strings.Repeat("a", 64)
	read := func(archive string) error {
		t.Helper()
		prefix := t.TempDir()
		dir := t.TempDir()
		body, err := json.Marshal(nativeInstallReceipt{
			SchemaVersion: 1, ReleaseID: id, Prefix: prefix, Version: "1.2.3-alpha.4", Channel: release.NativeAlpha,
			PinnedVersion: []byte("null"), Archive: archive, ArchiveSHA256: digest, Target: target,
			FileSHA256: map[string]string{},
			Source:     []byte(`{"kind":"github-release","repository":"tmt-ninja/tmt","release_id":7,"manifest_sha256":"` + digest + `"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, nativeReceiptName), body, 0600); err != nil {
			t.Fatal(err)
		}
		directory, err := os.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer directory.Close()
		_, err = readNativeInstallReceipt(directory, prefix, id)
		return err
	}
	const invalid = "Native receipt digest or target metadata is invalid."
	if err := read("tmt-cli-" + target + ".tar.gz"); err != nil {
		t.Fatalf("published archive name = %v", err)
	}
	err := read("cli-1.2.3-alpha.4-" + target + ".tar.gz")
	if flavor.NativeCompatible && err != nil {
		t.Fatalf("staged archive name refused by the shipped build: %v", err)
	}
	if !flavor.NativeCompatible && (err == nil || err.Error() != invalid) {
		t.Fatalf("staged archive name in the isolated build = %v", err)
	}
	if err := read("-cli-" + target + ".tar.gz"); err == nil || err.Error() != invalid {
		t.Fatalf("archive_root refusal = %v", err)
	}
}
