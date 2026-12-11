//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func TestLegacyNativeHandoffSameLayoutMatchesNative(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	goExecutable := filepath.Join(t.TempDir(), "tmt")
	buildNativeManagedFixture(t, goExecutable, "1.2.3-alpha.5")
	binary, err := os.ReadFile(goExecutable)
	if err != nil {
		t.Fatal(err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	archiveName := "tmt-cli-" + target + ".tar.gz"
	files := map[string][]byte{
		"tmt": binary, "LICENSE": []byte("private license"),
		"NATIVE-INSTALL.md": []byte("private guidance"), "THIRD-PARTY-NOTICES.txt": []byte("private notice"),
	}
	runFixture := func(t *testing.T, executable string) []string {
		t.Helper()
		prefix, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		probe := runNativeManagedFixture(t, executable, "__native-install", "--handoff-version", "1", "--probe", "--json")
		if string(probe.Stdout) != "{\"protocol\":1}\n" {
			t.Fatalf("legacy probe: %s", probe.Stdout)
		}
		stage := func(version, previous string) nativeHandoffRequest {
			t.Helper()
			request := stageNativeHandoffFixture(t, prefix, previous,
				release.NativeReleaseEvidence{Target: target, Version: version, ArchiveName: archiveName, ReleaseID: 42, Channel: release.NativeAlpha}, files)
			request.Protocol = 1
			return request
		}
		old := stage("1.2.3-alpha.3", "")
		_, err = InstallOfflineCLI(t.Context(), old.Archive, old.Manifest, prefix, target, release.NativeAlpha, false, false)
		must(err)
		currentRoot, formerRoot := putOfflineCLIInFormerLayout(t, prefix)
		observed, err := readRetainedNativeInstallation(formerRoot)
		must(err)
		oldID := observed.releaseID
		run := func(request nativeHandoffRequest, status int) *NativeHandoffInstallation {
			t.Helper()
			input, err := json.Marshal(request)
			must(err)
			out := invokeNativeManagedFixtureInput(t, executable, "", input, "__native-install", "--handoff-version", "1", "--json")
			var document struct {
				Protocol     uint32                     `json:"protocol"`
				Installation *NativeHandoffInstallation `json:"installation"`
				Error        *string                    `json:"error"`
			}
			if out.ExitCode != status || len(out.Stderr) != 0 || json.Unmarshal(out.Stdout, &document) != nil ||
				document.Protocol != 1 || (document.Error != nil) != (status != 0) ||
				(document.Installation == nil) != (status != 0) ||
				!bytes.HasPrefix(out.Stdout, []byte(`{"protocol":1,"installation":`)) ||
				!bytes.Contains(out.Stdout, []byte(`,"error":`)) {
				t.Fatalf("v1 handoff exit=%d stdout=%q stderr=%q", out.ExitCode, out.Stdout, out.Stderr)
			}
			return document.Installation
		}
		assertLinks := func(root string) {
			t.Helper()
			link := nativeFormerLinkTarget()
			if root == currentRoot {
				link = nativeManagedLinkTarget()
			}
			for _, name := range []string{"tmt", "tmux-team"} {
				if got, err := os.Readlink(filepath.Join(prefix, "bin", name)); err != nil || got != link {
					t.Fatalf("%s link = %q (%v), want %q", name, got, err, link)
				}
			}
		}
		checkRelease := func(report *NativeHandoffInstallation, root, version string, changed bool) string {
			t.Helper()
			if report == nil || report.Version != version || report.Changed != changed ||
				report.Executable != filepath.Join(prefix, "bin", "tmt") ||
				filepath.Dir(filepath.Dir(filepath.Dir(report.ActiveExecutable))) != root {
				t.Fatalf("v1 report = %+v, want root %q version %q changed=%t", report, root, version, changed)
			}
			got, err := os.ReadFile(report.ActiveExecutable)
			if err != nil || !bytes.Equal(got, binary) {
				t.Fatalf("published CLI bytes differ (%v)", err)
			}
			assertLinks(root)
			return filepath.Base(filepath.Dir(report.ActiveExecutable))
		}

		first := stage("1.2.3-alpha.4", oldID)
		firstID := checkRelease(run(first, 0), formerRoot, first.Version, true)
		second := stage("1.2.3-alpha.5", firstID)
		secondID := checkRelease(run(second, 0), formerRoot, second.Version, true)
		if _, err := os.Lstat(currentRoot); !os.IsNotExist(err) {
			t.Fatalf("former layout publication created a current layout: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(formerRoot, "releases", oldID)); !os.IsNotExist(err) {
			t.Fatalf("superseded generation was retained: %v", err)
		}
		if _, err := os.Stat(filepath.Join(formerRoot, "releases", firstID)); err != nil {
			t.Fatalf("exact predecessor was pruned: %v", err)
		}
		second.ExpectedCurrent = secondID
		ownedLink := filepath.Join(prefix, "bin", "tmux-team")
		must(os.Remove(ownedLink))
		before := snapshotNativeInspection(t, prefix)
		checkRelease(run(second, 0), formerRoot, second.Version, false)
		after := snapshotNativeInspection(t, prefix)
		delete(after, ownedLink)
		if !reflect.DeepEqual(before, after) {
			t.Fatal("same-version replay changed more than the missing owned link")
		}
		must(os.Remove(ownedLink))
		must(os.WriteFile(ownedLink, []byte("unrelated command"), 0700))
		before = snapshotNativeInspection(t, prefix)
		run(second, 1)
		if !reflect.DeepEqual(before, snapshotNativeInspection(t, prefix)) {
			t.Fatal("foreign command refusal changed the installation")
		}
		replaceOfflineTestLink(t, ownedLink, nativeFormerLinkTarget())

		moved := stage("1.2.3-alpha.6", secondID)
		_, err = InstallOfflineCLI(t.Context(), moved.Archive, moved.Manifest, prefix, target, release.NativeAlpha, false, false)
		must(err)
		current, err := InspectNativeInstallation(filepath.Join(prefix, "bin", "tmt"))
		must(err)
		latest := stage("1.2.3-alpha.7", secondID)
		before = snapshotNativeInspection(t, prefix)
		run(latest, 1)
		if !reflect.DeepEqual(before, snapshotNativeInspection(t, prefix)) {
			t.Fatal("stale former receipt refusal changed the installation")
		}
		latest.ExpectedCurrent = current.releaseID
		formerBefore := snapshotNativeInspection(t, formerRoot)
		checkRelease(run(latest, 0), currentRoot, latest.Version, true)
		if !reflect.DeepEqual(formerBefore, snapshotNativeInspection(t, formerRoot)) {
			t.Fatal("v1 current-layout publication modified former rollback files")
		}
		var generations []string
		for _, root := range []string{formerRoot, currentRoot} {
			entries, err := os.ReadDir(filepath.Join(root, "releases"))
			must(err)
			generations = append(generations, filepath.Base(root), strings.Repeat("release ", len(entries)))
		}
		return generations
	}
	got := runFixture(t, goExecutable)
	t.Run("native", func(t *testing.T) {
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if native == "" {
			t.Skip("native handoff oracle unavailable")
		}
		body, err := os.ReadFile(native)
		if err != nil {
			t.Fatal(err)
		}
		oracle := filepath.Join(t.TempDir(), "tmt")
		if err := os.WriteFile(oracle, body, 0700); err != nil {
			t.Fatal(err)
		}
		if want := runFixture(t, oracle); !slices.Equal(got, want) {
			t.Fatalf("retained layout inventories differ: Go %q, native %q", got, want)
		}
		t.Logf("LEGACY_HANDOFF_SAME_LAYOUT both arms %q", got)
	})
}
