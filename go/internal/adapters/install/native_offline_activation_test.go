//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"crypto/sha256"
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

func TestOfflineCLIActivationMatchesNative(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !supported {
		t.Skip("native release target unavailable")
	}
	binary := filepath.Join(world, "fixture-tmt")
	build := clitest.FixtureBuild(t.Context(), "-tags", "nativecompat", "-o", binary, "../../../cmd/tmt-go")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build archive executable without running it: %v\n%s", err, output)
	}
	executable, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	baseArchive, baseManifest := offlineActivationArchive(t, world, "private-cli", target, "1.2.3", "tmt-cli", "tmt", executable, "notice")
	otherArchive, otherManifest := offlineActivationArchive(t, world, "altered-cli", target, "1.2.3", "tmt-cli", "tmt", executable, "different")
	oldArchive, oldManifest := offlineActivationArchive(t, world, "old-cli", target, "1.2.2", "tmt-cli", "tmt", executable, "old")
	newArchive, newManifest := offlineActivationArchive(t, world, "next-cli", target, "1.2.4", "tmt-cli", "tmt", executable, "next")
	nonGoArchive, nonGoManifest := offlineActivationArchive(t, world, "opaque-cli", target, "1.2.3", "tmt-cli", "tmt", []byte("not Go TMT"), "notice")
	refusedPrefix := filepath.Join(world, "refused")
	if _, err := InstallOfflineCLI(t.Context(), nonGoArchive, nonGoManifest, refusedPrefix, target, release.NativeStable, false, false); err == nil ||
		!strings.Contains(err.Error(), "does not contain the TMT Go executable") {
		t.Fatalf("non-Go executable refusal = %v", err)
	}
	if _, err := os.Lstat(refusedPrefix); !os.IsNotExist(err) {
		t.Fatalf("non-Go artifact reached prefix opening: %v", err)
	}
	var goStates []map[string]any
	for _, implementation := range []string{"go", "native"} {
		t.Run(implementation, func(t *testing.T) {
			command := binary
			if implementation == "native" {
				command = os.Getenv("TMT_GO_PARITY_NATIVE")
				if command == "" {
					t.Skip("native installer oracle unavailable")
				}
			}
			prefix := filepath.Join(world, implementation)
			fakeHome := filepath.Join(world, implementation+"-home")
			if err := os.Mkdir(fakeHome, 0700); err != nil {
				t.Fatal(err)
			}
			paths := map[string]string{
				"HOME": fakeHome, "XDG_CONFIG_HOME": filepath.Join(fakeHome, ".config"),
				"CLAUDE_CONFIG_DIR": filepath.Join(fakeHome, ".claude"), "CODEX_HOME": filepath.Join(fakeHome, ".codex"),
				"TMT_HOME": filepath.Join(fakeHome, "core"), "TMT_GO_HOME": filepath.Join(fakeHome, "go-core"),
			}
			var env []string
			for key, value := range paths {
				env = append(env, key+"="+value)
			}
			providers, _ := providerGuidanceTargets(fakeHome, world, func(key string) string { return paths[key] })
			var settings []string
			for _, provider := range providers {
				if provider.settings == "" {
					continue
				}
				path, err := resolveExistingAncestors(provider.settings)
				if err != nil || !containsPath(fakeHome, path) {
					t.Fatalf("native retirement settings escaped the fake home: %q (%v)", path, err)
				}
				settings = append(settings, path)
			}
			if len(settings) != 3 {
				t.Fatalf("native hook settings inventory changed: %v", settings)
			}
			run := func(args []string) ports.Bounded {
				t.Helper()
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: command, Args: args, Dir: world, Timeout: 15 * time.Second, MaxOut: 16 << 10,
					Env: env,
				})
				if err != nil || result.Truncated {
					t.Fatalf("%s invocation: %v (truncated=%v)", implementation, err, result.Truncated)
				}
				return result
			}
			invokeAt := func(prefix, archive, manifest string, pin, unpin bool) (OfflineCLIInstallation, error) {
				args := []string{"__native-install", "--product", "cli", "--archive", archive, "--manifest", manifest,
					"--prefix", prefix, "--channel", "stable", "--json"}
				if pin {
					args = append(args, "--pin")
				}
				if unpin {
					args = append(args, "--unpin")
				}
				result := run(args)
				if result.ExitCode != 0 {
					return OfflineCLIInstallation{}, fmt.Errorf("%s%s", result.Stdout, result.Stderr)
				}
				var report OfflineCLIInstallation
				if err := json.Unmarshal(result.Stdout, &report); err != nil {
					t.Fatalf("%s installer report %q: %v", implementation, result.Stdout, err)
				}
				want, err := json.Marshal(report)
				if err != nil || string(result.Stdout) != string(want)+"\n" {
					t.Fatalf("%s installer JSON = %q, want %s (%v)", implementation, result.Stdout, want, err)
				}
				return report, nil
			}
			invoke := func(archive, manifest string, pin, unpin bool) (OfflineCLIInstallation, error) {
				return invokeAt(prefix, archive, manifest, pin, unpin)
			}
			receipt := func() (string, map[string]any) {
				t.Helper()
				for _, link := range []string{"tmt", "tmux-team"} {
					target, err := os.Readlink(filepath.Join(prefix, "bin", link))
					if err != nil || target != "../lib/tmt/current/tmt" {
						t.Fatalf("command %s link = %q (%v)", link, target, err)
					}
				}
				control := filepath.Join(prefix, "lib", "tmt")
				current, err := os.Readlink(filepath.Join(control, "current"))
				if err != nil {
					t.Fatal(err)
				}
				body, err := os.ReadFile(filepath.Join(control, current, "receipt.json"))
				if err != nil {
					t.Fatal(err)
				}
				var state map[string]any
				if err := json.Unmarshal(body, &state); err != nil {
					t.Fatal(err)
				}
				if state["prefix"] != prefix || state["release_id"] != filepath.Base(current) || state["source"] != "local-archive" {
					t.Fatalf("receipt ownership = %v", state)
				}
				delete(state, "release_id")
				delete(state, "prefix")
				return current, state
			}
			apply := func(archive, manifest, version string, pin, unpin, changed bool) (string, map[string]any) {
				t.Helper()
				report, err := invoke(archive, manifest, pin, unpin)
				if err != nil || report.Changed != changed || report.Version != version ||
					report.Executable != filepath.Join(prefix, "bin", "tmt") {
					t.Fatalf("offline activation = %+v, %v", report, err)
				}
				return receipt()
			}
			refuse := func(archive, manifest, detail, current string) {
				t.Helper()
				if _, err := invoke(archive, manifest, false, false); err == nil || !strings.Contains(err.Error(), detail) {
					t.Fatalf("refusal = %v, want %q", err, detail)
				}
				if observed, _ := receipt(); observed != current {
					t.Fatalf("refused installation changed current from %q to %q", current, observed)
				}
			}
			first, installed := apply(baseArchive, baseManifest, "1.2.3", false, false, true)
			if err := os.Remove(filepath.Join(prefix, "bin", "tmux-team")); err != nil {
				t.Fatal(err)
			}
			replayed, replay := apply(baseArchive, baseManifest, "1.2.3", false, false, false)
			pinnedID, pinned := apply(baseArchive, baseManifest, "1.2.3", true, false, true)
			if pinned["pinned_version"] != "1.2.3" || pinnedID == first || replayed != first {
				t.Fatalf("replay or pin generation mismatch: %s, %s, %s", first, replayed, pinnedID)
			}
			refuse(newArchive, newManifest, "The installation is pinned;", pinnedID)
			unpinnedID, unpinned := apply(baseArchive, baseManifest, "1.2.3", false, true, true)
			if unpinned["pinned_version"] != nil || unpinnedID == pinnedID {
				t.Fatalf("unpin failed: %v", unpinned)
			}
			refuse(oldArchive, oldManifest, "does not permit a version downgrade", unpinnedID)
			refuse(otherArchive, otherManifest, "equal-version artifact integrity does not match", unpinnedID)
			foreign := filepath.Join(prefix, "bin", "tmux-team")
			if err := os.Remove(foreign); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(foreign, []byte("foreign command"), 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := invoke(newArchive, newManifest, false, false); err == nil || !strings.Contains(err.Error(), "Refusing to replace") {
				t.Fatalf("foreign command refusal = %v", err)
			}
			if got, err := os.ReadFile(foreign); err != nil || string(got) != "foreign command" {
				t.Fatalf("foreign command changed: %q (%v)", got, err)
			}
			if err := os.Remove(foreign); err != nil {
				t.Fatal(err)
			}
			afterForeign, _ := apply(baseArchive, baseManifest, "1.2.3", false, false, false)
			if afterForeign != unpinnedID {
				t.Fatalf("refused installation changed current from %q to %q", unpinnedID, afterForeign)
			}
			_, successor := apply(newArchive, newManifest, "1.2.4", false, false, true)
			humanPrefix := "human-" + implementation
			humanArgs := []string{"__native-install", "--archive", baseArchive, "--manifest", baseManifest,
				"--prefix", humanPrefix, "--channel", "stable"}
			for _, action := range []string{"✓ Installed", "Current"} {
				result := run(humanArgs)
				want := fmt.Sprintf("%s tmt 1.2.3 at %s/bin/tmt\n", action, humanPrefix)
				if result.ExitCode != 0 || string(result.Stdout) != want {
					t.Fatalf("%s human report = %q (%q), want %q", implementation, result.Stdout, result.Stderr, want)
				}
			}
			states := []map[string]any{installed, replay, pinned, unpinned, successor}
			if implementation == "go" {
				goStates = states
			} else if !reflect.DeepEqual(goStates, states) {
				t.Fatalf("receipts differ:\nGo: %v\nRust: %v", goStates, states)
			}
			for _, tc := range []struct{ name, refusal string }{
				{"same-version", ""},
				{"newer", ""},
				{"former-lock", "Cannot acquire publication lock"},
				{"new-lock", "Cannot acquire publication lock"},
				{"foreign-link", "Refusing to replace"},
				{"malformed-current", "Native current pointer is not an owned release."},
				{"missing-former-lock", ""},
			} {
				t.Run("first-move/"+tc.name, func(t *testing.T) {
					prefix := filepath.Join(world, implementation+"-"+tc.name)
					if report, err := invokeAt(prefix, baseArchive, baseManifest, false, false); err != nil || !report.Changed {
						t.Fatalf("seed former fixture: %+v (%v)", report, err)
					}
					current, former := putOfflineCLIInFormerLayout(t, prefix)
					if tc.name == "foreign-link" {
						replaceOfflineTestLink(t, filepath.Join(prefix, "bin", "tmux-team"), "../foreign")
					}
					var malformed string
					switch tc.name {
					case "missing-former-lock":
						if err := os.Remove(filepath.Join(former, "install.lock")); err != nil {
							t.Fatal(err)
						}
					case "former-lock", "new-lock":
						held := former
						if tc.name == "new-lock" {
							held = current
							if err := os.MkdirAll(filepath.Join(held, "releases"), 0700); err != nil {
								t.Fatal(err)
							}
						}
						dir, lock, err := lockNativeNamespace(held)
						if err != nil {
							t.Fatal(err)
						}
						defer dir.Close()
						defer lock.Close()
					case "malformed-current":
						if err := os.MkdirAll(filepath.Join(current, "releases"), 0700); err != nil {
							t.Fatal(err)
						}
						malformed = "releases/not-owned"
						if err := os.Symlink(malformed, filepath.Join(current, "current")); err != nil {
							t.Fatal(err)
						}
					}
					beforeFormer := snapshotExtensionPrefix(t, former)
					beforeLinks := snapshotExtensionPrefix(t, filepath.Join(prefix, "bin"))
					archive, manifest, version := baseArchive, baseManifest, "1.2.3"
					if tc.name == "newer" {
						archive, manifest, version = newArchive, newManifest, "1.2.4"
					}
					report, err := invokeAt(prefix, archive, manifest, false, false)
					after := snapshotExtensionPrefix(t, former)
					if tc.name == "missing-former-lock" {
						lockFile := filepath.Join(former, "install.lock")
						entry, exists := after[lockFile]
						if !exists || !entry.mode.IsRegular() || entry.mode.Perm() != 0600 || entry.content != "" {
							t.Fatalf("created former lock = %+v (present=%v)", entry, exists)
						}
						delete(after, lockFile)
						// Adding the lock may update the containing directory's mtime.
						dir := after[former]
						dir.modified = beforeFormer[former].modified
						after[former] = dir
					}
					if !reflect.DeepEqual(beforeFormer, after) {
						t.Fatal("former installation inventory, bytes, modes or links changed")
					}
					published, readErr := os.Readlink(filepath.Join(current, "current"))
					if tc.refusal != "" {
						if err == nil || !strings.Contains(err.Error(), tc.refusal) {
							t.Fatalf("unsafe first move = %+v (%v), want %q", report, err, tc.refusal)
						}
						if malformed == "" && !os.IsNotExist(readErr) || malformed != "" && (readErr != nil || published != malformed) {
							t.Fatalf("refused first move changed the current pointer: %q (%v)", published, readErr)
						}
						if after := snapshotExtensionPrefix(t, filepath.Join(prefix, "bin")); !reflect.DeepEqual(beforeLinks, after) {
							t.Fatal("refused first move changed command links")
						}
						return
					}
					if err != nil || !report.Changed || report.Version != version || readErr != nil {
						t.Fatalf("first move = %+v (%v), current = %q (%v)", report, err, published, readErr)
					}
					for _, name := range []string{"tmt", "tmux-team"} {
						target, err := os.Readlink(filepath.Join(prefix, "bin", name))
						if err != nil || target != nativeManagedLinkTarget() {
							t.Fatalf("moved link %s = %q (%v)", name, target, err)
						}
					}
					body, err := os.ReadFile(filepath.Join(current, published, nativeReceiptName))
					if err != nil {
						t.Fatal(err)
					}
					var got nativeInstallReceipt
					if err := json.Unmarshal(body, &got); err != nil || got.Version != version || string(got.Source) != `"local-archive"` ||
						got.Prefix != prefix || got.ReleaseID != filepath.Base(published) {
						t.Fatalf("moved receipt %q (%v)", body, err)
					}
				})
			}
			for _, tc := range []struct {
				name       string
				referenced bool
			}{{"unreferenced", false}, {"settings-reference", true}, {"malformed-former", false}} {
				t.Run("after-move/"+tc.name, func(t *testing.T) {
					prefix := filepath.Join(world, implementation+"-moved-"+tc.name)
					if report, err := invokeAt(prefix, baseArchive, baseManifest, false, false); err != nil || !report.Changed {
						t.Fatalf("seed former fixture: %+v (%v)", report, err)
					}
					current, former := putOfflineCLIInFormerLayout(t, prefix)
					if report, err := invokeAt(prefix, baseArchive, baseManifest, false, false); err != nil || !report.Changed {
						t.Fatalf("first move: %+v (%v)", report, err)
					}
					if tc.name == "malformed-former" {
						replaceOfflineTestLink(t, filepath.Join(former, "current"), "releases/not-owned")
					}
					beforeFormer := snapshotExtensionPrefix(t, former)
					beforeReplay, err := os.Readlink(filepath.Join(current, "current"))
					if err != nil {
						t.Fatal(err)
					}
					if tc.name == "malformed-former" {
						if report, err := invokeAt(prefix, newArchive, newManifest, false, false); err == nil || report.Changed {
							t.Fatalf("changed activation with a malformed former pointer: %+v (%v)", report, err)
						}
						if after, err := os.Readlink(filepath.Join(current, "current")); err != nil || after != beforeReplay {
							t.Fatalf("refused publication changed current to %q (%v)", after, err)
						}
						if after := snapshotExtensionPrefix(t, former); !reflect.DeepEqual(beforeFormer, after) {
							t.Fatal("refused publication changed the malformed former layout")
						}
						return
					}
					link := filepath.Join(prefix, "bin", "tmux-team")
					replaceOfflineTestLink(t, link, nativeFormerLinkTarget())
					replay, err := invokeAt(prefix, baseArchive, baseManifest, false, false)
					if err != nil || replay.Changed {
						t.Fatalf("already-moved replay: %+v (%v)", replay, err)
					}
					if got, err := os.Readlink(link); err != nil || got != nativeManagedLinkTarget() {
						t.Fatalf("repaired exact former command link = %q (%v)", got, err)
					}
					if after, err := os.Readlink(filepath.Join(current, "current")); err != nil || after != beforeReplay {
						t.Fatalf("replay changed current to %q (%v)", after, err)
					}
					if after := snapshotExtensionPrefix(t, former); !reflect.DeepEqual(beforeFormer, after) {
						t.Fatal("replay changed the rollback layout")
					}
					setting := settings[0]
					if tc.referenced {
						writeIntegrationFixture(t, setting, []byte(former))
						t.Cleanup(func() {
							if err := os.Remove(setting); err != nil {
								t.Error(err)
							}
						})
					}
					report, err := invokeAt(prefix, newArchive, newManifest, false, false)
					if err != nil || !report.Changed || report.Version != "1.2.4" {
						t.Fatalf("already-moved publication: %+v (%v)", report, err)
					}
					if got, err := os.Readlink(filepath.Join(current, "current")); err != nil || got == beforeReplay {
						t.Fatalf("successor current = %q (%v)", got, err)
					}
					if _, err := os.Stat(filepath.Join(current, beforeReplay, "tmt")); err != nil {
						t.Fatalf("successor discarded its current-layout predecessor: %v", err)
					}
					if tc.referenced {
						if after := snapshotExtensionPrefix(t, former); !reflect.DeepEqual(beforeFormer, after) {
							t.Fatal("a provider settings reference did not preserve the rollback layout")
						}
						if contents, err := os.ReadFile(setting); err != nil || string(contents) != former {
							t.Fatalf("retirement changed the fake settings file: %q (%v)", contents, err)
						}
					} else if _, err := os.Lstat(former); !os.IsNotExist(err) {
						t.Fatalf("unreferenced former namespace survived: %v", err)
					}
				})
			}
		})
	}
}

