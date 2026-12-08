package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
		// archive replaces the compressed bytes; the manifest lists the
		// digest of what it returns.
		archive func([]byte) []byte
		// manifest edits the document, rawManifest replaces it.
		manifest    func(map[string]any, string)
		rawManifest string
		// decoderText: the refusal's wording comes from each runtime's
		// decoder, so only the refusal and its effects are compared.
		decoderText bool
		// fileOnly: the refusal is the input file's own bound, which the
		// in-memory published path does not have.
		fileOnly bool
		// early: refused before archive processing, so native creates no
		// prefix either.
		early bool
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
		// Native artifact_tests.rs duplicate_and_missing_required_entries,
		// rejects_empty_and_non_executable_required_files and
		// symlink_path_traversal_and_special_permissions, and decode's entry
		// and directory bounds (artifact.rs:384, :427).
		{name: "missing required file", detail: "Native archive is missing required files.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				*entries = slices.Delete(*entries, 1, 2)
			}},
		{name: "empty required file", detail: "Native archive requires nonempty regular files with safe permissions.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) { (*entries)[1].body = "" }},
		{name: "non-executable command", detail: "Native archive requires nonempty regular files with safe permissions.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) { (*entries)[0].mode = 0644 }},
		{name: "set-user-ID command", detail: "Native archive requires nonempty regular files with safe permissions.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) { (*entries)[0].mode = 04755 }},
		{name: "executable metadata", detail: "Native archive requires nonempty regular files with safe permissions.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) { (*entries)[4].mode = 0755 }},
		{name: "duplicate directory", detail: "Duplicate native archive directory.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				*entries = append(*entries, (*entries)[8])
			}},
		{name: "too many entries", detail: "Native archive has too many entries.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				// Nine healthy entries and 2040 more are 2049: native
				// refuses the first entry past 2048 (artifact.rs:383).
				for i := range 2040 {
					*entries = append(*entries, extensionArchiveTestEntry{
						name: fmt.Sprintf("dist-hosted/extra-%04d.txt", i), body: "x", mode: 0644})
				}
			}},
		// Native rejects_truncated_archive_after_checksum_verification,
		// rejects_compressed_archive_above_the_bound_before_checksum,
		// rejects_expanded_archive_above_the_bound_before_tar_parsing,
		// malformed_manifest_is_rejected_without_touching_archive_or_extracting,
		// cross_product_archives_are_rejected_before_creating_installation_prefix
		// and manifest_selection_rejects_cross_product_claims_and_duplicate_candidates.
		{name: "truncated after checksum", decoderText: true,
			archive: func(compressed []byte) []byte { return compressed[:len(compressed)-16] }},
		{name: "compressed bound", detail: "File exceeds the input bound.", fileOnly: true, early: true,
			archive: func([]byte) []byte { return make([]byte, 64<<20+1) }},
		{name: "expanded bound", detail: "Native archive expansion exceeds its bound.",
			mutate: func(entries *[]extensionArchiveTestEntry, _ *[]string) {
				(*entries)[7].body = strings.Repeat("\x00", 128<<20+1)
			}},
		{name: "malformed manifest", decoderText: true, early: true, rawManifest: `{"artifacts":`},
		// Native artifact.rs metadata (:189-201) reads a member of another
		// kind as null, so the check on that member refuses.
		{name: "artifacts is not an object", detail: "Native archive metadata or target does not match.", early: true,
			manifest: func(document map[string]any, _ string) { document["artifacts"] = []string{} }},
		{name: "checksums is not an object", detail: "Native archive requires a SHA-256 checksum.", early: true,
			manifest: func(document map[string]any, archiveName string) {
				document["artifacts"].(map[string]any)[archiveName].(map[string]any)["checksums"] = "x"
			}},
		{name: "another product's release", detail: "Native archive must belong to exactly one TMT release.", early: true,
			manifest: func(document map[string]any, _ string) {
				document["releases"].([]map[string]any)[0]["app_name"] = "tmt-ops"
			}},
		{name: "two releases claim the archive", detail: "Native archive must belong to exactly one TMT release.", early: true,
			manifest: func(document map[string]any, archiveName string) {
				document["releases"] = append(document["releases"].([]map[string]any),
					map[string]any{"app_name": binary, "app_version": "9.9.9", "artifacts": []string{archiveName}})
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := t.TempDir()
			entries, assets := slices.Clone(healthy), slices.Clone(manifestAssets)
			if tc.mutate != nil {
				tc.mutate(&entries, &assets)
			}
			compressed := writeExtensionArchiveFixture(t, root, entries)
			if tc.archive != nil {
				compressed = tc.archive(compressed)
			}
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
			document := map[string]any{
				"artifacts": map[string]any{archiveName: map[string]any{
					"kind": "executable-zip", "name": archiveName, "target_triples": []string{manifestTarget},
					"checksums": map[string]string{"sha256": digest}, "assets": assetPaths,
				}},
				"releases": []map[string]any{{"app_name": binary, "app_version": version, "artifacts": []string{archiveName}}},
			}
			if tc.manifest != nil {
				tc.manifest(document, archiveName)
			}
			body, err := json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			if tc.rawManifest != "" {
				body = []byte(tc.rawManifest)
			}
			refused := tc.detail != "" || tc.decoderText
			// A decoder-worded refusal is any refusal; the rest are exact.
			refusal := func(err error) bool {
				return err != nil && (tc.decoderText || err.Error() == tc.detail)
			}
			manifest := filepath.Join(world, "dist-manifest.json")
			if err := os.WriteFile(manifest, body, 0600); err != nil {
				t.Fatal(err)
			}
			got, err := verifyLocalExtensionArchive(product, manifest, archive, target)
			if !refused {
				if err != nil || got.name != archiveName || got.version != version || got.target != target ||
					got.digest != digest || got.requiresCLI != ">=0.0.1" || len(got.files) != len(healthy)-1 ||
					!got.files[binary].executable || string(got.files[binary].body) != healthy[0].body ||
					got.files["dist-hosted/index.html"].executable || len(got.files["dist-hosted/index.html"].body) != 0 {
					t.Fatalf("invalid verified metadata or payload: %+v (%v)", got, err)
				}
			} else if !refusal(err) || got.files != nil {
				t.Fatalf("verification = %+v (%v), want %q", got, err, tc.detail)
			}
			if !tc.linkedInput && !tc.fileOnly {
				provenance := release.NativeReleaseEvidence{Channel: release.NativeAlpha, Version: version, ArchiveName: archiveName,
					ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(compressed)), Target: target, ReleaseID: 42,
					ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(body))}
				acquire := func(_ context.Context, name string, channel release.NativeChannel, exact, requestedTarget string,
					_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
					if name != product || channel != provenance.Channel || exact != version || requestedTarget != target {
						t.Fatal("acquisition did not preserve the selected identity")
					}
					return provenance, checks.Verify(provenance, body, compressed)
				}
				published, err := acquirePublishedExtension(t.Context(), acquire, product, release.NativeAlpha, version, target, nil, nil)
				if !refused {
					got.provenance = &provenance
					if err != nil || !reflect.DeepEqual(published, got) {
						t.Fatalf("published payload = %+v (%v)", published, err)
					}
				} else if !refusal(err) || published.files != nil || published.provenance != nil {
					t.Fatalf("published refusal returned evidence or payload: %+v (%v)", published, err)
				}
			}

			if stored, err := os.ReadFile(payload); err != nil || !bytes.Equal(stored, compressed) {
				t.Fatalf("archive bytes changed: %v", err)
			}
			if stored, err := os.ReadFile(manifest); err != nil || !bytes.Equal(stored, body) {
				t.Fatalf("manifest bytes changed: %v", err)
			}
			goPrefix := filepath.Join(world, "go-prefix")
			if !flavor.Trial {
				result, installErr := InstallLocalExtension(t.Context(), product, goPrefix, archive, manifest, release.NativeAlpha, "1.2.3", nil)
				if refused {
					if !refusal(installErr) {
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
					before := snapshotExtensionPrefix(t, goPrefix)
					replayed, err := InstallLocalExtension(t.Context(), product, goPrefix, archive, manifest, "", "1.2.3", nil)
					if err != nil || replayed.Changed || replayed.Version != version || !reflect.DeepEqual(before, snapshotExtensionPrefix(t, goPrefix)) {
						t.Fatalf("exact replay changed the installation: %+v (%v)", replayed, err)
					}
				}
			}
			var replacementPrefix string
			if !refused && !flavor.Trial {
				t.Run("Go replacement retains its exact predecessor", func(t *testing.T) {
					replacementPrefix = checkGoExtensionReplacement(t, world, product, binary, archive, manifest)
				})
			}

			var goRepair map[string]any
			if !refused && !flavor.Trial {
				t.Run("Go local archive repair", func(t *testing.T) {
					repairPrefix := filepath.Join(t.TempDir(), "repair-prefix")
					run := func(archive, manifest string, repairing bool) (localRepairProbeResult, error) {
						if repairing {
							result, err := RepairLocalExtension(t.Context(), product, repairPrefix, archive, manifest, "1.2.3")
							return localRepairProbeResult{Changed: &result.Changed, Version: result.Version, RetainedRelease: result.RetainedRelease}, err
						}
						result, err := InstallLocalExtension(t.Context(), product, repairPrefix, archive, manifest, "", "1.2.3", nil)
						return localRepairProbeResult{Changed: &result.Changed, Version: result.Version}, err
					}
					goRepair = checkLocalArchiveRepair(t, repairPrefix, binary, archive, manifest, run, func() {
						checkStaleLocalRepair(t, repairPrefix, product, binary, archive, manifest, target)
					})
				})
			}

			// Native gets its own prefix. Only its CLI publishes a valid fixture.
			if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
				prefix := filepath.Join(world, "native-prefix")
				nativeInstall := ports.ProcessSpec{
					Path: native, Dir: world, Timeout: 8 * time.Second, MaxOut: 32 << 10,
					Args: []string{"extension", "install", product, "--channel", "alpha", "--archive", archive,
						"--manifest", manifest, "--prefix", prefix, "--yes", "--json"},
					Env: []string{"HOME=" + filepath.Join(world, "home"), "TMT_HOME=" + filepath.Join(world, "core"),
						"TMT_GO_HOME=" + filepath.Join(world, "go"), "TMUX_TMPDIR=" + filepath.Join(world, "tmux")},
				}
				result, err := clitest.RunSpec(t.Context(), nativeInstall)
				if err != nil {
					t.Fatal(err)
				}
				if !refused {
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
					t.Run("native predecessor retention", func(t *testing.T) {
						checkNativeExtensionPredecessor(t, nativeInstall, prefix, binary, manifest, replacementPrefix)
					})
					t.Run("native local archive repair", func(t *testing.T) {
						nativeRepair := checkNativeExtensionLocalRepair(t, nativeInstall, prefix, binary, archive, manifest)
						if goRepair != nil && !reflect.DeepEqual(goRepair, nativeRepair) {
							t.Fatalf("repair receipts differ: native %+v, Go %+v", nativeRepair, goRepair)
						}
					})
					t.Run("same-release replay", func(t *testing.T) {
						checkPairedLocalExtensionReplay(t, nativeInstall, prefix, goPrefix, product, binary, archive, manifest)
					})
				} else {
					if result.ExitCode != 1 || !bytes.Contains(result.Stdout, []byte(tc.detail)) ||
						!bytes.Contains(result.Stdout, []byte(`"error"`)) {
						t.Fatalf("native exit %d, want %q: %s %s", result.ExitCode, tc.detail, result.Stdout, result.Stderr)
					}
					if _, err := os.Lstat(prefix); tc.early && !os.IsNotExist(err) {
						t.Fatalf("native provisioned a prefix for an archive refused before processing (%v)", err)
					}
					if _, err := os.Lstat(filepath.Join(prefix, "bin", binary)); !os.IsNotExist(err) {
						t.Fatalf("rejected native archive published a command (%v)", err)
					}
				}
			} else if !refused && !flavor.Trial {
				t.Run("same-release replay", func(t *testing.T) {
					checkPairedLocalExtensionReplay(t, ports.ProcessSpec{Dir: world}, "", goPrefix, product, binary, archive, manifest)
				})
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
		_, err := InstallLocalExtension(t.Context(), product, prefix, archive, manifest, release.NativeAlpha, running, nil)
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

func seedExtensionReplayReceipt(t *testing.T, prefix, binary string) string {
	t.Helper()
	receipt := filepath.Join(prefix, "lib", binary, "current", nativeReceiptName)
	body, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	// A valid installed pin and publisher receipt must survive a local retry.
	fields["pinned_version"] = fields["version"]
	fields["source"] = map[string]any{"kind": "github-release", "repository": "tmt-ninja/tmt",
		"release_id": 17, "manifest_sha256": strings.Repeat("0", 64)}
	body, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receipt, body, 0600); err != nil {
		t.Fatal(err)
	}
	version, _ := fields["version"].(string)
	return version
}

func checkPairedLocalExtensionReplay(t *testing.T, spec ports.ProcessSpec, prefix, goPrefix, product, binary, archive, manifest string) {
	t.Helper()
	var goBefore map[string]extensionPrefixEntry
	if !flavor.Trial {
		version := seedExtensionReplayReceipt(t, goPrefix, binary)
		goBefore = snapshotExtensionPrefix(t, goPrefix)
		replay, err := InstallLocalExtension(t.Context(), product, goPrefix, archive, manifest, "", "1.2.3", nil)
		if err != nil || replay.Changed || replay.Version != version || !reflect.DeepEqual(goBefore, snapshotExtensionPrefix(t, goPrefix)) {
			t.Fatalf("Go pinned replay changed the prefix: %+v (%v)", replay, err)
		}
	}

	// Another empty gzip member changes archive integrity without changing the
	// extracted file bytes or the manifest's target and version.
	alternate := t.TempDir()
	compressed, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.NewBuffer(compressed)
	if err := gzip.NewWriter(other).Close(); err != nil {
		t.Fatal(err)
	}
	archiveName := filepath.Base(archive)
	newArchive, newManifest := filepath.Join(alternate, archiveName), filepath.Join(alternate, filepath.Base(manifest))
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Artifacts map[string]map[string]json.RawMessage `json:"artifacts"`
		Releases  json.RawMessage                       `json:"releases"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	digests, err := json.Marshal(map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(other.Bytes()))})
	if err != nil {
		t.Fatal(err)
	}
	wire.Artifacts[archiveName]["checksums"] = digests
	data, err = json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string][]byte{newArchive: other.Bytes(), newManifest: data} {
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if prefix != "" {
		checkNativeExtensionReplay(t, spec, prefix, binary, archive, manifest, newArchive, newManifest)
	}

	if !flavor.Trial {
		const message = "Installed target or equal-version artifact integrity does not match."
		if _, err := InstallLocalExtension(t.Context(), product, goPrefix, newArchive, newManifest, "", "1.2.3", nil); err == nil || err.Error() != message {
			t.Fatalf("Go changed archive = %v, want %q", err, message)
		}
		if after := snapshotExtensionPrefix(t, goPrefix); !reflect.DeepEqual(after, goBefore) {
			t.Fatal("Go integrity refusal changed the prefix")
		}
		checkLocalExtensionReplayDrift(t, goPrefix, product, binary, archive, manifest)
		goCommand := filepath.Join(goPrefix, "bin", binary)
		if err := os.Rename(goCommand, filepath.Join(spec.Dir, "held-go-command")); err != nil {
			t.Fatal(err)
		}
		goBefore = snapshotExtensionPrefix(t, goPrefix)
		_, err := InstallLocalExtension(t.Context(), product, goPrefix, archive, manifest, "", "1.2.3", nil)
		var conflict *LocalExtensionSlotConflict
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "has an activation but no command link") ||
			!reflect.DeepEqual(goBefore, snapshotExtensionPrefix(t, goPrefix)) {
			t.Fatalf("Go missing command = %v", err)
		}
		if err := os.Symlink("foreign", goCommand); err != nil {
			t.Fatal(err)
		}
		goBefore = snapshotExtensionPrefix(t, goPrefix)
		_, err = InstallLocalExtension(t.Context(), product, goPrefix, archive, manifest, "", "1.2.3", nil)
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "Refusing to replace") ||
			!reflect.DeepEqual(goBefore, snapshotExtensionPrefix(t, goPrefix)) {
			t.Fatalf("Go foreign command = %v", err)
		}
	}
}

func checkNativeExtensionReplay(t *testing.T, spec ports.ProcessSpec, prefix, binary, archive, manifest, newArchive, newManifest string) {
	t.Helper()
	command := filepath.Join(prefix, "bin", binary)
	version := seedExtensionReplayReceipt(t, prefix, binary)
	before := snapshotExtensionPrefix(t, prefix)
	run := func(spec ports.ProcessSpec) ports.Bounded {
		t.Helper()
		got, err := clitest.RunSpec(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// With no explicit channel, the current receipt selects it.
	spec.Args = slices.Delete(slices.Clone(spec.Args), 3, 5)
	replay := run(spec)
	var result struct {
		Changed *bool
		Version string
	}
	if replay.ExitCode != 0 || json.Unmarshal(replay.Stdout, &result) != nil || result.Changed == nil ||
		*result.Changed || result.Version != version {
		t.Fatalf("native replay = %d %s %s", replay.ExitCode, replay.Stdout, replay.Stderr)
	}
	if after := snapshotExtensionPrefix(t, prefix); !reflect.DeepEqual(after, before) {
		t.Fatal("native replay changed a prefix entry")
	}

	pinned := run(extensionFixtureArgs(spec, manifest, extensionManifestVersion(t, manifest, "2.0.0-alpha.1")))
	if pinned.ExitCode != 1 || !bytes.Contains(pinned.Stdout, []byte("The installation is pinned; explicitly select a version or unpin it.")) ||
		!reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
		t.Fatalf("native pinned replacement = %d %s %s", pinned.ExitCode, pinned.Stdout, pinned.Stderr)
	}

	changed := spec
	changed.Args = slices.Clone(spec.Args)
	for i, arg := range changed.Args {
		switch arg {
		case archive:
			changed.Args[i] = newArchive
		case manifest:
			changed.Args[i] = newManifest
		}
	}
	refused := run(changed)
	if refused.ExitCode != 1 || !bytes.Contains(refused.Stdout, []byte("Installed target or equal-version artifact integrity does not match.")) {
		t.Fatalf("changed archive = %d %s %s", refused.ExitCode, refused.Stdout, refused.Stderr)
	}
	if after := snapshotExtensionPrefix(t, prefix); !reflect.DeepEqual(after, before) {
		t.Fatal("native integrity refusal changed a prefix entry")
	}

	held := filepath.Join(spec.Dir, "held-command")
	if err := os.Rename(command, held); err != nil {
		t.Fatal(err)
	}
	before = snapshotExtensionPrefix(t, prefix)
	missing := run(spec)
	if missing.ExitCode != 1 || !bytes.Contains(missing.Stdout, []byte("EXTENSION_INSTALLATION_INVALID")) ||
		!bytes.Contains(missing.Stdout, []byte("has an activation but no command link")) {
		t.Fatalf("missing command = %d %s %s", missing.ExitCode, missing.Stdout, missing.Stderr)
	}
	if after := snapshotExtensionPrefix(t, prefix); !reflect.DeepEqual(after, before) {
		t.Fatal("native partial-slot refusal changed a prefix entry")
	}
}

func checkLocalExtensionReplayDrift(t *testing.T, prefix, product, binary, archive, manifest string) {
	t.Helper()
	expected, err := observeLocalExtensionSelection(prefix, product, binary)
	if err != nil {
		t.Fatal(err)
	}
	target, _ := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	candidate, err := verifyLocalExtensionArchive(product, manifest, archive, target)
	if err != nil {
		t.Fatal(err)
	}
	next := candidate
	next.version = "2.0.0-alpha.1"
	before := snapshotExtensionPrefix(t, prefix)
	if _, err := updateLocalExtension(t.Context(), expected, product, binary, release.NativeAlpha, next); err == nil ||
		err.Error() != "The installation is pinned; explicitly select a version or unpin it." || !reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
		t.Fatalf("pinned replacement = %v", err)
	}
	receipt := filepath.Join(prefix, "lib", binary, "current", nativeReceiptName)
	body, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receipt, append(body, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	before = snapshotExtensionPrefix(t, prefix)
	if _, err := updateLocalExtension(t.Context(), expected, product, binary, release.NativeAlpha, candidate); !errors.Is(err, errNativeReleaseChanged) ||
		!reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
		t.Fatalf("drifted receipt replay = %v", err)
	}
}

type extensionPrefixEntry struct {
	mode     fs.FileMode
	content  string
	modified time.Time
}

func snapshotExtensionPrefix(t *testing.T, prefix string) map[string]extensionPrefixEntry {
	t.Helper()
	result := make(map[string]extensionPrefixEntry)
	err := filepath.WalkDir(prefix, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		snapshot := extensionPrefixEntry{mode: info.Mode(), modified: info.ModTime()}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			snapshot.content, err = os.Readlink(path)
		case info.Mode().IsRegular():
			var body []byte
			body, err = os.ReadFile(path)
			snapshot.content = string(body)
		}
		result[path] = snapshot
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func checkNativeExtensionPredecessor(t *testing.T, spec ports.ProcessSpec, oldPrefix, binary, manifest, goPrefix string) {
	t.Helper()
	prefix := filepath.Join(t.TempDir(), "replacement-prefix")
	spec.Args = slices.Clone(spec.Args)
	for i, arg := range spec.Args {
		if arg == oldPrefix {
			spec.Args[i] = prefix
		}
	}
	namespace := filepath.Join(prefix, "lib", binary)
	generations := filepath.Join(namespace, "releases")
	run := func(version string) ports.Bounded {
		t.Helper()
		request := extensionFixtureArgs(spec, manifest, extensionManifestVersion(t, manifest, version))
		got, err := clitest.RunSpec(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	install := func(version string) string {
		t.Helper()
		got := run(version)
		var report struct {
			Changed bool
			Version string
		}
		if got.ExitCode != 0 || json.Unmarshal(got.Stdout, &report) != nil || !report.Changed || report.Version != version {
			t.Fatalf("native install %s = %d %s %s", version, got.ExitCode, got.Stdout, got.Stderr)
		}
		current, err := os.Readlink(filepath.Join(namespace, "current"))
		if err != nil || !strings.HasPrefix(current, "releases/") {
			t.Fatalf("current = %q (%v)", current, err)
		}
		return filepath.Join(namespace, current)
	}
	first := install("1.2.3-alpha.4")
	firstBefore := snapshotExtensionPrefix(t, first)
	for _, refusal := range []struct{ version, message string }{
		{"1.2.3-alpha.3", "Native installation does not permit a version downgrade."},
		{"1.2.3-alpha.4+another-build", "Build metadata alone cannot select a different installed release."},
	} {
		before := snapshotExtensionPrefix(t, prefix)
		got := run(refusal.version)
		if got.ExitCode != 1 || !bytes.Contains(got.Stdout, []byte(refusal.message)) ||
			!reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
			t.Fatalf("native refusal for %s = %d %s %s", refusal.version, got.ExitCode, got.Stdout, got.Stderr)
		}
	}
	second := install("1.2.3-alpha.5")
	if first == second || !reflect.DeepEqual(firstBefore, snapshotExtensionPrefix(t, first)) {
		t.Fatal("the first replacement did not preserve its exact predecessor")
	}
	secondBefore := snapshotExtensionPrefix(t, second)
	checkSurvivors := seedExtensionRetentionSurvivors(t, generations)
	third := install("1.2.3-alpha.6")
	if third == second || !reflect.DeepEqual(secondBefore, snapshotExtensionPrefix(t, second)) {
		t.Fatal("the second replacement did not preserve its exact predecessor")
	}
	if _, err := os.Lstat(first); !os.IsNotExist(err) {
		t.Fatalf("the older verified release survived native retention (%v)", err)
	}
	checkSurvivors()
	if goPrefix != "" {
		nativeReceipt := privateExtensionReceipt(t, prefix, binary)
		goReceipt := privateExtensionReceipt(t, goPrefix, binary)
		if !reflect.DeepEqual(nativeReceipt, goReceipt) {
			t.Fatalf("replacement receipts differ: native %+v, Go %+v", nativeReceipt, goReceipt)
		}
	}
}

func seedExtensionRetentionSurvivors(t *testing.T, releases string) func() {
	t.Helper()
	damaged := filepath.Join(releases, "91b19dce-ac3b-4db1-ab40-1cd5a477ed56")
	foreign := filepath.Join(releases, "foreign")
	for _, path := range []string{damaged, foreign} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, nativeReceiptName), []byte("unowned fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	linked := filepath.Join(releases, "79148e95-19b9-493a-b629-34db84e71feb")
	if err := os.Symlink(foreign, linked); err != nil {
		t.Fatal(err)
	}
	damagedBefore, foreignBefore := snapshotExtensionPrefix(t, damaged), snapshotExtensionPrefix(t, foreign)
	return func() {
		t.Helper()
		if !reflect.DeepEqual(damagedBefore, snapshotExtensionPrefix(t, damaged)) ||
			!reflect.DeepEqual(foreignBefore, snapshotExtensionPrefix(t, foreign)) {
			t.Fatal("retention changed a damaged or foreign generation")
		}
		if target, err := os.Readlink(linked); err != nil || target != foreign {
			t.Fatalf("retention changed the linked generation: %q (%v)", target, err)
		}
	}
}

func extensionFixtureArgs(spec ports.ProcessSpec, old, replacement string) ports.ProcessSpec {
	spec.Args = slices.Clone(spec.Args)
	for i, arg := range spec.Args {
		if arg == old {
			spec.Args[i] = replacement
		}
	}
	return spec
}

func extensionManifestVersion(t *testing.T, manifest, version string) string {
	t.Helper()
	original, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	var releases []map[string]any
	if err := json.Unmarshal(original, &wire); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wire["releases"], &releases); err != nil {
		t.Fatal(err)
	}
	releases[0]["app_version"] = version
	wire["releases"], err = json.Marshal(releases)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	newManifest := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(newManifest, body, 0600); err != nil {
		t.Fatal(err)
	}
	return newManifest
}

func checkGoExtensionReplacement(t *testing.T, world, product, binary, archive, manifest string) string {
	t.Helper()
	prefix := filepath.Join(world, "go-replacement")
	install := func(version string) (LocalExtensionInstallation, error) {
		t.Helper()
		return InstallLocalExtension(t.Context(), product, prefix, archive, extensionManifestVersion(t, manifest, version), "", "1.2.3", nil)
	}
	activate := func(version string) string {
		t.Helper()
		got, err := install(version)
		if err != nil || !got.Changed || got.Version != version {
			t.Fatalf("Go install %s = %+v (%v)", version, got, err)
		}
		namespace := filepath.Join(prefix, "lib", binary)
		target, err := os.Readlink(filepath.Join(namespace, "current"))
		if err != nil || !strings.HasPrefix(target, "releases/") {
			t.Fatalf("Go current = %q (%v)", target, err)
		}
		return filepath.Join(namespace, target)
	}
	first := activate("1.2.3-alpha.4")
	command := filepath.Join(prefix, "bin", binary)
	link, err := os.Lstat(command)
	if err != nil {
		t.Fatal(err)
	}
	firstBefore := snapshotExtensionPrefix(t, first)
	refuse := func(version, message string) {
		t.Helper()
		before := snapshotExtensionPrefix(t, prefix)
		if got, err := install(version); got.Changed || err == nil || err.Error() != message {
			t.Fatalf("Go refusal for %s = %+v (%v), want %q", version, got, err, message)
		}
		if after := snapshotExtensionPrefix(t, prefix); !reflect.DeepEqual(after, before) {
			t.Fatalf("refusal for %s changed prefix state", version)
		}
	}
	refuse("1.2.3-alpha.3", "Native installation does not permit a version downgrade.")
	refuse("1.2.3-alpha.4+another-build", "Build metadata alone cannot select a different installed release.")

	second := activate("1.2.3-alpha.5")
	if first == second || !reflect.DeepEqual(firstBefore, snapshotExtensionPrefix(t, first)) {
		t.Fatal("Go replacement changed its first exact predecessor")
	}
	secondBefore := snapshotExtensionPrefix(t, second)
	checkSurvivors := seedExtensionRetentionSurvivors(t, filepath.Dir(first))
	third := activate("1.2.3-alpha.6")
	if second == third || first == third || !reflect.DeepEqual(secondBefore, snapshotExtensionPrefix(t, second)) {
		t.Fatal("Go replacement changed its exact predecessor")
	}
	if _, err := os.Lstat(first); !os.IsNotExist(err) {
		t.Fatalf("Go retention kept the older verified release: %v", err)
	}
	checkSurvivors()
	if live, err := os.Lstat(command); err != nil || !os.SameFile(live, link) {
		t.Fatalf("Go replacement changed the existing command link (%v)", err)
	}
	return prefix
}

type localRepairProbeResult struct {
	Changed         *bool
	RetainedRelease *string
	Version         string
}

func checkNativeExtensionLocalRepair(t *testing.T, install ports.ProcessSpec, originalPrefix, binary, archive, manifest string) map[string]any {
	t.Helper()
	prefix := filepath.Join(t.TempDir(), "repair-prefix")
	install = extensionFixtureArgs(install, originalPrefix, prefix)
	run := func(candidate, metadata string, repairing bool) (localRepairProbeResult, error) {
		request := extensionFixtureArgs(extensionFixtureArgs(install, archive, candidate), manifest, metadata)
		if repairing {
			request.Args = append(slices.Delete(request.Args, 3, 5), "--repair")
		}
		got, err := clitest.RunSpec(t.Context(), request)
		var result localRepairProbeResult
		if err != nil {
			return result, err
		}
		if got.ExitCode != 0 {
			return result, fmt.Errorf("native exit %d: %s %s", got.ExitCode, got.Stdout, got.Stderr)
		}
		err = json.Unmarshal(got.Stdout, &result)
		return result, err
	}
	return checkLocalArchiveRepair(t, prefix, binary, archive, manifest, run, nil)
}

func checkLocalArchiveRepair(t *testing.T, prefix, binary, archive, manifest string,
	run func(string, string, bool) (localRepairProbeResult, error), checkDrift func()) map[string]any {
	t.Helper()
	world := t.TempDir()
	checkResult := func(candidate, metadata string, repairing, changed bool) localRepairProbeResult {
		t.Helper()
		result, err := run(candidate, metadata, repairing)
		if err != nil || result.Changed == nil || *result.Changed != changed {
			t.Fatalf("repair output = %+v (%v), want changed=%v", result, err, changed)
		}
		return result
	}
	checkResult(archive, manifest, false, true)
	before := snapshotExtensionPrefix(t, prefix)
	healthy := checkResult(filepath.Join(world, "absent.tar.gz"), filepath.Join(world, "absent.json"), true, false)
	if healthy.RetainedRelease != nil || !reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
		t.Fatal("verified repair attempted acquisition or changed the prefix")
	}

	namespace := filepath.Join(prefix, "lib", binary)
	current := filepath.Join(namespace, "current")
	previous, err := filepath.EvalSymlinks(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(previous, binary), []byte("private damaged binary"), 0755); err != nil {
		t.Fatal(err)
	}
	refuse := func(metadata, message string) {
		t.Helper()
		before := snapshotExtensionPrefix(t, prefix)
		_, err := run(archive, metadata, true)
		if err == nil || !strings.Contains(err.Error(), message) || !reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
			t.Fatalf("repair refusal = %v, want %q with unchanged prefix", err, message)
		}
	}
	refuse(extensionManifestVersion(t, manifest, "2.0.0-alpha.1"),
		"The original release artifact does not match its receipt; repair was refused.")
	receipt := filepath.Join(previous, nativeReceiptName)
	original, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	version := seedExtensionReplayReceipt(t, prefix, binary)
	refuse(manifest, "GitHub-provenance repair must acquire the original GitHub release, not a local archive.")
	var local map[string]any
	if err := json.Unmarshal(original, &local); err != nil {
		t.Fatal(err)
	}
	local["pinned_version"] = version
	body, err := json.Marshal(local)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receipt, body, 0600); err != nil {
		t.Fatal(err)
	}
	unsafe := filepath.Join(previous, "unsafe")
	if err := os.Symlink(filepath.Join(world, "absent-link-target"), unsafe); err != nil {
		t.Fatal(err)
	}
	refuse(manifest, "Repair refused: an installation entry has unsafe ownership, type or permissions.")
	if err := os.Rename(unsafe, filepath.Join(world, "held-unsafe-link")); err != nil {
		t.Fatal(err)
	}
	if checkDrift != nil {
		checkDrift()
	}

	command := filepath.Join(prefix, "bin", binary)
	if err := os.Rename(command, filepath.Join(world, "held-command")); err != nil {
		t.Fatal(err)
	}
	damaged := snapshotExtensionPrefix(t, previous)
	repaired := checkResult(archive, manifest, true, true)
	if repaired.RetainedRelease == nil || *repaired.RetainedRelease != previous || repaired.Version != version ||
		!reflect.DeepEqual(damaged, snapshotExtensionPrefix(t, previous)) {
		t.Fatalf("repair lost its damaged generation: %+v", repaired)
	}
	if target, err := filepath.EvalSymlinks(current); err != nil || target == previous {
		t.Fatalf("repair did not activate a new generation: %q (%v)", target, err)
	}
	verified := privateExtensionReceipt(t, prefix, binary)
	if verified["version"] != version || verified["pinned_version"] != version || verified["source"] != "local-archive" {
		t.Fatalf("repair did not preserve pin and provenance: %+v", verified)
	}
	return verified
}

func checkStaleLocalRepair(t *testing.T, prefix, product, binary, archive, manifest, target string) {
	t.Helper()
	var observed *localExtensionSelection
	err := withExtensionRepairLock(prefix, product, binary, func(_ *os.Root, _ *os.File, live *localExtensionSelection) error {
		observed = live
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := verifyLocalExtensionArchive(product, manifest, archive, target)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(prefix, "lib", binary, "current", nativeReceiptName)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(body, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	before := snapshotExtensionPrefix(t, prefix)
	result, err := publishExtensionRepair(t.Context(), prefix, product, binary, observed, candidate)
	if result.Changed || !errors.Is(err, errExtensionRepairDrift) || !reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
		t.Fatalf("stale repair = %+v (%v)", result, err)
	}
}

func TestWithActiveSkillsReadsExactActiveTree(t *testing.T) {
	if flavor.Trial {
		t.Skip("creating the private fixture requires ordinary installation")
	}
	const product, binary = "ops", "tmt-ops"
	for _, tc := range []string{"exact", "empty", "damaged", "oversize", "new link", "receipt drift", "activation drift", "lock held", "lock absent"} {
		t.Run(tc, func(t *testing.T) {
			world := t.TempDir()
			prefix := filepath.Join(world, "prefix")
			var files []extensionArchiveTestEntry
			if tc != "empty" {
				files = []extensionArchiveTestEntry{
					{name: "skills/demo-more/SKILL.md", body: "More\n", mode: 0644},
					{name: "skills/demo/references/usage.md", body: "Usage\n", mode: 0644},
					{name: "skills/demo/SKILL.md", body: "Demo\n", mode: 0644},
				}
			}
			archive, manifest := writeExtensionInstallInputs(t, world, binary, files...)
			installed, err := InstallLocalExtension(t.Context(), product, prefix, archive, manifest, release.NativeAlpha, "1.2.3", nil)
			if err != nil {
				t.Fatal(err)
			}
			control := filepath.Join(prefix, "lib", binary)
			pointer := filepath.Join(control, "current")
			switch tc {
			case "exact", "empty":
				before := snapshotExtensionPrefix(t, prefix)
				var want []OwnedSkill
				if len(files) != 0 {
					want = []OwnedSkill{
						{Name: "demo", Files: []SkillFile{{Path: "SKILL.md", Content: "Demo\n"}, {Path: "references/usage.md", Content: "Usage\n"}}},
						{Name: "demo-more", Files: []SkillFile{{Path: "SKILL.md", Content: "More\n"}}},
					}
				}
				var got []OwnedSkill
				err := installed.WithActiveSkills(prefix, product, func(bundle []OwnedSkill) {
					got = bundle
					dir, err := os.Open(control)
					if err != nil {
						t.Fatal(err)
					}
					defer dir.Close()
					if lock, err := lockNativeInstallation(dir, os.O_RDWR); err == nil {
						lock.Close()
						t.Fatal("product publication lock was released before skill settlement")
					}
				})
				if err != nil || !slices.EqualFunc(got, want, func(a, b OwnedSkill) bool {
					return a.Name == b.Name && slices.Equal(a.Files, b.Files)
				}) || !reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
					t.Fatalf("verified release skills = %+v (%v), want %+v and unchanged prefix", got, err, want)
				}
			case "lock held", "lock absent":
				if tc == "lock held" {
					dir, err := os.Open(control)
					if err != nil {
						t.Fatal(err)
					}
					defer dir.Close()
					lock, err := lockNativeInstallation(dir, os.O_RDWR)
					if err != nil {
						t.Fatal(err)
					}
					defer lock.Close()
				} else if err := os.Remove(filepath.Join(control, "install.lock")); err != nil {
					t.Fatal(err)
				}
				before := snapshotExtensionPrefix(t, prefix)
				err := installed.WithActiveSkills(prefix, product, func([]OwnedSkill) {
					t.Fatal("unavailable lock admitted skill settlement")
				})
				if err == nil ||
					!reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
					t.Fatalf("lock refusal: %v", err)
				}
			default:
				err := withLockedExtensionSlot(prefix, product, binary, os.O_RDONLY, extensionSlotOptions{},
					func(root *os.Root, _ *os.File, expected *localExtensionSelection) error {
						file := filepath.Join(pointer, "skills", "demo-more", "SKILL.md")
						switch tc {
						case "damaged":
							if err := os.WriteFile(file, []byte("tampered"), 0600); err != nil {
								t.Fatal(err)
							}
						case "oversize":
							if err := os.WriteFile(file, bytes.Repeat([]byte{'x'}, maxOwnedFileBytes+1), 0600); err != nil {
								t.Fatal(err)
							}
						case "new link":
							if err := os.Remove(file); err != nil {
								t.Fatal(err)
							}
							// The target bytes match exactly. Even this link must refuse.
							target := filepath.Join(world, "outside")
							if err := os.WriteFile(target, []byte("More\n"), 0600); err != nil {
								t.Fatal(err)
							}
							if err := os.Symlink(target, file); err != nil {
								t.Fatal(err)
							}
						case "receipt drift":
							receipt := filepath.Join(pointer, nativeReceiptName)
							data, err := os.ReadFile(receipt)
							if err != nil {
								t.Fatal(err)
							}
							if err := os.WriteFile(receipt, append(data, '\n'), 0600); err != nil {
								t.Fatal(err)
							}
						case "activation drift":
							target, err := os.Readlink(pointer)
							if err != nil {
								t.Fatal(err)
							}
							if err := os.Rename(pointer, filepath.Join(world, "held")); err != nil {
								t.Fatal(err)
							}
							if err := os.Symlink(target, pointer); err != nil {
								t.Fatal(err)
							}
						}
						before := snapshotExtensionPrefix(t, prefix)
						got, err := readSelectedExtensionSkills(root, product, binary, expected)
						if err == nil || got != nil || !reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
							t.Fatalf("changed release returned a partial skill tree: %+v (%v)", got, err)
						}
						if tc == "damaged" && !errors.Is(err, errExtensionSkillDigest) ||
							tc == "oversize" && err.Error() != "File exceeds the input bound." ||
							(tc == "receipt drift" || tc == "activation drift") && !errors.Is(err, errNativeReleaseChanged) {
							t.Fatalf("wrong verification failure: %v", err)
						}
						return nil
					})
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
