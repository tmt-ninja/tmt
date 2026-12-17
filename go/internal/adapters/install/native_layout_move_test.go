package install

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
)

// Matches native layout_move_tests.rs: an equal-version current caller moves
// once, while stale and foreign observations never replace the rollback source.
func testFormerNativeActivation(t *testing.T, original nativeInstallReceipt, binary []byte) {
	t.Helper()
	for _, scenario := range []string{"equal version", "locks and stale receipt", "foreign command", "partial finalization"} {
		t.Run(scenario, func(t *testing.T) {
			if scenario == "partial finalization" && os.Geteuid() == 0 {
				t.Skip("requires ordinary file permissions to induce a command-link write failure")
			}
			prefix := integrationPlanFixture(t)
			bin := filepath.Join(prefix, "bin")
			former := filepath.Join(prefix, "lib", "tmux-team")
			root := filepath.Join(prefix, "lib", "tmt")
			releaseDir := filepath.Join(former, "releases", original.ReleaseID)
			executable := filepath.Join(releaseDir, "tmt")
			files := map[string][]byte{"tmt": binary}
			for _, name := range []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
				files[name] = []byte("fixture " + name)
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			for name, body := range files {
				writeIntegrationFixture(t, filepath.Join(releaseDir, name), body)
			}
			must(os.Chmod(executable, 0755))
			must(os.Mkdir(bin, 0700))
			must(os.Symlink(filepath.Join("releases", original.ReleaseID), filepath.Join(former, "current")))
			for _, name := range []string{"tmt", "tmux-team"} {
				must(os.Symlink(nativeFormerLinkTarget(), filepath.Join(bin, name)))
			}
			evidence := release.NativeReleaseEvidence{
				Channel: original.Channel, Version: original.Version, ArchiveName: original.Archive,
				Target: original.Target, ReleaseID: 63,
			}
			request := stageNativeHandoffFixture(t, prefix, original.ReleaseID, evidence, files)
			receipt := original
			receipt.Prefix, receipt.ArchiveSHA256 = prefix, request.ArchiveSHA256
			evidence.ArchiveSHA256, evidence.ManifestSHA256 = request.ArchiveSHA256, request.ManifestSHA256
			writeReceipt := func() {
				t.Helper()
				raw, err := json.Marshal(receipt)
				must(err)
				writeIntegrationFixture(t, filepath.Join(releaseDir, nativeReceiptName), raw)
			}
			writeReceipt()
			current, err := request.currentInstallation()
			must(err)
			if !current.RequiresLayoutMove() || current.Executable() != executable {
				t.Fatalf("source = %+v", current)
			}
			selection, err := request.selection(current.State())
			must(err)
			if scenario == "locks and stale receipt" {
				must(os.MkdirAll(filepath.Join(root, "releases"), 0700))
				take := func(path string) *os.File {
					t.Helper()
					directory, err := os.Open(path)
					must(err)
					defer directory.Close()
					lock, err := openNativeInstallLock(directory)
					must(err)
					t.Cleanup(func() { _ = lock.Close() })
					return lock
				}
				newLock := take(root)
				if _, err := activateNativeRelease(t.Context(), current, selection, evidence, files, nil); err == nil ||
					!strings.Contains(err.Error(), "Cannot acquire publication lock") {
					t.Fatalf("new lock contention = %v", err)
				}
				if _, err := os.Lstat(filepath.Join(former, "install.lock")); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("former lock opened before new lock: %v", err)
				}
				must(newLock.Close())
				formerLock := take(former)
				if _, err := activateNativeRelease(t.Context(), current, selection, evidence, files, nil); err == nil ||
					!strings.Contains(err.Error(), "Cannot acquire publication lock") {
					t.Fatalf("former lock contention = %v", err)
				}
				must(formerLock.Close())

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result, err := activateNativeRelease(ctx, current, selection, evidence, files, func(progress release.NativeProgress) {
					if progress.Kind != "activating" {
						t.Fatalf("unexpected progress %q", progress.Kind)
					}
					for _, path := range []string{root, former} {
						dir, err := os.Open(path)
						must(err)
						defer dir.Close()
						if lock, err := openNativeInstallLock(dir); err == nil {
							lock.Close()
							t.Fatalf("activation did not hold lock at %s", path)
						}
					}
					cancel()
				})
				if !errors.Is(err, context.Canceled) || result.Changed {
					t.Fatalf("cancel = %+v %v", result, err)
				}
				receipt.PinnedVersion = []byte("null")
				writeReceipt()
				if _, err := activateNativeRelease(t.Context(), current, selection, evidence, files, nil); !errors.Is(err, errNativeReleaseChanged) {
					t.Fatalf("same UUID with changed pin = %v", err)
				}
				if entries, err := os.ReadDir(filepath.Join(root, "releases")); err != nil || len(entries) != 0 {
					t.Fatalf("refusal left a staged release: %v %v", entries, err)
				}
				if _, err := os.Lstat(filepath.Join(root, "current")); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("refusal published a pointer: %v", err)
				}
				return
			}
			if scenario == "foreign command" {
				alias := filepath.Join(bin, "tmux-team")
				must(os.Remove(alias))
				writeIntegrationFixture(t, alias, []byte("foreign command sentinel"))
				before := snapshotNativeInspection(t, prefix)
				if _, err := activateNativeRelease(t.Context(), current, selection, evidence, files, nil); err == nil {
					t.Fatal("foreign command admitted")
				}
				if !maps.Equal(before, snapshotNativeInspection(t, prefix)) {
					t.Fatal("foreign refusal changed the fixture")
				}
				return
			}
			writeIntegrationFixture(t, filepath.Join(former, "install.lock"), nil)
			rollback := snapshotNativeInspection(t, former)
			if scenario == "partial finalization" {
				must(os.Chmod(bin, 0500))
				defer func() { must(os.Chmod(bin, 0700)) }()
			}
			candidate, err := release.VerifyNativeTransfer(request.Archive, request.Manifest, evidence)
			must(err)
			calls := 0
			publisher := fixtureHandoffPublisher(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				return invokeNativeManagedFixtureInput(t, spec.Path, "", spec.Stdin, spec.Args...), nil
			})
			result, err := ActivateNativeHandoff(t.Context(), publisher, nil, home.Root{}, current, selection, candidate, nil)
			if calls != 2 || !result.Changed || filepath.Dir(filepath.Dir(result.ActiveExecutable)) != filepath.Join(root, "releases") ||
				(scenario == "partial finalization") != (err != nil) ||
				err != nil && !strings.Contains(err.Error(), "installation finalization failed") {
				t.Fatalf("move = %+v %v after %d child calls", result, err, calls)
			}
			moved, inspectErr := InspectNativeInstallation(result.ActiveExecutable)
			must(inspectErr)
			if moved.RequiresLayoutMove() || moved.State() != current.State() {
				t.Fatalf("activated replacement = %+v", moved)
			}
			wantLink := nativeManagedLinkTarget()
			if err != nil {
				wantLink = nativeFormerLinkTarget()
			}
			for _, name := range []string{"tmt", "tmux-team"} {
				target, err := os.Readlink(filepath.Join(bin, name))
				if err != nil || target != wantLink {
					t.Fatalf("link %s = %q %v", name, target, err)
				}
			}
			if !maps.Equal(rollback, snapshotNativeInspection(t, former)) {
				t.Fatal("move changed the former rollback source")
			}
			if _, err := request.currentInstallation(); !errors.Is(err, errNativeReleaseChanged) {
				t.Fatalf("former request replay = %v", err)
			}
			if scenario == "partial finalization" {
				must(os.Chmod(bin, 0700))
				testNativeMoveLinkRepair(t, moved, selection, candidate, publisher)
			} else {
				testNativeFormerProviderInventory(t, moved, former)
			}
		})
	}
}

