//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestOfflineOpsActivationMatchesNative(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !supported {
		t.Skip("native release target unavailable")
	}
	command := filepath.Join(world, "fixture-tmt")
	build := clitest.FixtureBuild(t.Context(), "-tags", "nativecompat", "-o", command, "../../../cmd/tmt-go")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build private Go CLI: %v\n%s", err, output)
	}
	const binary = "tmt-ops"
	artifact := []byte("private Ops fixture, never executed")
	base, baseManifest := offlineActivationArchive(t, world, "private-ops", target, "1.2.3", binary, binary, artifact, "base")
	next, nextManifest := offlineActivationArchive(t, world, "next-ops", target, "1.2.4", binary, binary, artifact, "next")
	wrong, wrongManifest := offlineActivationArchive(t, world, "wrong-target", target+"-other", "1.2.3", binary, binary, artifact, "refused")
	requires, requiresManifest := offlineActivationArchive(t, world, "requires-newer", target, "1.2.3", binary, binary, artifact, "refused",
		extensionArchiveTestEntry{name: extensionUsesFile, body: `{"version":1,"uses":[],"requiresCli":">=999.0.0"}`, mode: 0644})
	var goReceipts []map[string]any
	for _, rt := range []struct{ name, path string }{{"go", command}, {"native", os.Getenv("TMT_GO_PARITY_NATIVE")}} {
		t.Run(rt.name, func(t *testing.T) {
			if rt.path == "" {
				t.Skip("native installer oracle unavailable")
			}
			root := filepath.Join(world, rt.name)
			prefix := filepath.Join(root, "prefix")
			run := func(installPrefix, archive, manifest string, extra ...string) ports.Bounded {
				t.Helper()
				args := []string{"__native-install", "--product", "ops", "--archive", archive, "--manifest", manifest,
					"--prefix", installPrefix, "--channel", "stable"}
				out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: rt.path, Args: append(args, extra...), Dir: world, Timeout: 15 * time.Second, MaxOut: 16 << 10,
					Env: []string{"HOME=" + filepath.Join(root, "home"), "XDG_CONFIG_HOME=" + filepath.Join(root, "xdg"),
						"TMT_HOME=" + filepath.Join(root, "core"), "TMT_GO_HOME=" + filepath.Join(root, "go-core")},
				})
				if err != nil || out.Truncated {
					t.Fatalf("offline Ops invocation: %v (truncated=%v)", err, out.Truncated)
				}
				return out
			}
			refuse := func(installPrefix, archive, manifest, detail string) {
				t.Helper()
				out := run(installPrefix, archive, manifest, "--json")
				if out.ExitCode != 1 || !strings.Contains(string(out.Stdout), detail) {
					t.Fatalf("refusal: exit=%d stdout=%q stderr=%q, want %q", out.ExitCode, out.Stdout, out.Stderr, detail)
				}
			}
			for _, tc := range []struct{ name, archive, manifest, detail string }{
				{"wrong-target", wrong, wrongManifest, "Native archive metadata or target does not match."},
				{"requires-cli", requires, requiresManifest, "ops requires tmt 999.0.0 or newer; running tmt"},
			} {
				absent := filepath.Join(root, tc.name)
				refuse(absent, tc.archive, tc.manifest, tc.detail)
				if _, err := os.Lstat(absent); !os.IsNotExist(err) {
					t.Fatalf("artifact refusal opened prefix %s: %v", tc.name, err)
				}
			}
			link := filepath.Join(prefix, "bin", binary)
			control := filepath.Join(prefix, "lib", binary)
			apply := func(archive, manifest, version string, changed bool, flags ...string) (string, map[string]any) {
				t.Helper()
				out := run(prefix, archive, manifest, append([]string{"--json"}, flags...)...)
				want, err := json.Marshal(OfflineCLIInstallation{Executable: link, Version: version, Changed: changed})
				if err != nil || out.ExitCode != 0 || string(out.Stdout) != string(want)+"\n" {
					t.Fatalf("activation: exit=%d stdout=%q stderr=%q, want %s", out.ExitCode, out.Stdout, out.Stderr, want)
				}
				if target, err := os.Readlink(link); err != nil || target != localExtensionCommandTarget(binary) {
					t.Fatalf("command link %q (%v)", target, err)
				}
				current, err := os.Readlink(filepath.Join(control, "current"))
				if err != nil {
					t.Fatal(err)
				}
				body, err := os.ReadFile(filepath.Join(control, current, nativeReceiptName))
				if err != nil {
					t.Fatal(err)
				}
				var state map[string]any
				if err := json.Unmarshal(body, &state); err != nil {
					t.Fatal(err)
				}
				if state["source"] != "local-archive" || state["prefix"] != prefix || state["release_id"] != filepath.Base(current) {
					t.Fatalf("invalid receipt ownership: %v", state)
				}
				delete(state, "prefix")
				delete(state, "release_id")
				return current, state
			}
			first, installed := apply(base, baseManifest, "1.2.3", true)
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			replayID, replay := apply(base, baseManifest, "1.2.3", false)
			pinID, pinned := apply(base, baseManifest, "1.2.3", true, "--pin")
			refuse(prefix, next, nextManifest, "The installation is pinned;")
			unpinID, unpinned := apply(base, baseManifest, "1.2.3", true, "--unpin")
			if replayID != first || pinID == first || unpinID == pinID || pinned["pinned_version"] != "1.2.3" || unpinned["pinned_version"] != nil {
				t.Fatalf("version or pin transition mismatch: first %s, replay %s, pin %s, unpin %s", first, replayID, pinID, unpinID)
			}
			nextID, active := apply(next, nextManifest, "1.2.4", true)
			refuse(prefix, base, baseManifest, "does not permit a version downgrade")
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(link, []byte("foreign command"), 0700); err != nil {
				t.Fatal(err)
			}
			refuse(prefix, next, nextManifest, "Refusing to replace")
			if body, err := os.ReadFile(link); err != nil || string(body) != "foreign command" {
				t.Fatalf("foreign command changed: %q (%v)", body, err)
			}
			if current, err := os.Readlink(filepath.Join(control, "current")); err != nil || current != nextID {
				t.Fatalf("refusal changed current pointer: %q (%v)", current, err)
			}
			humanPrefix := "human-ops-" + rt.name
			for _, action := range []string{"✓ Installed", "Current"} {
				out := run(humanPrefix, base, baseManifest)
				want := fmt.Sprintf("%s tmt-ops 1.2.3 at %s/bin/tmt-ops\n", action, humanPrefix)
				if out.ExitCode != 0 || string(out.Stdout) != want {
					t.Fatalf("human report = %q (%q), want %q", out.Stdout, out.Stderr, want)
				}
			}
			receipts := []map[string]any{installed, replay, pinned, unpinned, active}
			if rt.name == "go" {
				goReceipts = receipts
			} else if !reflect.DeepEqual(goReceipts, receipts) {
				t.Fatalf("Ops receipts differ:\nGo: %v\nRust: %v", goReceipts, receipts)
			}
		})
	}
}

