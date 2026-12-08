package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestNativeManagedActivationPreservesRunnablePredecessorAndNativeNeighbor(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	namespace := filepath.Join(prefix, "lib", flavor.Binary)
	id := "8faaf368-2d20-4720-aa0f-7731aa7dbf54"
	releases := filepath.Join(namespace, "releases")
	old := filepath.Join(releases, id)
	bin := filepath.Join(prefix, "bin")
	for _, dir := range []string{old, bin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	currentLink := filepath.Join(namespace, "current")
	launcher := filepath.Join(bin, flavor.Binary)
	for path, target := range map[string]string{
		currentLink: filepath.Join("releases", id),
		launcher:    filepath.Join("..", "lib", flavor.Binary, "current", flavor.Binary),
	} {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	older := "1.2.3-alpha.4"
	newer := "1.2.3-alpha.5"
	buildNativeManagedFixture(t, filepath.Join(old, flavor.Binary), older)
	oldBytes, err := os.ReadFile(filepath.Join(old, flavor.Binary))
	if err != nil {
		t.Fatal(err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	digest := func(body []byte) string { return fmt.Sprintf("%x", sha256.Sum256(body)) }
	archive := "tmt-cli-" + target + ".tar.gz"
	receipt := nativeInstallReceipt{
		SchemaVersion: 1, ReleaseID: id, Prefix: prefix, Version: older, Channel: release.NativeAlpha,
		PinnedVersion: []byte("null"), Archive: archive, ArchiveSHA256: strings.Repeat("a", 64),
		Target: target, Source: []byte(`"local-archive"`),
		FileSHA256: map[string]string{flavor.Binary: digest(oldBytes)},
	}
	candidate := map[string][]byte{}
	for _, name := range []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		body := []byte("fixture notice " + name)
		if err := os.WriteFile(filepath.Join(old, name), body, 0644); err != nil {
			t.Fatal(err)
		}
		receipt.FileSHA256[name] = digest(body)
		candidate[name] = body
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, nativeReceiptName), body, 0600); err != nil {
		t.Fatal(err)
	}
	newExecutable := filepath.Join(t.TempDir(), flavor.Binary)
	buildNativeManagedFixture(t, newExecutable, newer)
	candidate["tmt"], err = os.ReadFile(newExecutable)
	if err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(bin, "tmt")
	if flavor.NativeCompatible {
		native = filepath.Join(prefix, "native", "bin", "tmt")
		if err := os.MkdirAll(filepath.Dir(native), 0700); err != nil {
			t.Fatal(err)
		}
	}
	nativeBytes := []byte("unrelated native tmt fixture")
	if oracle := os.Getenv("TMT_GO_PARITY_NATIVE"); oracle != "" {
		nativeBytes, err = os.ReadFile(oracle)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(native, nativeBytes, 0755); err != nil {
		t.Fatal(err)
	}
	probe := func(want string) {
		t.Helper()
		result := runNativeManagedFixture(t, launcher, "--version")
		// Native prints the bare version (tmt-cli main.rs:287-288); its own
		// probe trims it (native_install/upgrade_artifact_tests.rs:205-209).
		if strings.TrimSpace(string(result.Stdout)) != want {
			t.Fatalf("active binary version = %q, want %s", result.Stdout, want)
		}
	}
	current, err := ReadNativeInstallation(launcher)
	if err != nil {
		t.Fatal(err)
	}
	handoff := nativeHandoffRequest{Prefix: prefix, ExpectedCurrent: id}
	if observed, err := handoff.currentInstallation(); err != nil || observed.Executable() != current.Executable() {
		t.Fatalf("handoff receipt = %+v, %v", observed, err)
	}
	if err := withActiveNativeRelease(launcher, func() error {
		directory, err := os.Open(namespace)
		if err != nil {
			return err
		}
		defer directory.Close()
		lock, err := openNativeInstallLock(directory)
		if err == nil {
			lock.Close()
			t.Fatal("managed guidance did not retain the installation lock")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	next := release.NativeInstalledVersion{Version: newer, Channel: release.NativeAlpha}
	evidence := release.NativeReleaseEvidence{
		Channel: next.Channel, Version: newer, ArchiveName: archive,
		ArchiveSHA256: strings.Repeat("b", 64), ManifestSHA256: strings.Repeat("c", 64), ReleaseID: 63, Target: target,
	}
	var transfer nativeHandoffRequest
	if flavor.NativeCompatible && !flavor.Trial {
		transfer = stageNativeHandoffFixture(t, prefix, id, evidence, candidate)
		evidence.ArchiveSHA256, evidence.ManifestSHA256 = transfer.ArchiveSHA256, transfer.ManifestSHA256
	}
	selection, err := release.SelectNativeUpgrade(current.State(), "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	conflict := evidence
	conflict.Version = older
	// Native's one text for other bytes at the installed version
	// (native_install/mod.rs :373-386).
	if _, err := activateNativeRelease(t.Context(), current, selection, conflict, candidate, nil); err == nil ||
		err.Error() != "Installed target or equal-version artifact integrity does not match." {
		t.Fatalf("different archive at the installed version = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = activateNativeRelease(ctx, current, selection, evidence, candidate, func(event release.NativeProgress) {
		if event.Kind == "activating" {
			cancel()
		}
	})
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("canceled activation = %v", err)
	}
	if entries, err := os.ReadDir(releases); err != nil || len(entries) != 1 || entries[0].Name() != id {
		t.Fatalf("canceled stage was retained: %v (%v)", entries, err)
	}
	// A verified historical receipt is distinct from the exact current
	// generation even when both carry the same version and file bytes.
	historical := receipt
	historical.ReleaseID = "8faaf368-2d20-4720-aa0f-7731aa7dbf55"
	history := filepath.Join(releases, historical.ReleaseID)
	if err := os.Mkdir(history, 0700); err != nil {
		t.Fatal(err)
	}
	for name := range historical.FileSHA256 {
		source := filepath.Join(old, name)
		body, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		mode, err := os.Stat(source)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(history, name), body, mode.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	historicalBytes, err := json.Marshal(historical)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(history, nativeReceiptName), historicalBytes, 0600); err != nil {
		t.Fatal(err)
	}
	formerSentinel := filepath.Join(prefix, "lib", "tmux-team", "private-sentinel")
	if !flavor.NativeCompatible {
		writeIntegrationFixture(t, formerSentinel, []byte("unrelated default-flavor namespace"))
	}
	probe(older)
	var phases []string
	result, err := activateNativeRelease(t.Context(), current, selection, evidence, candidate, func(event release.NativeProgress) {
		phases = append(phases, event.Kind)
	})
	if err != nil || !result.Changed || result.State != next || !reflect.DeepEqual(phases, []string{"activating", "activated"}) {
		t.Fatalf("activation = %+v %v (%v)", result, phases, err)
	}
	selected, err := ReadNativeInstallation(launcher)
	if err != nil || selected.State() != next || selected.Executable() != result.ActiveExecutable {
		t.Fatalf("new active release = %+v (%v)", selected, err)
	}
	probe(newer)
	if !flavor.NativeCompatible {
		if data, err := os.ReadFile(formerSentinel); err != nil || string(data) != "unrelated default-flavor namespace" {
			t.Fatalf("default flavor changed the former native namespace: %q (%v)", data, err)
		}
	}
	if _, err := os.Lstat(history); (flavor.Trial && err != nil) || (!flavor.Trial && !os.IsNotExist(err)) {
		t.Fatalf("historical CLI release after activation (trial=%t): %v", flavor.Trial, err)
	}
	// Native's text for a superseded expected release (native_install/mod.rs
	// :352-356), still a changed release to errors.Is.
	if _, err := handoff.currentInstallation(); !errors.Is(err, errNativeReleaseChanged) ||
		err.Error() != "The installed release or pin changed while downloading. Retry from the active executable." {
		t.Fatalf("handoff admitted a superseded receipt: %v", err)
	}
	refreshRoot := filepath.Join(t.TempDir(), "refresh-state")
	if flavor.NativeCompatible {
		refresh := invokeNativeManagedFixture(t, selected.Executable(), refreshRoot,
			"__native-refresh-skills", "--managed", "--json")
		if refresh.ExitCode != 0 || len(refresh.Stderr) != 0 ||
			string(refresh.Stdout) != "{\"refreshed\":[],\"skipped\":[],\"conflicts\":[]}\n" {
			t.Fatalf("managed refresh worker = %s %s (exit %d)", refresh.Stdout, refresh.Stderr, refresh.ExitCode)
		}
		testRecordedIntegrationWorker(t, selected.Executable(), current.Executable())
	} else {
		const refusal = `{"error":{"code":"ISOLATED_INSTALLATION_REFUSED","message":"This worker can change shared installation state and requires the merged tmt build."}}` + "\n"
		for _, args := range [][]string{
			{"__native-refresh-skills", "--managed", "--json"},
			{"__native-refresh-integrations", "--json"},
		} {
			out := invokeNativeManagedFixture(t, selected.Executable(), refreshRoot, args...)
			if out.ExitCode != 1 || len(out.Stderr) != 0 || string(out.Stdout) != refusal {
				t.Fatalf("isolated refresh %q = %s %s (exit %d)", args, out.Stdout, out.Stderr, out.ExitCode)
			}
		}
	}
	if _, err := os.Lstat(refreshRoot); !os.IsNotExist(err) {
		t.Fatalf("managed refresh provisioned a fresh root: %v", err)
	}
	if err := withActiveNativeRelease(current.Executable(), func() error {
		t.Fatal("superseded release obtained managed guidance authority")
		return nil
	}); err == nil {
		t.Fatal("superseded release did not return a refusal")
	}
	for _, fixture := range []struct {
		path     string
		expected []byte
	}{
		{native, nativeBytes},
		{filepath.Join(old, flavor.Binary), oldBytes},
	} {
		got, err := os.ReadFile(fixture.path)
		if err != nil || !bytes.Equal(got, fixture.expected) {
			t.Fatalf("activation changed %s: %v", fixture.path, err)
		}
	}
	if _, err := activateNativeRelease(t.Context(), current, selection, evidence, candidate, nil); err == nil {
		t.Fatal("superseded release could activate again")
	}
	if flavor.NativeCompatible && !flavor.Trial {
		proveNativeHandoffParent(t, selected, transfer)
		proveNativeHandoffChild(t, newExecutable, native, selected, transfer)
		probe(newer)
	}
	proveNativeUninstall(t, prefix, launcher, namespace, newExecutable, native, nativeBytes)
}

func proveNativeUninstall(t *testing.T, prefix, launcher, namespace, loose, neighbor string, nativeBytes []byte) {
	t.Helper()
	root := filepath.Join(t.TempDir(), flavor.Binary)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	const contents = "private TMT state"
	state := filepath.Join(root, "owned-state")
	if err := os.WriteFile(state, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(neighbor, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(prefix, "bin", "tmux-team")
	expected := []string{launcher, namespace}
	if flavor.NativeCompatible {
		if flavor.Trial {
			if err := os.Symlink(nativeManagedLinkTarget(), alias); err != nil {
				t.Fatal(err)
			}
		} else if target, err := os.Readlink(alias); err != nil || target != nativeManagedLinkTarget() {
			t.Fatalf("unchanged handoff did not restore the alias: %q, %v", target, err)
		}
		expected = []string{launcher, alias, namespace}
	}
	denied := invokeNativeManagedFixture(t, launcher, root, "uninstall", "--json")
	if denied.ExitCode != 1 || !bytes.Contains(denied.Stdout, []byte("UNINSTALL_CONSENT_REQUIRED")) || len(denied.Stderr) != 0 {
		t.Fatalf("unconsented uninstall = %d: %s %s", denied.ExitCode, denied.Stdout, denied.Stderr)
	}
	if _, err := ReadNativeInstallation(launcher); err != nil {
		t.Fatalf("declined uninstall changed release: %v", err)
	}
	finish := func(result []byte, want []string, deleted bool) {
		t.Helper()
		var report struct {
			Removed []string
			Kept    []NativeUninstallKeep
			Data    struct {
				Path    string
				Deleted bool
			}
		}
		if err := json.Unmarshal(result, &report); err != nil || !reflect.DeepEqual(report.Removed, want) ||
			report.Kept == nil || len(report.Kept) != 0 || report.Data.Path != root || report.Data.Deleted != deleted {
			t.Fatalf("uninstall report = %s (%v), want removed %v and deleted=%t", result, err, want, deleted)
		}
	}
	defaultResult := invokeNativeManagedFixture(t, launcher, root, "uninstall", "--yes", "--json")
	if defaultResult.ExitCode != 0 || len(defaultResult.Stderr) != 0 {
		t.Fatalf("default uninstall = %d: %s %s", defaultResult.ExitCode, defaultResult.Stdout, defaultResult.Stderr)
	}
	finish(defaultResult.Stdout, expected, false)
	for _, absent := range expected {
		if _, err := os.Lstat(absent); !os.IsNotExist(err) {
			t.Fatalf("removed path %s still exists: %v", absent, err)
		}
	}
	if retained, err := os.ReadFile(state); err != nil || string(retained) != contents {
		t.Fatalf("default uninstall changed data: %q (%v)", retained, err)
	}
	if target, err := os.Readlink(filepath.Join(root, "outside")); err != nil || target != neighbor {
		t.Fatalf("default uninstall changed data inventory: %q (%v)", target, err)
	}
	purge := invokeNativeManagedFixture(t, loose, root, "uninstall", "--prefix", prefix, "--purge", "--yes", "--json")
	if purge.ExitCode != 0 || len(purge.Stderr) != 0 {
		t.Fatalf("purge = %d: %s %s", purge.ExitCode, purge.Stdout, purge.Stderr)
	}
	finish(purge.Stdout, []string{root}, true)
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("purge left selected data root: %v", err)
	}
	if outside, err := os.ReadFile(neighbor); err != nil || !bytes.Equal(outside, nativeBytes) {
		t.Fatalf("uninstall or purge changed the native neighbor: %v", err)
	}
}

func TestNativeStageFencesReplacedPointerAndRetainsActivatedRelease(t *testing.T) {
	for _, replace := range []bool{true, false} {
		name := "finalization error"
		if replace {
			name = "replaced pointer"
		}
		t.Run(name, func(t *testing.T) {
			path := t.TempDir()
			root, err := os.OpenRoot(path)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			directory, err := root.Open(".")
			if err != nil {
				t.Fatal(err)
			}
			defer directory.Close()
			if err := root.Mkdir("releases", 0700); err != nil {
				t.Fatal(err)
			}
			var releaseID string
			write := func(stage *os.Root, id string) error {
				releaseID = id
				return writeStagedNativeFile(stage, "fixture", []byte("verified bytes"), 0644)
			}
			verify := func(*os.Root) error {
				if !replace {
					return nil
				}
				pointer := ".current-" + releaseID
				// Retain the original inode, then substitute a different pointer.
				if err := root.Rename(pointer, ".moved-current"); err != nil {
					return err
				}
				return root.Symlink("unrelated", pointer)
			}
			finalization := errors.New("command link not published")
			finalize := func() error { return finalization }
			retention := nativeReleaseRetention{
				previous: "8faaf368-2d20-4720-aa0f-7731aa7dbf54",
				verify: func(*os.File, string) error {
					t.Fatal("failed finalization or activation reached retention")
					return nil
				},
			}
			relative, err := publishNativeStage(t.Context(), root, directory, write, verify,
				func() error { return nil }, finalize, retention, nil)
			if replace {
				if relative != "" || !errors.Is(err, errNativeReleaseChanged) {
					t.Fatalf("replacement was not refused: %q (%v)", relative, err)
				}
				if got, err := root.Readlink(".current-" + releaseID); err != nil || got != "unrelated" {
					t.Fatalf("replacement pointer was touched: %q (%v)", got, err)
				}
				for _, removed := range []string{"current", filepath.Join("releases", releaseID)} {
					if _, err := root.Lstat(removed); !os.IsNotExist(err) {
						t.Fatalf("%s survived pre-activation refusal: %v", removed, err)
					}
				}
				return
			}
			if relative != filepath.Join("releases", releaseID) || !errors.Is(err, finalization) {
				t.Fatalf("activated release was misreported: %q (%v)", relative, err)
			}
			if pointer, err := root.Readlink("current"); err != nil || pointer != relative {
				t.Fatalf("activation was not retained: %q (%v)", pointer, err)
			}
			if body, err := root.ReadFile(filepath.Join(relative, "fixture")); err != nil || string(body) != "verified bytes" {
				t.Fatalf("activated bytes were lost: %q (%v)", body, err)
			}
		})
	}
}

func TestNativeRetentionRefusesUnverifiedInventory(t *testing.T) {
	const active = "8faaf368-2d20-4720-aa0f-7731aa7dbf54"
	const previous = "8faaf368-2d20-4720-aa0f-7731aa7dbf55"
	const older = "8faaf368-2d20-4720-aa0f-7731aa7dbf56"
	for _, scenario := range []string{"current drift", "damaged active", "unreadable inventory", "linked inventory"} {
		t.Run(scenario, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := root.Mkdir("releases", 0700); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{active, previous, older} {
				if err := root.Mkdir(filepath.Join("releases", id), 0700); err != nil {
					t.Fatal(err)
				}
			}
			target := active
			if scenario == "current drift" {
				target = previous
			}
			if err := root.Symlink(filepath.Join("releases", target), "current"); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "unreadable inventory":
				if err := root.Chmod("releases", 0300); err != nil {
					t.Fatal(err)
				}
				defer root.Chmod("releases", 0700)
			case "linked inventory":
				if err := root.Rename("releases", "outside"); err != nil {
					t.Fatal(err)
				}
				if err := root.Symlink("outside", "releases"); err != nil {
					t.Fatal(err)
				}
			}
			var checked []string
			damaged := errors.New("fixture receipt damaged")
			err = pruneNativeReleases(root, active, previous, func(_ *os.File, id string) error {
				checked = append(checked, id)
				if scenario == "damaged active" {
					return damaged
				}
				return nil
			})
			var wantChecked []string
			// On macOS os.Root may need to read the inventory while
			// opening the active receipt. Either permission refusal is safe.
			if !flavor.Trial && scenario != "current drift" &&
				(scenario != "unreadable inventory" || len(checked) > 0) {
				wantChecked = []string{active}
			}
			if !reflect.DeepEqual(checked, wantChecked) || (err == nil) != flavor.Trial {
				t.Fatalf("retention checked %v, error %v; want checked %v", checked, err, wantChecked)
			}
			if !flavor.Trial && ((scenario == "damaged active" && !errors.Is(err, damaged)) ||
				(scenario == "unreadable inventory" && !errors.Is(err, os.ErrPermission))) {
				t.Fatalf("retention refusal = %v", err)
			}
			if scenario == "unreadable inventory" {
				if err := root.Chmod("releases", 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []string{active, previous, older} {
				if _, err := root.Lstat(filepath.Join("releases", id)); err != nil {
					t.Fatalf("retention changed %s: %v", id, err)
				}
			}
		})
	}
}
