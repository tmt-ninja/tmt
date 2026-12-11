package release

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native handoff.rs takes the staged archive's own file name and lets the
// manifest identify it (artifact.rs metadata and archive_root), so a handoff
// staged as cli-<version>-<target>.tar.gz installs like the published
// tmt-cli-<target>.tar.gz; a name archive_root refuses stops it first.
func TestNativeTransferTakesTheStagedArchiveNameTheManifestLists(t *testing.T) {
	target, ok := NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("native release target unavailable")
	}
	const version = "1.2.3-alpha.4"
	staged := "cli-" + version + "-" + target + ".tar.gz"
	stage := func(name string) (string, string, NativeReleaseEvidence) {
		t.Helper()
		archive := makeCLIArchive(t, name, rustShapedExecutable(runtime.GOOS, runtime.GOARCH, true), "")
		digest := fmt.Sprintf("%x", sha256.Sum256(archive))
		assets := make([]map[string]string, 0, len(nativeCLIInventory))
		for _, path := range nativeCLIInventory {
			assets = append(assets, map[string]string{"path": path})
		}
		manifest, err := json.Marshal(map[string]any{
			"artifacts": map[string]any{name: map[string]any{
				"assets": assets, "name": name, "kind": "executable-zip", "target_triples": []string{target},
				"checksums": map[string]string{"sha256": digest},
			}},
			"releases": []map[string]any{{"app_name": "tmt-cli", "app_version": version, "artifacts": []string{name}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		archivePath, manifestPath := filepath.Join(dir, name), filepath.Join(dir, "dist-manifest.json")
		for path, body := range map[string][]byte{archivePath: archive, manifestPath: manifest} {
			if err := os.WriteFile(path, body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		return archivePath, manifestPath, NativeReleaseEvidence{
			Channel: NativeAlpha, Version: version, ArchiveName: "tmt-cli-" + target + ".tar.gz",
			ArchiveSHA256: digest, ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest)), ReleaseID: 25, Target: target,
		}
	}

	archivePath, manifestPath, evidence := stage(staged)
	candidate, err := VerifyNativeTransfer(archivePath, manifestPath, evidence)
	// The fixture's executable is the Rust CLI's shape, which only the
	// shipped build admits; the isolated build stops at the executable, past
	// every name and manifest check.
	if flavor.NativeCompatible {
		if got, _ := candidate.VerifiedPayload(); err != nil || got.ArchiveName != staged || got.Version != version {
			t.Fatalf("staged archive name = %+v, %v", got, err)
		}
	} else if err == nil || !strings.Contains(err.Error(), "does not contain the TMT Go executable") {
		t.Fatalf("isolated build past the names = %v", err)
	}

	archivePath, manifestPath, evidence = stage("-" + staged)
	if _, err := VerifyNativeTransfer(archivePath, manifestPath, evidence); err == nil || err.Error() != "Invalid native archive filename." {
		t.Fatalf("archive_root refusal = %v", err)
	}
	archivePath, manifestPath, evidence = stage(staged)
	renamed := filepath.Join(filepath.Dir(archivePath), "tmt-cli-"+target+".tar.gz")
	if err := os.Rename(archivePath, renamed); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyNativeTransfer(renamed, manifestPath, evidence); err == nil || !strings.Contains(err.Error(), "manifest disagree") {
		t.Fatalf("a name the manifest does not list = %v", err)
	}
}
