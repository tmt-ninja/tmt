package install

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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
			result, err := ActivateNativeHandoff(t.Context(), publisher, nil, current, selection, candidate, nil)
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
		result, err := ActivateNativeHandoff(t.Context(), publisher, nil, current, selection, candidate, nil)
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