func testNativeMoveLinkRepair(t *testing.T, current NativeInstallation, selection release.NativeUpgradeSelection,
	candidate release.NativeCandidate, publisher fixtureHandoffPublisher) {
	t.Helper()
	prefix := current.receipt.Prefix
	former := filepath.Join(prefix, "lib", "tmux-team")
	alias := filepath.Join(prefix, "bin", "tmux-team")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	proveRefused := func(name string) {
		t.Helper()
		before := snapshotNativeInspection(t, prefix)
		if err := repairNativeMoveLinks(t.Context(), current); err == nil {
			t.Fatalf("%s repair was admitted", name)
		}
		if !maps.Equal(before, snapshotNativeInspection(t, prefix)) {
			t.Fatalf("%s refusal changed installation bytes, modes, links or inventory", name)
		}
	}
	for _, path := range []string{current.root, former} {
		directory, lock, err := lockNativeNamespace(path)
		must(err)
		proveRefused("contended lock " + path)
		must(lock.Close())
		must(directory.Close())
	}
	receiptPath := filepath.Join(filepath.Dir(current.Executable()), nativeReceiptName)
	receiptBytes, err := os.ReadFile(receiptPath)
	must(err)
	drift := current.receipt
	drift.PinnedVersion = []byte("null")
	body, err := json.Marshal(drift)
	must(err)
	writeIntegrationFixture(t, receiptPath, body)
	proveRefused("stale selected receipt")
	writeIntegrationFixture(t, receiptPath, receiptBytes)

	formerPointer := filepath.Join(former, "current")
	originalTarget, err := os.Readlink(formerPointer)
	must(err)
	must(os.Remove(formerPointer))
	must(os.Symlink(filepath.Dir(current.Executable()), formerPointer))
	proveRefused("foreign former pointer")
	must(os.Remove(formerPointer))
	must(os.Symlink(originalTarget, formerPointer))

	must(os.Remove(alias))
	writeIntegrationFixture(t, alias, []byte("unowned command"))
	proveRefused("foreign command")
	must(os.Remove(alias)) // The next invocation must also recreate a missing link.

	kept := snapshotNativeInspection(t, filepath.Join(prefix, "lib"))
	run := func() {
		t.Helper()
		result, err := ActivateNativeHandoff(t.Context(), publisher, nil, home.Root{}, current, selection, candidate, nil)
		if err != nil || result.Changed || result.ActiveExecutable != current.Executable() || result.State != current.State() {
			t.Fatalf("link-only activation = %+v, %v", result, err)
		}
		for _, name := range []string{"tmt", "tmux-team"} {
			target, err := os.Readlink(filepath.Join(prefix, "bin", name))
			if err != nil || target != nativeManagedLinkTarget() {
				t.Fatalf("repaired link %s = %q, %v", name, target, err)
			}
		}
		if !maps.Equal(kept, snapshotNativeInspection(t, filepath.Join(prefix, "lib"))) {
			t.Fatal("link-only repair changed the current or former layout")
		}
	}
	run()
	beforeReplay := snapshotNativeInspection(t, prefix)
	run()
	if !maps.Equal(beforeReplay, snapshotNativeInspection(t, prefix)) {
		t.Fatal("healthy link replay changed the installation")
	}
}