func putOfflineCLIInFormerLayout(t *testing.T, prefix string) (current, former string) {
	t.Helper()
	current = filepath.Join(prefix, "lib", "tmt")
	former = filepath.Join(prefix, "lib", "tmux-team")
	if err := os.Rename(current, former); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tmt", "tmux-team"} {
		replaceOfflineTestLink(t, filepath.Join(prefix, "bin", name), nativeFormerLinkTarget())
	}
	return current, former
}

func replaceOfflineTestLink(t *testing.T, path, target string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func offlineActivationArchive(t *testing.T, dir, stem, target, version, packageName, binary string,
	executable []byte, notice string, extra ...extensionArchiveTestEntry) (string, string) {
	t.Helper()
	name := stem + ".tar.gz"
	entries := []extensionArchiveTestEntry{
		{name: binary, body: string(executable), mode: 0755},
		{name: "LICENSE", body: "fixture license", mode: 0644},
		{name: "NATIVE-INSTALL.md", body: "fixture guidance", mode: 0644},
		{name: "THIRD-PARTY-NOTICES.txt", body: notice, mode: 0644},
	}
	entries = append(entries, extra...)
	compressed := writeExtensionArchiveFixture(t, stem, entries)
	assets := make([]map[string]string, 0, len(entries))
	hosted := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.name, "dist-hosted/") {
			hosted = true
			continue
		}
		assets = append(assets, map[string]string{"path": entry.name})
	}
	if hosted {
		assets = append(assets, map[string]string{"path": "dist-hosted"})
	}
	manifestBody, err := json.Marshal(map[string]any{
		"releases": []map[string]any{{"app_name": packageName, "app_version": version, "artifacts": []string{name}}},
		"artifacts": map[string]any{name: map[string]any{
			"kind": "executable-zip", "name": name, "target_triples": []string{target}, "assets": assets,
			"checksums": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(compressed))},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	archive, manifest := filepath.Join(dir, name), filepath.Join(dir, stem+".json")
	if err := os.WriteFile(archive, compressed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, manifestBody, 0600); err != nil {
		t.Fatal(err)
	}
	return archive, manifest
}
