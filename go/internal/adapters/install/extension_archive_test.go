package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

type extensionArchiveTestEntry struct {
	name, body string
	mode       int64
	kind       byte
}

func TestLocalExtensionArchiveMatchesNativeValidation(t *testing.T) {
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported archive fixture target")
	}
	const product, binary, version = "colab", "tmt-colab", "1.2.3-alpha.4"
	root := binary + "-" + target
	manifestAssets := append(extensionRequiredFiles(binary), "skills", "dist-hosted", extensionUsesFile)
	healthy := []extensionArchiveTestEntry{
		{name: binary, body: "#!/bin/sh\nexit 42\n", mode: 0755},
		{name: "LICENSE", body: "fixture license", mode: 0644},
		{name: "NATIVE-INSTALL.md", body: "fixture guidance", mode: 0644},
		{name: "THIRD-PARTY-NOTICES.txt", body: "fixture notices", mode: 0644},
		{name: extensionUsesFile, body: `{"version":1,"uses":[],"requiresCli":">=0.0.1"}`, mode: 0644},
		{name: "skills/demo/SKILL.md", body: "fixture skill", mode: 0644},
		{name: "dist-hosted/index.html", body: "", mode: 0644},
		{name: "dist-hosted/THIRD-PARTY-NOTICES.txt", body: "hosted notices", mode: 0644},
		{name: "skills/demo", mode: 0755, kind: tar.TypeDir},
	}
	for _, tc := range []struct {
		name, detail string
		mutate       func(*[]extensionArchiveTestEntry, *[]string)
		wrongTarget  bool
		wrongDigest  bool
		linkedInput  bool
	}{
		{name: "valid archive"},
		{name: "wrong target", wrongTarget: true, detail: "Native archive metadata or target does not match."},
		{name: "wrong digest", wrongDigest: true, detail: "Native archive checksum mismatch."},
		{name: "linked archive", linkedInput: true, detail: "Could not read a regular input file."},
		{name: "missing digest inventory", detail: "Unexpected native archive asset inventory.",
			mutate: func(_ *[]extensionArchiveTestEntry, assets *[]string) { *assets = (*assets)[1:] }},
		{name: "link entry", detail: "Native archive requires nonempty regular files with safe permissions.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				(*entries)[0].kind, (*entries)[0].body = tar.TypeSymlink, ""
			}},
		{name: "duplicate entry", detail: "Duplicate native archive file.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				*entries = append(*entries, (*entries)[0])
			}},
		{name: "traversal", detail: "Unexpected native archive path.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				(*entries)[0].name = "skills/../" + binary
			}},
		{name: "empty directory", detail: "Unexpected native archive directory.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				*entries = append(*entries, extensionArchiveTestEntry{name: "skills/empty", mode: 0755, kind: tar.TypeDir})
			}},
		{name: "missing skill metadata", detail: "Each bundled agent skill needs a SKILL.md and at most 64 files.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				(*entries)[5].name = "skills/demo/README.md"
			}},
		{name: "hosted executable", detail: "Native archive requires nonempty regular files with safe permissions.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) { (*entries)[6].mode = 0755 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := t.TempDir()
			entries, assets := slices.Clone(healthy), slices.Clone(manifestAssets)
			if tc.mutate != nil {
				tc.mutate(&entries, &assets)
			}
			compressed := writeExtensionArchiveFixture(t, root, entries)
			archiveName := root + ".tar.gz"
			archive := filepath.Join(world, archiveName)
			payload := archive
			if tc.linkedInput {
				payload += ".payload"
				if err := os.Symlink(payload, archive); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(payload, compressed, 0600); err != nil {
				t.Fatal(err)
			}
			digest := fmt.Sprintf("%x", sha256.Sum256(compressed))
			if tc.wrongDigest {
				digest = strings.Repeat("0", 64)
			}
			manifestTarget := target
			if tc.wrongTarget {
				manifestTarget = "unsupported"
			}
			var assetPaths []map[string]string
			for _, path := range assets {
				assetPaths = append(assetPaths, map[string]string{"path": path})
			}
			body, err := json.Marshal(map[string]any{
				"artifacts": map[string]any{archiveName: map[string]any{
					"kind": "executable-zip", "name": archiveName, "target_triples": []string{manifestTarget},
					"checksums": map[string]string{"sha256": digest}, "assets": assetPaths,
				}},
				"releases": []map[string]any{{"app_name": binary, "app_version": version, "artifacts": []string{archiveName}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			manifest := filepath.Join(world, "dist-manifest.json")
			if err := os.WriteFile(manifest, body, 0600); err != nil {
				t.Fatal(err)
			}
			got, err := verifyLocalExtensionArchive(product, manifest, archive, target)
			if tc.detail == "" {
				if err != nil || got.name != archiveName || got.version != version || got.target != target ||
					got.digest != digest || got.requiresCLI != ">=0.0.1" || len(got.files) != len(healthy)-1 ||
					!got.files[binary].executable || string(got.files[binary].body) != healthy[0].body ||
					got.files["dist-hosted/index.html"].executable || len(got.files["dist-hosted/index.html"].body) != 0 {
					t.Fatalf("invalid verified metadata or payload: %+v (%v)", got, err)
				}
			} else if err == nil || err.Error() != tc.detail || got.files != nil {
				t.Fatalf("verification = %+v (%v), want %q", got, err, tc.detail)
			}
			if stored, err := os.ReadFile(payload); err != nil || !bytes.Equal(stored, compressed) {
				t.Fatalf("archive bytes changed: %v", err)
			}
			if stored, err := os.ReadFile(manifest); err != nil || !bytes.Equal(stored, body) {
				t.Fatalf("manifest bytes changed: %v", err)
			}
			// Native gets its own prefix. Only its CLI publishes a valid fixture.
			if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
				prefix := filepath.Join(world, "native-prefix")
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: native, Dir: world, Timeout: 8 * time.Second, MaxOut: 32 << 10,
					Args: []string{"extension", "install", product, "--channel", "alpha", "--archive", archive,
						"--manifest", manifest, "--prefix", prefix, "--yes", "--json"},
					Env: []string{"HOME=" + filepath.Join(world, "home"), "TMT_HOME=" + filepath.Join(world, "core"),
						"TMT_GO_HOME=" + filepath.Join(world, "go"), "TMUX_TMPDIR=" + filepath.Join(world, "tmux")},
				})
				if err != nil {
					t.Fatal(err)
				}
				if tc.detail == "" {
					if result.ExitCode != 0 {
						t.Fatalf("native fixture failed: %d %s %s", result.ExitCode, result.Stdout, result.Stderr)
					}
					installed, err := os.ReadFile(filepath.Join(prefix, "bin", binary))
					if err != nil || !bytes.Equal(installed, got.files[binary].body) {
						t.Fatalf("native installed different executable bytes (%v)", err)
					}
				} else {
					if result.ExitCode != 1 || !bytes.Contains(result.Stdout, []byte(tc.detail)) {
						t.Fatalf("native exit %d, want %q: %s %s", result.ExitCode, tc.detail, result.Stdout, result.Stderr)
					}
					if _, err := os.Lstat(filepath.Join(prefix, "bin", binary)); !os.IsNotExist(err) {
						t.Fatalf("rejected native archive published a command (%v)", err)
					}
				}
			}
		})
	}
}

func writeExtensionArchiveFixture(t *testing.T, root string, entries []extensionArchiveTestEntry) []byte {
	t.Helper()
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	writer := tar.NewWriter(gzipWriter)
	for _, entry := range entries {
		kind := entry.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		header := &tar.Header{Name: root + "/" + entry.name, Typeflag: kind, Mode: entry.mode, Size: int64(len(entry.body))}
		if kind == tar.TypeSymlink {
			header.Linkname = "fixture-target"
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}