func TestOfflineExtensionProductsMatchNative(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !supported {
		t.Skip("native release target unavailable")
	}
	command := filepath.Join(world, "fixture-tmt")
	build := clitest.FixtureBuild(t.Context(), "-tags", "nativecompat", "-o", command, "../../../cmd/tmt-go")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build private Go CLI: %v\n%s", err, output)
	}
	for _, tc := range []struct {
		product string
		files   []extensionArchiveTestEntry
	}{
		{"remote", []extensionArchiveTestEntry{{name: extensionUsesFile, body: `{"version":1,"uses":[],"messageProtocols":[1]}`, mode: 0644}}},
		{"colab", []extensionArchiveTestEntry{
			{name: "dist-hosted/index.html", body: "private hosted HTML", mode: 0644},
			{name: "dist-hosted/THIRD-PARTY-NOTICES.txt", body: "private hosted notices", mode: 0644},
		}},
		{"digest", []extensionArchiveTestEntry{{name: extensionUsesFile, body: `{"version":1,"uses":[]}`, mode: 0644}}},
	} {
		t.Run(tc.product, func(t *testing.T) {
			binary := "tmt-" + tc.product
			// An opaque fixture would fail an execution probe.
			body := []byte("offline private " + tc.product + " payload")
			archive, manifest := offlineActivationArchive(t, world, "private-"+tc.product, target, "1.2.3", binary, binary, body, "notices", tc.files...)
			var goReceipt map[string]any
			for _, rt := range []struct{ name, path string }{{"go", command}, {"native", os.Getenv("TMT_GO_PARITY_NATIVE")}} {
				t.Run(rt.name, func(t *testing.T) {
					if rt.path == "" {
						t.Skip("native installer oracle unavailable")
					}
					root := filepath.Join(world, tc.product+"-"+rt.name)
					prefix := filepath.Join(root, "prefix")
					home, config := filepath.Join(root, "home"), filepath.Join(root, "config")
					coreRoot, goRoot := filepath.Join(root, "core"), filepath.Join(root, "go-core")
					link := filepath.Join(prefix, "bin", binary)
					control := filepath.Join(prefix, "lib", binary)
					args := []string{"__native-install", "--product", tc.product, "--archive", archive, "--manifest", manifest,
						"--prefix", prefix, "--channel", "stable"}
					run := func(extra ...string) ports.Bounded {
						t.Helper()
						result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
							Path: rt.path, Args: append(append([]string(nil), args...), extra...), Dir: world,
							Timeout: 15 * time.Second, MaxOut: 16 << 10,
							Env: []string{"HOME=" + home, "XDG_CONFIG_HOME=" + config, "TMT_HOME=" + coreRoot, "TMT_GO_HOME=" + goRoot},
						})
						if err != nil || result.ExitCode != 0 || result.Truncated {
							t.Fatalf("offline activation: exit=%d stdout=%q stderr=%q error=%v", result.ExitCode, result.Stdout, result.Stderr, err)
						}
						return result
					}
					var current string
					for _, changed := range []bool{true, false} {
						out := run("--json")
						want, err := json.Marshal(OfflineCLIInstallation{Executable: link, Version: "1.2.3", Changed: changed})
						if err != nil || string(out.Stdout) != string(want)+"\n" {
							t.Fatalf("report = %q, want %s (%v)", out.Stdout, want, err)
						}
						path, err := os.Readlink(filepath.Join(control, "current"))
						if err != nil || !changed && path != current {
							t.Fatalf("current = %q (%v), previous %q", path, err, current)
						}
						current = path
						if target, err := os.Readlink(link); err != nil || target != localExtensionCommandTarget(binary) {
							t.Fatalf("command link = %q (%v)", target, err)
						}
						if changed {
							if err := os.Remove(link); err != nil {
								t.Fatal(err)
							}
						}
					}
					if out := run(); string(out.Stdout) != fmt.Sprintf("Current %s 1.2.3 at %s\n", binary, link) {
						t.Fatalf("human report = %q", out.Stdout)
					}
					releaseDir := filepath.Join(control, current)
					payload, err := os.ReadFile(filepath.Join(releaseDir, binary))
					if err != nil || string(payload) != string(body) {
						t.Fatalf("executable bytes differ (%v)", err)
					}
					for _, file := range tc.files {
						path := filepath.Join(releaseDir, file.name)
						info, err := os.Lstat(path)
						if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0644 {
							t.Fatalf("published data entry %s has wrong mode: %v (%v)", file.name, info, err)
						}
						contents, err := os.ReadFile(path)
						if err != nil || string(contents) != file.body {
							t.Fatalf("published data entry %s differs (%v)", file.name, err)
						}
					}
					encoded, err := os.ReadFile(filepath.Join(releaseDir, nativeReceiptName))
					if err != nil {
						t.Fatal(err)
					}
					var receipt map[string]any
					if err := json.Unmarshal(encoded, &receipt); err != nil || receipt["source"] != "local-archive" ||
						receipt["prefix"] != prefix || receipt["release_id"] != filepath.Base(current) {
						t.Fatalf("installed receipt = %s (%v)", encoded, err)
					}
					delete(receipt, "prefix")
					delete(receipt, "release_id")
					if rt.name == "go" {
						goReceipt = receipt
					} else if !reflect.DeepEqual(goReceipt, receipt) {
						t.Fatalf("Go and native receipts differ: %v / %v", goReceipt, receipt)
					}
					for _, path := range []string{home, config, coreRoot, goRoot} {
						if _, err := os.Lstat(path); !os.IsNotExist(err) {
							t.Fatalf("installer touched a private non-prefix root %s (%v)", filepath.Base(path), err)
						}
					}
				})
			}
		})
	}
}
