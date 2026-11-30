package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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
			goPrefix := filepath.Join(world, "go-prefix")
			if !flavor.Trial {
				result, installErr := InstallFreshLocalExtension(t.Context(), product, goPrefix, archive, manifest, release.NativeAlpha, "1.2.3")
				if tc.detail != "" {
					if installErr == nil || installErr.Error() != tc.detail {
						t.Fatalf("installation error = %v, want %q", installErr, tc.detail)
					}
					if _, err := os.Lstat(goPrefix); !os.IsNotExist(err) {
						t.Fatalf("rejected Go archive provisioned a prefix (%v)", err)
					}
				} else {
					if installErr != nil || result.Version != version || !slices.Equal(result.Skills, []string{"demo"}) {
						t.Fatalf("Go installation = %+v (%v)", result, installErr)
					}
					checkFreshExtensionRefusals(t, world, product, binary, archive, manifest)
					if _, err := InstallFreshLocalExtension(t.Context(), product, goPrefix, archive, manifest, release.NativeAlpha, "1.2.3"); err == nil {
						t.Fatal("fresh install replaced an existing release")
					}
				}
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
					if !flavor.Trial {
						goReceipt := privateExtensionReceipt(t, goPrefix, binary)
						nativeReceipt := privateExtensionReceipt(t, prefix, binary)
						if !reflect.DeepEqual(goReceipt, nativeReceipt) {
							t.Fatalf("Go receipt = %+v, native receipt = %+v", goReceipt, nativeReceipt)
						}
						for _, p := range []string{prefix, goPrefix} {
							if row := ReadExtensionInstallation(p, product, "1.2.3"); row.Version == nil || *row.Version != version || row.Status != "" {
								t.Fatalf("Go could not inspect %s: %+v", p, row)
							}
						}
						spec := ports.ProcessSpec{
							Path: native, Dir: world, Timeout: 8 * time.Second, MaxOut: 32 << 10,
							Args: []string{"extension", "ls", "--prefix", goPrefix, "--json"},
							Env: []string{"HOME=" + filepath.Join(world, "home"), "TMT_HOME=" + filepath.Join(world, "core"),
								"TMT_GO_HOME=" + filepath.Join(world, "go"), "TMUX_TMPDIR=" + filepath.Join(world, "tmux")},
						}
						listing, err := clitest.RunSpec(t.Context(), spec)
						var report struct {
							Extensions []struct {
								Name, Version string
								Installed     bool
							}
						}
						if err != nil || listing.ExitCode != 0 || json.Unmarshal(listing.Stdout, &report) != nil ||
							!slices.ContainsFunc(report.Extensions, func(row struct {
								Name, Version string
								Installed     bool
							}) bool {
								return row.Name == product && row.Version == version && row.Installed
							}) {
							t.Fatalf("native could not inspect Go installation: %s %s (%v)", listing.Stdout, listing.Stderr, err)
						}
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

func privateExtensionReceipt(t *testing.T, prefix, binary string) map[string]any {
	t.Helper()
	namespace := filepath.Join(prefix, "lib", binary)
	link, err := os.Readlink(filepath.Join(prefix, "bin", binary))
	if err != nil || link != filepath.Join("..", "lib", binary, "current", binary) {
		t.Fatalf("command link = %q (%v)", link, err)
	}
	target, err := os.Readlink(filepath.Join(namespace, "current"))
	if err != nil || !strings.HasPrefix(target, "releases/") {
		t.Fatalf("current link = %q (%v)", target, err)
	}
	receiptPath := filepath.Join(namespace, target, nativeReceiptName)
	info, err := os.Stat(receiptPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("receipt mode wrong: %v (%v)", info, err)
	}
	body, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	var receipt map[string]any
	canonical, err := filepath.EvalSymlinks(prefix)
	if err != nil || json.Unmarshal(body, &receipt) != nil || receipt["prefix"] != canonical || receipt["release_id"] != filepath.Base(target) {
		t.Fatalf("invalid receipt identity: %s (%v)", body, err)
	}
	delete(receipt, "release_id")
	delete(receipt, "prefix")
	return receipt
}

func checkFreshExtensionRefusals(t *testing.T, world, product, binary, archive, manifest string) {
	t.Helper()
	install := func(prefix, running string) error {
		_, err := InstallFreshLocalExtension(t.Context(), product, prefix, archive, manifest, release.NativeAlpha, running)
		return err
	}
	incompatible := filepath.Join(world, "incompatible")
	var required *LocalExtensionCLIRequired
	if err := install(incompatible, "0.0.0"); !errors.As(err, &required) {
		t.Fatalf("CLI floor refusal = %v", err)
	}
	if _, err := os.Lstat(incompatible); !os.IsNotExist(err) {
		t.Fatalf("CLI floor refusal created a prefix (%v)", err)
	}

	foreign := filepath.Join(world, "foreign")
	command := filepath.Join(foreign, "bin", binary)
	if err := os.MkdirAll(filepath.Dir(command), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(command, []byte("foreign command"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := install(foreign, "1.2.3"); err == nil {
		t.Fatal("foreign command was accepted")
	}
	if got, err := os.ReadFile(command); err != nil || string(got) != "foreign command" {
		t.Fatalf("foreign command changed: %q (%v)", got, err)
	}
	if _, err := os.Lstat(filepath.Join(foreign, "lib")); !os.IsNotExist(err) {
		t.Fatalf("foreign command refusal created a layout (%v)", err)
	}

	contended := filepath.Join(world, "contended")
	root := filepath.Join(contended, "lib", binary)
	releases := filepath.Join(root, "releases")
	if err := os.MkdirAll(releases, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(contended, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	control, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	lock, err := openNativeInstallLock(control)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := install(contended, "1.2.3"); err == nil || !strings.Contains(err.Error(), "Cannot acquire publication lock") {
		t.Fatalf("contention = %v", err)
	}
	if got, err := os.ReadDir(releases); err != nil || len(got) != 0 {
		t.Fatalf("contended installation staged a release: %v (%v)", got, err)
	}
}