func testFormerNativeRetirement(t *testing.T, original nativeInstallReceipt, goExecutable string, binary []byte) {
	t.Helper()
	for _, runtime := range []struct{ name, executable string }{
		{"Go", goExecutable}, {"Rust", os.Getenv("TMT_GO_PARITY_NATIVE")},
	} {
		t.Run(runtime.name, func(t *testing.T) {
			if runtime.executable == "" {
				t.Skip("no explicit native tmt parity executable")
			}
			// Native's hint is recorded (nativegolden): the peer links
			// native_install::retained_former_hint.
			oracle := ""
			if runtime.name == "Rust" {
				oracle = nativegolden.Peer(t, "TMT_GO_FORMER_HINT_ORACLE")
			}
			hints := 0
			world := integrationPlanFixture(t)
			fakeHome := filepath.Join(world, "home")
			paths := map[string]string{
				"HOME": fakeHome, "XDG_CONFIG_HOME": filepath.Join(fakeHome, ".config"),
				"TMT_HOME": filepath.Join(fakeHome, "native"), "TMT_GO_HOME": filepath.Join(fakeHome, "go"),
				"CLAUDE_CONFIG_DIR": filepath.Join(fakeHome, ".claude"), "CODEX_HOME": filepath.Join(fakeHome, ".codex"),
				"TMUX_TMPDIR": filepath.Join(world, "tmux"), "PATH": clitest.ToolPath,
			}
			var env []string
			for key, value := range paths {
				env = append(env, key+"="+value)
				t.Setenv(key, value)
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.Mkdir(fakeHome, 0700))
			providers, _ := providerGuidanceTargets(fakeHome, world, func(key string) string { return paths[key] })
			var settingsPaths []string
			for _, provider := range providers {
				if provider.settings == "" {
					continue
				}
				settings, err := resolveExistingAncestors(provider.settings)
				must(err)
				if !containsPath(fakeHome, settings) {
					t.Fatalf("native hook settings escaped the private home: %s", settings)
				}
				settingsPaths = append(settingsPaths, settings)
			}
			if len(settingsPaths) != 3 {
				t.Fatalf("native hook settings inventory changed: %v", settingsPaths)
			}
			prefix := filepath.Join(world, "prefix")
			bin := filepath.Join(prefix, "bin")
			former := filepath.Join(prefix, "lib", "tmux-team")
			formerRelease := filepath.Join(former, "releases", original.ReleaseID)
			launcher := filepath.Join(bin, "tmt")
			files := map[string][]byte{"tmt": binary}
			for _, name := range []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
				files[name] = []byte("fixture " + name)
			}
			for path, contents := range files {
				writeIntegrationFixture(t, filepath.Join(formerRelease, path), contents)
			}
			must(os.Chmod(filepath.Join(formerRelease, "tmt"), 0755))
			must(os.Mkdir(bin, 0700))
			must(os.Symlink(filepath.Join("releases", original.ReleaseID), filepath.Join(former, "current")))
			for _, name := range []string{"tmt", "tmux-team"} {
				must(os.Symlink(nativeFormerLinkTarget(), filepath.Join(bin, name)))
			}
			request := func(version, previous string, releaseID uint64) nativeHandoffRequest {
				t.Helper()
				return stageNativeHandoffFixture(t, prefix, previous, release.NativeReleaseEvidence{
					Target: original.Target, ArchiveName: original.Archive, Version: version,
					Channel: original.Channel, ReleaseID: releaseID,
				}, files)
			}
			first := request(original.Version, original.ReleaseID, 63)
			receipt := original
			receipt.Prefix, receipt.ArchiveSHA256 = prefix, first.ArchiveSHA256
			body, err := json.Marshal(receipt)
			must(err)
			writeIntegrationFixture(t, filepath.Join(formerRelease, nativeReceiptName), body)
			run := func(command string, input []byte, args ...string) ports.Bounded {
				t.Helper()
				out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: command, Dir: world, Env: env, Stdin: input, Args: args, Timeout: 8 * time.Second, MaxOut: 16 << 10,
				})
				if err != nil || out.Truncated || len(out.Stderr) != 0 {
					t.Fatalf("%s %v: exit %d, %s %s (%v)", command, args, out.ExitCode, out.Stdout, out.Stderr, err)
				}
				return out
			}
			activate := func(req nativeHandoffRequest, wantError string, changed bool) NativeInstallation {
				t.Helper()
				input, err := json.Marshal(req)
				must(err)
				out := run(runtime.executable, input, "__native-install", "--handoff-version", "3", "--json")
				var response struct {
					Protocol     int
					Installation *NativeHandoffInstallation
					Error        string
				}
				must(json.Unmarshal(out.Stdout, &response))
				if wantError != "" {
					if out.ExitCode != 1 || response.Protocol != 3 || response.Installation != nil || !strings.Contains(response.Error, wantError) {
						t.Fatalf("activation refusal = %s (exit %d)", out.Stdout, out.ExitCode)
					}
					return NativeInstallation{}
				}
				if out.ExitCode != 0 || response.Protocol != 3 || response.Error != "" || response.Installation == nil ||
					response.Installation.Changed != changed || response.Installation.Version != req.Version {
					t.Fatalf("activation = %s (exit %d)", out.Stdout, out.ExitCode)
				}
				active, err := InspectNativeInstallation(launcher)
				must(err)
				if active.Executable() != response.Installation.ActiveExecutable || active.State().Version != req.Version {
					t.Fatalf("reported release is not current: %+v", response.Installation)
				}
				return active
			}
			checkHint := func(active NativeInstallation, want string) {
				t.Helper()
				if got := NativeFormerPrefixHint(active.Executable()); got != want {
					t.Fatalf("Go former prefix hint = %q, want %q", got, want)
				}
				if runtime.name == "Rust" {
					hints++
					got := nativegolden.Bytes(t, "hint-"+strconv.Itoa(hints), []string{world, "<world>"}, func() []byte {
						out := run(oracle, nil, active.Executable())
						if out.ExitCode != 0 {
							t.Fatalf("Rust former prefix hint = %q (status %d)", out.Stdout, out.ExitCode)
						}
						return out.Stdout
					})
					if strings.TrimSuffix(string(got), "\n") != want {
						t.Fatalf("Rust former prefix hint = %q, want %q", got, want)
					}
				}
			}
			generic := "The previous installation at " + former +
				" could not be removed. Remove it by hand when you no longer need to roll back."
			active := activate(first, "", true)
			before := snapshotNativeInspection(t, former)
			first.ExpectedCurrent = active.releaseID
			active = activate(first, "", false)
			if !maps.Equal(before, snapshotNativeInspection(t, former)) {
				t.Fatal("first move replay changed the rollback layout")
			}
			checkHint(active, generic)

			second := request("1.2.3-alpha.5", active.releaseID, 64)
			second.Pin = "clear"
			heldDirectory, heldLock, err := lockNativeNamespace(former)
			must(err)
			activate(second, "Cannot acquire publication lock", false)
			must(heldLock.Close())
			must(heldDirectory.Close())
			aside := former + "-aside"
			must(os.Rename(former, aside))
			must(os.Symlink(aside, former))
			activate(second, "installation", false)
			must(os.Remove(former))
			must(os.Rename(aside, former))
			current, err := InspectNativeInstallation(launcher)
			must(err)
			if current.releaseID != active.releaseID || !maps.Equal(before, snapshotNativeInspection(t, former)) {
				t.Fatal("refused activation changed the current pointer or rollback layout")
			}
			link := filepath.Join(bin, "old-tmt")
			setting := settingsPaths[0]
			must(os.Symlink(nativeFormerLinkTarget(), link))
			writeIntegrationFixture(t, setting, []byte(former))
			active = activate(second, "", true)
			hint := "The previous installation at " + former + " is kept because the command link " + link +
				" and the hook settings " + setting + " still points into it. The next upgrade removes it once nothing does."
			checkHint(active, hint)
			if !maps.Equal(before, snapshotNativeInspection(t, former)) {
				t.Fatal("reference blockers did not retain the former layout")
			}
			must(os.Remove(link))
			must(os.Remove(setting))
			foreign := filepath.Join(former, "foreign")
			writeIntegrationFixture(t, foreign, []byte("private foreign entry"))
			active = activate(request("1.2.3-alpha.6", active.releaseID, 65), "", true)
			checkHint(active, generic)
			if contents, err := os.ReadFile(foreign); err != nil || string(contents) != "private foreign entry" {
				t.Fatalf("foreign entry did not fence retirement: %q (%v)", contents, err)
			}
			must(os.Remove(foreign))
			if !maps.Equal(before, snapshotNativeInspection(t, former)) {
				t.Fatal("refused retirement changed the former layout")
			}
			predecessor := active.Executable()
			active = activate(request("1.2.3-alpha.7", active.releaseID, 66), "", true)
			checkHint(active, "")
			if _, err := os.Lstat(former); !os.IsNotExist(err) {
				t.Fatalf("former namespace survived unblocked retirement: %v", err)
			}
			for _, executable := range []string{launcher, predecessor} {
				out := run(executable, nil, "--version")
				if out.ExitCode != 0 || len(out.Stdout) == 0 {
					t.Fatalf("current or exact predecessor stopped running: %s return %d", executable, out.ExitCode)
				}
			}
		})
	}
}
