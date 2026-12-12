package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func makeCLIArchive(t *testing.T, archiveName string, executable []byte, extra string) []byte {
	t.Helper()
	root := strings.TrimSuffix(archiveName, ".tar.gz")
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	tarWriter := tar.NewWriter(gzipWriter)
	write := func(header *tar.Header, body []byte) {
		t.Helper()
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if len(body) != 0 {
			if _, err := tarWriter.Write(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(&tar.Header{Name: root + "/", Typeflag: tar.TypeDir, Mode: 0755}, nil)
	for _, name := range nativeCLIInventory {
		body := []byte("fixture notice")
		mode := int64(0644)
		if name == "tmt" {
			body, mode = executable, 0755
		}
		write(&tar.Header{Name: root + "/" + name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(body))}, body)
	}
	if extra != "" {
		write(&tar.Header{Name: root + "/" + extra, Typeflag: tar.TypeSymlink, Linkname: "outside", Mode: 0777}, nil)
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func nativeArchiveFixture(t *testing.T, binary []byte, extra string) (NativeUpgradeMetadata, []byte) {
	t.Helper()
	target, ok := NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-cli-" + target + ".tar.gz"
	compressed := makeCLIArchive(t, name, binary, extra)
	asset := nativeAsset{
		Name: name, URL: nativeReleaseURL(repository, "v1.2.3-alpha.4/"+name),
		Size: len(compressed), SHA256: fmt.Sprintf("%x", sha256.Sum256(compressed)),
	}
	assets := make([]map[string]string, 0, len(nativeCLIInventory))
	for _, path := range nativeCLIInventory {
		assets = append(assets, map[string]string{"path": path})
	}
	manifest, err := json.Marshal(map[string]any{
		"artifacts": map[string]any{name: map[string]any{
			"assets": assets, "name": name, "kind": "executable-zip", "target_triples": []string{target},
			"checksums": map[string]string{"sha256": asset.SHA256},
		}},
		"releases": []map[string]any{{
			"app_name": "tmt-cli", "app_version": "1.2.3-alpha.4", "artifacts": []string{name},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return NativeUpgradeMetadata{
		Channel: NativeAlpha, Version: "1.2.3-alpha.4", ArchiveName: name, ArchiveBytes: uint64(asset.Size),
		archive: asset, manifest: manifest, target: target, releaseID: 25,
		version: "1.2.3-alpha.4", manifestSHA: fmt.Sprintf("%x", sha256.Sum256(manifest)),
	}, compressed
}

func TestNativeArchiveChecksInventoryBeforeExecutableAdmission(t *testing.T) {
	metadata, body := nativeArchiveFixture(t, []byte("not an executable"), "")
	decoded, executable, err := decodeNativeCLIArchive(metadata, body)
	if err != nil || string(decoded["tmt"]) != "not an executable" {
		t.Fatalf("archive decode: %v (%v)", decoded, err)
	}
	// The executable set is the archive's own mode bits (native
	// Artifact.executable_files), which the handoff parent stages 0700.
	for name := range decoded {
		if executable[name] != (name == "tmt") {
			t.Fatalf("executable set = %v for files %v", executable, slices.Collect(maps.Keys(decoded)))
		}
	}
	changed := metadata
	changed.Version = "1.2.3-alpha.5"
	if result, err := (&NativeSource{}).Acquire(t.Context(), changed, nil); err == nil || len(result.Executable()) != 0 {
		t.Fatalf("changed preview version admitted: %v", err)
	}
	bad, traversal := nativeArchiveFixture(t, []byte("not an executable"), "../escape")
	if _, _, err := decodeNativeCLIArchive(bad, traversal); err == nil || !strings.Contains(err.Error(), "Unexpected native archive path") {
		t.Fatalf("archive traversal admitted: %v", err)
	}
	bad.manifest = bytes.ReplaceAll(bad.manifest, []byte("NATIVE-INSTALL.md"), []byte("skills"))
	if _, _, err := decodeNativeCLIArchive(bad, traversal); err == nil || !strings.Contains(err.Error(), "carries no agent skills") {
		t.Fatalf("unexpected archive inventory admitted: %v", err)
	}
	source := &NativeSource{get: nativeLoopbackGet(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))}
	var phases []string
	var received uint64
	result, err := source.Acquire(t.Context(), metadata, func(event NativeProgress) {
		if event.Kind == "download" {
			if event.ReceivedBytes <= received {
				t.Fatalf("download did not advance: %+v", event)
			}
			received = event.ReceivedBytes
			return
		}
		phases = append(phases, event.Kind)
	})
	if err == nil || !strings.Contains(err.Error(), "does not contain the TMT Go executable") ||
		len(result.Executable()) != 0 || received != uint64(len(body)) ||
		!reflect.DeepEqual(phases, []string{"selected", "downloaded", "verifying"}) {
		t.Fatalf("unverified archive = %v (%v), progress %v bytes %d", len(result.Executable()), err, phases, received)
	}
}

func TestNativeArchiveAdmitsOnlyTheMatchingGoFlavor(t *testing.T) {
	dir := t.TempDir()
	module, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	build := func(native bool) []byte {
		t.Helper()
		target := filepath.Join(dir, fmt.Sprintf("fixture-%t", native))
		args := []string{"build", "-o", target}
		if native {
			args = append(args, "-tags", "nativecompat")
		}
		args = append(args, "./cmd/tmt")
		result, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{
			Path: filepath.Join(runtime.GOROOT(), "bin", "go"), Args: args, Dir: module, Env: clitest.FixtureCompilerEnvironment(),
			Timeout: 50 * time.Second, MaxOut: 256 << 10,
		})
		if err != nil || result.ExitCode != 0 {
			t.Fatalf("build archive fixture: %v status %d, %s %s", err, result.ExitCode, result.Stdout, result.Stderr)
		}
		body, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	for _, native := range []bool{flavor.NativeCompatible, !flavor.NativeCompatible} {
		binary := build(native)
		metadata, body := nativeArchiveFixture(t, binary, "")
		source := &NativeSource{get: nativeLoopbackGet(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			_, _ = w.Write(body)
		}))}
		var phases []string
		var bytesReceived uint64
		result, err := source.Acquire(t.Context(), metadata, func(event NativeProgress) {
			if event.Kind == "download" {
				bytesReceived = event.ReceivedBytes
				if event.TotalBytes == nil || *event.TotalBytes != uint64(len(body)) {
					t.Fatalf("wrong total: %+v", event)
				}
			} else {
				phases = append(phases, event.Kind)
			}
		})
		if native != flavor.NativeCompatible {
			if err == nil || !strings.Contains(err.Error(), "different target or flavor") || len(result.Executable()) != 0 {
				t.Fatalf("wrong-flavor archive = %d (%v)", len(result.Executable()), err)
			}
			continue
		}
		if err != nil || !bytes.Equal(result.Executable(), binary) || bytesReceived != uint64(len(body)) ||
			!reflect.DeepEqual(phases, []string{"selected", "downloaded", "verifying", "verified"}) {
			t.Fatalf("matching archive = %d (%v), progress %v bytes %d", len(result.Executable()), err, phases, bytesReceived)
		}
		proveNativeTransfer(t, result, metadata.manifest, body)
	}
}

func proveNativeTransfer(t *testing.T, expected NativeCandidate, manifest, archive []byte) {
	t.Helper()
	evidence, files := expected.VerifiedPayload()
	dir := t.TempDir()
	archivePath := filepath.Join(dir, evidence.ArchiveName)
	manifestPath := filepath.Join(dir, "dist-manifest.json")
	for path, body := range map[string][]byte{archivePath: archive, manifestPath: manifest} {
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	candidate, err := VerifyNativeTransfer(archivePath, manifestPath, evidence)
	gotEvidence, gotFiles := candidate.VerifiedPayload()
	if err != nil || gotEvidence != evidence || !reflect.DeepEqual(gotFiles, files) {
		t.Fatalf("local transfer = %+v, %v", gotEvidence, err)
	}

	refuse := func(manifestPath string, transfer NativeReleaseEvidence, message string) {
		t.Helper()
		got, err := VerifyNativeTransfer(archivePath, manifestPath, transfer)
		if err == nil || message != "" && !strings.Contains(err.Error(), message) || len(got.Executable()) != 0 {
			t.Fatalf("transfer refusal = %v, want %q with no payload", err, message)
		}
	}
	changed := evidence
	changed.Version = "1.2.3-alpha.5"
	refuse(manifestPath, changed, "manifest disagree")
	changed = evidence
	changed.ManifestSHA256 = strings.Repeat("0", 64)
	refuse(manifestPath, changed, "manifest checksum mismatch")
	linked := filepath.Join(dir, "linked-manifest.json")
	if err := os.Symlink(manifestPath, linked); err != nil {
		t.Fatal(err)
	}
	refuse(linked, evidence, "")
	if err := os.WriteFile(archivePath, bytes.Repeat([]byte("changed"), 12), 0600); err != nil {
		t.Fatal(err)
	}
	refuse(manifestPath, evidence, "release mismatch")
}
