package install

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestPublishedExtensionSelectionKeepsInstalledSemVerSeparate(t *testing.T) {
	const installed = "1.2.3-alpha.preview"
	version, ok := parseExtensionVersion(installed)
	if !ok {
		t.Fatal("fixture must admit the native installed version")
	}
	for _, tc := range []struct {
		name, exact, message string
		channel              release.NativeChannel
		pinned, unpin, given bool
		skip                 bool
		pin                  ExtensionPinAction
	}{
		{name: "pinned implicit", pinned: true, skip: true},
		{name: "pinned explicit same channel", pinned: true, channel: release.NativeAlpha, skip: true},
		{name: "preserve latest"},
		{name: "clear pin", pinned: true, unpin: true, pin: ExtensionPinClear},
		{name: "pin candidate", pinned: true, exact: "1.2.4-alpha.1", pin: ExtensionPinCandidate},
		{name: "exact installed SemVer", exact: installed, pin: ExtensionPinCandidate},
		{name: "channel change while pinned", pinned: true, channel: release.NativeStable, message: "The installation is pinned; explicitly select a version or unpin it."},
		{name: "pin and unpin conflict", exact: installed, unpin: true, message: "Select a valid exact version or unpin, not both."},
		{name: "malformed version", exact: "not-semver", message: "Select a valid exact version or unpin, not both."},
		// Native native_install.rs select_upgrade (:170-185): an empty --to is
		// a version that was given, so it is refused like any other that is
		// not one, with unpin and on a pinned installation too.
		{name: "empty version", given: true, message: "Select a valid exact version or unpin, not both."},
		{name: "empty version with unpin", given: true, unpin: true, message: "Select a valid exact version or unpin, not both."},
		{name: "empty version while pinned", given: true, pinned: true, message: "Select a valid exact version or unpin, not both."},
		{name: "wrong channel", exact: "1.2.4", message: "The selected version does not belong to the selected channel."},
		{name: "lower precedence", exact: "1.2.3-alpha.99", message: "Native installation does not permit a version downgrade."},
		{name: "different build at equal precedence", exact: installed + "+different", message: "Build metadata alone cannot select a different installed release."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt := installedExtensionReceipt{versionText: installed, channel: "alpha", version: version}
			if tc.pinned {
				pin := installed
				receipt.pinned = &pin
			}
			var exact *string
			if tc.exact != "" || tc.given {
				exact = &tc.exact
			}
			plan, err := selectPublishedExtensionVersion(receipt, tc.channel, exact, tc.unpin)
			if tc.message != "" {
				if err == nil || err.Error() != tc.message {
					t.Fatalf("selection = %+v (%v), want %q", plan, err, tc.message)
				}
				return
			}
			if err != nil || plan.Channel != release.NativeAlpha || plan.Exact != tc.exact ||
				plan.SkippedPinned != tc.skip || plan.Pin != tc.pin {
				t.Fatalf("selection = %+v (%v)", plan, err)
			}
		})
	}
}

func TestFrozenExtensionUpgradeRestoresOnlyExactMissingCommand(t *testing.T) {
	if flavor.Trial {
		t.Skip("trial refuses before inspecting an installation")
	}
	const product, binary, previous, newer = "ops", "tmt-ops", "1.2.3-alpha.4", "1.2.3-alpha.5"
	target, admitted := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !admitted {
		t.Fatal("unsupported fixture target")
	}
	name := binary + "-" + target + ".tar.gz"
	archive := func(version string) ([]byte, []byte) {
		var assets []map[string]string
		var entries []extensionArchiveTestEntry
		for _, path := range extensionRequiredFiles(binary) {
			entry := extensionArchiveTestEntry{name: path, mode: 0644, body: "fixture " + path}
			if path == binary {
				entry.mode, entry.body = 0755, "#!/bin/sh\nexit 42\n"
			}
			entries = append(entries, entry)
			assets = append(assets, map[string]string{"path": path})
		}
		payload := writeExtensionArchiveFixture(t, binary+"-"+target, entries)
		manifest, err := json.Marshal(map[string]any{
			"artifacts": map[string]any{name: map[string]any{
				"kind": "executable-zip", "name": name, "target_triples": []string{target},
				"checksums": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(payload))},
				"assets":    assets,
			}},
			"releases": []any{map[string]any{"app_name": binary, "app_version": version, "artifacts": []string{name}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return manifest, payload
	}
	oldManifest, oldArchive := archive(previous)
	newManifest, newArchive := archive(newer)
	// The native published_pointer_below_noops_equal_repairs_and_above_installs
	// fixture pins unchanged receipt bytes and one generation at equal version.
	for _, tc := range []struct {
		name, selected string
		stale          bool
		prefetch       bool
		foreign        bool
		drift          string
	}{
		{name: "equal preserves generation", selected: previous, prefetch: true},
		{name: "newer publishes once", selected: newer},
		{name: "stale predecessor refuses before acquisition", selected: newer, stale: true},
		{name: "foreign entry refuses before acquisition", selected: newer, foreign: true},
		{name: "owned link appears before lock", selected: newer, prefetch: true, drift: "link"},
		{name: "same receipt bytes replaced before lock", selected: newer, drift: "receipt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			write := func(path string, data []byte, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(path, data, mode); err != nil {
					t.Fatal(err)
				}
			}
			prefix := filepath.Join(world, "prefix")
			archivePath, manifestPath := filepath.Join(world, name), filepath.Join(world, "manifest.json")
			write(archivePath, oldArchive, 0600)
			write(manifestPath, oldManifest, 0600)
			initial, err := InstallLocalExtension(t.Context(), product, prefix, archivePath, manifestPath, release.NativeAlpha, "5.0.0", nil)
			if err != nil {
				t.Fatal(err)
			}
			command := filepath.Join(prefix, "bin", binary)
			oldRelease := filepath.Dir(initial.activeExecutable)
			oldFiles := snapshotExtensionPrefix(t, oldRelease)
			if err := os.Remove(command); err != nil {
				t.Fatal(err)
			}
			if tc.foreign {
				write(command, []byte("unrelated executable\n"), 0755)
			}
			expected := snapshotExtensionPrefix(t, prefix)
			var predecessor *ExtensionUpgradePredecessor
			if tc.prefetch {
				request, observed := InspectExtensionUpgradePrefetch(prefix, product, previous, tc.selected)
				if observed == nil || request.Product != product || request.Channel != release.NativeAlpha ||
					request.Target != target || request.Version != tc.selected {
					t.Fatalf("missing link concealed the exact predecessor: %+v, %+v", request, observed)
				}
				predecessor = observed
			}
			calls := 0
			acquire := func(_ context.Context, gotProduct string, channel release.NativeChannel, exact, gotTarget string,
				_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				t.Helper()
				calls++
				if gotProduct != product || channel != release.NativeAlpha || exact != tc.selected || gotTarget != target {
					t.Fatalf("unexpected acquisition: %s %s %s %s", gotProduct, channel, exact, gotTarget)
				}
				manifest, payload := oldManifest, oldArchive
				if exact == newer {
					manifest, payload = newManifest, newArchive
				}
				evidence := release.NativeReleaseEvidence{Version: exact, Channel: channel, Target: target, ArchiveName: name, ReleaseID: 11,
					ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
				if err := checks.Verify(evidence, manifest, payload); err != nil {
					return evidence, err
				}
				switch tc.drift {
				case "link":
					if err := os.Symlink(localExtensionCommandTarget(binary), command); err != nil {
						t.Fatal(err)
					}
				case "receipt":
					receipt := filepath.Join(oldRelease, nativeReceiptName)
					data, err := os.ReadFile(receipt)
					if err != nil {
						t.Fatal(err)
					}
					replacement := receipt + ".fixture"
					write(replacement, data, 0600)
					if err := os.Rename(replacement, receipt); err != nil {
						t.Fatal(err)
					}
				}
				expected = snapshotExtensionPrefix(t, prefix)
				return evidence, nil
			}
			approved := previous
			if tc.stale {
				approved = "1.2.3-alpha.3"
			}
			result, err := UpgradeSelectedPublishedExtension(t.Context(), product, prefix, approved, tc.selected,
				"5.0.0", acquire, nil, nil, predecessor)
			if tc.foreign || tc.drift != "" || tc.stale {
				var foreign *LocalExtensionSlotConflict
				if tc.foreign && (!errors.As(err, &foreign) || calls != 0) ||
					tc.stale && (!errors.Is(err, ErrExtensionUpgradePlanChanged) || calls != 0) ||
					tc.drift != "" && (!errors.Is(err, errNativeReleaseChanged) || calls != 1) {
					t.Fatalf("unfenced activation: result %+v, error %v, acquisitions %d", result, err, calls)
				}
				if result.Changed || !reflect.DeepEqual(snapshotExtensionPrefix(t, prefix), expected) {
					t.Fatal("refused upgrade changed the private prefix")
				}
				return
			}
			if err != nil || calls != 1 || result.Version != tc.selected || result.Changed != (tc.selected == newer) {
				t.Fatalf("upgrade result %+v (%v), acquisitions %d", result, err, calls)
			}
			link, err := os.Readlink(command)
			if err != nil || link != localExtensionCommandTarget(binary) {
				t.Fatalf("recovered link %q (%v)", link, err)
			}
			current, err := filepath.EvalSymlinks(command)
			if err != nil || current != result.activeExecutable ||
				!reflect.DeepEqual(snapshotExtensionPrefix(t, oldRelease), oldFiles) {
				t.Fatalf("wrong activation or predecessor bytes: %q (%v)", current, err)
			}
			generations, err := os.ReadDir(filepath.Dir(oldRelease))
			if err != nil {
				t.Fatal(err)
			}
			if tc.selected == previous {
				after := snapshotExtensionPrefix(t, prefix)
				delete(after, command)
				// The exclusive symlink insertion updates its containing directory's timestamp.
				delete(after, filepath.Dir(command))
				delete(expected, filepath.Dir(command))
				if len(generations) != 1 || current != initial.activeExecutable || !reflect.DeepEqual(after, expected) {
					t.Fatal("equal version republished or changed anything besides the absent link")
				}
			}
			if tc.selected == newer && (len(generations) != 2 || current == initial.activeExecutable) {
				t.Fatal("newer frozen release did not activate exactly once")
			}
		})
	}
}
