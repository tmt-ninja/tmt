//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// After the merge every user runs `tmt upgrade` from an installed Rust
// release into a Go archive. The Rust updater verifies the archive, then
// runs the extracted candidate twice (native_install/handoff.rs
// upgrade_observed :499-659): `__native-install --handoff-version 3
// --probe --json`, whose stdout must equal its own probe_version(3), and
// `__native-install --handoff-version 3 --json` with the transfer on
// stdin. The Rust upgrade command then runs five children in the activated
// executable (tmt-cli native_upgrade_command.rs and its database,
// compaction, integrations and extensions modules). Rust's updater cannot
// be pointed at a local release (its `tmt upgrade` has no local archive
// option and its fetcher is private), so this row replays those calls
// exactly, with an environment that carries no GH_TOKEN or GITHUB_TOKEN as
// the updater's `env -u` does, against a real Rust release installed by
// the Rust build's own offline installer.
func TestRustReleaseUpgradesToTheGoBuildThroughTheHandOff(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, upgrade, uninstall): they write provider or installation state, so they run only in GitHub Actions")
	}
	rustBuild := os.Getenv("TMT_GO_PARITY_NATIVE")
	if rustBuild == "" {
		t.Skip("native oracle unavailable: this row needs the Rust build")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("native release target unavailable")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	rustBytes, err := os.ReadFile(rustBuild)
	must(err)
	goBuild := filepath.Join(world, "go-build", "tmt")
	must(os.MkdirAll(filepath.Dir(goBuild), 0700))
	buildNativeManagedFixture(t, goBuild, "1.2.4")
	goBytes, err := os.ReadFile(goBuild)
	must(err)

	type privateWorld struct {
		home, prefix string
		env          []string
	}
	newWorld := func(name string) privateWorld {
		home := filepath.Join(world, name+"-home")
		must(os.Mkdir(home, 0700))
		w := privateWorld{home: home, prefix: filepath.Join(world, name+"-prefix")}
		for key, value := range map[string]string{
			"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_DATA_HOME": filepath.Join(home, ".local", "share"), "XDG_STATE_HOME": filepath.Join(home, ".local", "state"),
			"XDG_CACHE_HOME": filepath.Join(home, ".cache"), "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"),
			"CODEX_HOME": filepath.Join(home, ".codex"), "TMT_HOME": filepath.Join(home, "core"),
			"TMT_GO_HOME": filepath.Join(home, "go-core"), "TMUX_TMPDIR": home,
			"HERDR_CONFIG_PATH": filepath.Join(home, ".config", "herdr", "config.toml"),
			// No network: every child here works on local state only.
			"HTTPS_PROXY": "http://127.0.0.1:1", "HTTP_PROXY": "http://127.0.0.1:1",
		} {
			w.env = append(w.env, key+"="+value)
		}
		return w
	}
	run := func(w privateWorld, input []byte, program string, args ...string) ports.Bounded {
		t.Helper()
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: program, Args: args, Dir: w.home, Env: w.env, Stdin: input,
			Timeout: 60 * time.Second, MaxOut: 4 << 20,
		})
		if err != nil || result.Truncated {
			t.Fatalf("%s %v: %v (truncated=%v)", program, args, err, result.Truncated)
		}
		return result
	}
	installOffline := func(w privateWorld, archive, manifest string) {
		t.Helper()
		out := run(w, nil, rustBuild, "__native-install", "--product", "cli", "--archive", archive,
			"--manifest", manifest, "--prefix", w.prefix, "--channel", "stable", "--json")
		if out.ExitCode != 0 || len(out.Stderr) != 0 {
			t.Fatalf("the Rust offline installer: exit %d stdout %s stderr %s", out.ExitCode, out.Stdout, out.Stderr)
		}
	}
	currentID := func(prefix string) string {
		t.Helper()
		pointer, err := os.Readlink(filepath.Join(prefix, "lib", "tmt", "current"))
		must(err)
		return filepath.Base(pointer)
	}
	executableOf := func(prefix, id string) string {
		return filepath.Join(prefix, "lib", "tmt", "releases", id, "tmt")
	}
	expectBytes := func(path string, want []byte, what string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s at %s differs (%v)", what, path, err)
		}
	}

	// (a) A real Rust release, installed by the Rust build itself.
	rustArchive, rustManifest := offlineActivationArchive(t, world, "rust-cli", target, "1.2.3", "tmt-cli", "tmt", rustBytes, "notice")
	main, twin := newWorld("main"), newWorld("twin")
	for _, w := range []privateWorld{main, twin} {
		installOffline(w, rustArchive, rustManifest)
	}
	rustID := currentID(main.prefix)
	expectBytes(executableOf(main.prefix, rustID), rustBytes, "the installed Rust executable")

	// (b) The Go archive, as a published transfer names it.
	request := stageNativeHandoffFixture(t, main.prefix, rustID, release.NativeReleaseEvidence{
		Target: target, Version: "1.2.4", ArchiveName: "tmt-cli-" + target + ".tar.gz", ReleaseID: 42, Channel: release.NativeStable,
	}, map[string][]byte{
		"tmt": goBytes, "LICENSE": []byte("private license"),
		"NATIVE-INSTALL.md": []byte("private guidance"), "THIRD-PARTY-NOTICES.txt": []byte("private notice"),
	})

	// (b') The Rust build's offline installer takes the Go archive into a
	// second prefix. Its acquisition (artifact.rs acquire_product) applies
	// everything the updater's acquire_candidate applies plus the archive
	// inventory, so this is stronger than the updater's own check.
	second := newWorld("second")
	installOffline(second, request.Archive, request.Manifest)
	expectBytes(executableOf(second.prefix, currentID(second.prefix)), goBytes, "the Go executable the Rust installer published")

	// Provider directories of the main world, before anything Go runs.
	providerDirs := func(w privateWorld) map[string]map[string]nativeInspectionEntry {
		snapshot := map[string]map[string]nativeInspectionEntry{}
		for _, dir := range []string{".claude", ".codex", ".config", ".gemini", ".pi"} {
			path := filepath.Join(w.home, dir)
			if _, err := os.Lstat(path); err == nil {
				snapshot[dir] = snapshotNativeInspection(t, path)
			} else {
				snapshot[dir] = nil
			}
		}
		return snapshot
	}
	providersBefore := providerDirs(main)

	// (c) The two calls of handoff.rs :545-659, in order.
	candidate := filepath.Join(world, "staging", "candidate", "tmt")
	must(os.MkdirAll(filepath.Dir(candidate), 0700))
	must(os.WriteFile(candidate, goBytes, 0700))
	probe := func(program string) any {
		t.Helper()
		out := run(main, nil, program, "__native-install", "--handoff-version", "3", "--probe", "--json")
		var document any
		if out.ExitCode != 0 || len(out.Stderr) != 0 || json.Unmarshal(out.Stdout, &document) != nil {
			t.Fatalf("%s probe: exit %d stdout %q stderr %q", program, out.ExitCode, out.Stdout, out.Stderr)
		}
		return document
	}
	if goProbe, rustProbe := probe(candidate), probe(rustBuild); !reflect.DeepEqual(goProbe, rustProbe) {
		t.Fatalf("the Go candidate's probe %v differs from the Rust build's probe_version(3) %v", goProbe, rustProbe)
	}
	rustRelease := filepath.Join(main.prefix, "lib", "tmt", "releases", rustID)
	rustBefore := snapshotNativeInspection(t, rustRelease)
	handOff := func(request nativeHandoffRequest) *NativeHandoffInstallation {
		t.Helper()
		input, err := json.Marshal(request)
		must(err)
		out := run(main, input, candidate, "__native-install", "--handoff-version", "3", "--json")
		var document struct {
			Protocol     uint32                     `json:"protocol"`
			Installation *NativeHandoffInstallation `json:"installation"`
			Error        *string                    `json:"error"`
		}
		if out.ExitCode != 0 || len(out.Stderr) != 0 || json.Unmarshal(out.Stdout, &document) != nil ||
			document.Protocol != 3 || document.Error != nil || document.Installation == nil {
			t.Fatalf("the hand-off: exit %d stdout %q stderr %q", out.ExitCode, out.Stdout, out.Stderr)
		}
		return document.Installation
	}
	report := handOff(request)
	goID := currentID(main.prefix)
	if goID == rustID || report.Version != "1.2.4" || !report.Changed ||
		report.Executable != filepath.Join(main.prefix, "bin", "tmt") || report.ActiveExecutable != executableOf(main.prefix, goID) {
		t.Fatalf("hand-off report %+v, current release %s (Rust release %s)", report, goID, rustID)
	}
	expectBytes(report.ActiveExecutable, goBytes, "the published Go executable")
	if after := snapshotNativeInspection(t, rustRelease); !reflect.DeepEqual(rustBefore, after) {
		t.Fatal("the retained Rust release changed")
	}
	if link, err := os.Readlink(filepath.Join(main.prefix, "bin", "tmt")); err != nil || link != nativeManagedLinkTarget() {
		t.Fatalf("bin/tmt = %q (%v), want %q", link, err, nativeManagedLinkTarget())
	}
	if version := run(main, nil, filepath.Join(main.prefix, "bin", "tmt"), "--version"); version.ExitCode != 0 ||
		!strings.Contains(string(version.Stdout), "1.2.4") {
		t.Fatalf("the launcher after the hand-off: exit %d stdout %q stderr %q", version.ExitCode, version.Stdout, version.Stderr)
	}

	// (d) The same transfer again repairs nothing and changes nothing.
	request.ExpectedCurrent = goID
	before := snapshotNativeInspection(t, main.prefix)
	if replay := handOff(request); replay.Changed || replay.Version != "1.2.4" {
		t.Fatalf("replay report %+v", replay)
	}
	if !reflect.DeepEqual(before, snapshotNativeInspection(t, main.prefix)) {
		t.Fatal("the replay changed the installation")
	}

	// The five children the Rust upgrade runs in the activated executable,
	// each compared with the Rust build's answer in the twin world, whose
	// active release is the Rust one. Paths and the two versions are masked.
	twinActive := executableOf(twin.prefix, currentID(twin.prefix))
	mask := strings.NewReplacer(main.prefix, "<prefix>", twin.prefix, "<prefix>", main.home, "<home>", twin.home, "<home>",
		"1.2.4", "<version>", "1.2.3", "<version>", goID, "<release>", currentID(twin.prefix), "<release>")
	child := func(name string, input func(privateWorld) []byte, args ...string) (ports.Bounded, ports.Bounded) {
		t.Helper()
		goOut := run(main, input(main), report.ActiveExecutable, args...)
		rustOut := run(twin, input(twin), twinActive, args...)
		goRow := [3]string{strconv.Itoa(goOut.ExitCode), mask.Replace(string(goOut.Stdout)), mask.Replace(string(goOut.Stderr))}
		rustRow := [3]string{strconv.Itoa(rustOut.ExitCode), mask.Replace(string(rustOut.Stdout)), mask.Replace(string(rustOut.Stderr))}
		if goRow != rustRow {
			t.Errorf("%s differs\n    go: exit %s stdout %q stderr %q\n  rust: exit %s stdout %q stderr %q",
				name, goRow[0], goRow[1], goRow[2], rustRow[0], rustRow[1], rustRow[2])
		}
		return goOut, rustOut
	}
	none := func(privateWorld) []byte { return nil }
	child("rename the database", none, "__native-rename-database", "--json")
	child("compact the database", none, "__native-compact-database", "--json")
	child("refresh managed skills", none, "__native-refresh-skills", "--managed", "--json")
	child("refresh integrations", none, "__native-refresh-integrations", "--json")
	goPlan, rustPlan := child("plan extension upgrades", none, "__native-upgrade-extensions", "--json", "--plan")
	// With no extension installed the plan has nothing pending, so the
	// Rust updater stops there (extensions.rs :94-96). The apply child is
	// still asked here with each arm's own plan, which it accepts only
	// with no product rows (upgrade_all.rs :155-164).
	plans := map[string][]byte{main.home: goPlan.Stdout, twin.home: rustPlan.Stdout}
	child("apply extension upgrades", func(w privateWorld) []byte { return plans[w.home] }, "__native-upgrade-extensions", "--json", "--yes")

	if after := providerDirs(main); !reflect.DeepEqual(providersBefore, after) {
		t.Fatal("a provider directory under the private HOME was created or changed")
	}

	// (e) The Go build uninstalls with the Rust release retained.
	// Without --yes a JSON uninstall asks for consent and removes nothing
	// (seen in run 48271269201: UNINSTALL_CONSENT_REQUIRED, exit 1).
	before = snapshotNativeInspection(t, main.prefix)
	preview := run(main, nil, filepath.Join(main.prefix, "bin", "tmt"), "uninstall", "--json")
	if preview.ExitCode != 1 || len(preview.Stderr) != 0 || !bytes.Contains(preview.Stdout, []byte(`"UNINSTALL_CONSENT_REQUIRED"`)) ||
		!reflect.DeepEqual(before, snapshotNativeInspection(t, main.prefix)) {
		t.Fatalf("uninstall without --yes: exit %d stdout %s stderr %s", preview.ExitCode, preview.Stdout, preview.Stderr)
	}
	removal := run(main, nil, filepath.Join(main.prefix, "bin", "tmt"), "uninstall", "--yes", "--json")
	if removal.ExitCode != 0 || len(removal.Stderr) != 0 {
		t.Fatalf("uninstall --yes: exit %d stdout %s stderr %s", removal.ExitCode, removal.Stdout, removal.Stderr)
	}
	if _, err := os.Lstat(filepath.Join(main.prefix, "lib", "tmt")); !os.IsNotExist(err) {
		t.Fatalf("the installation after uninstall: %v", err)
	}

	// (f) Nothing under the private HOME's provider directories moved.
	if after := providerDirs(main); !reflect.DeepEqual(providersBefore, after) {
		t.Fatal("a provider directory under the private HOME was created or changed by uninstall")
	}
	t.Logf("RUST_TO_GO_HANDOFF rust %s -> go %s, five children compared, uninstall removed both", rustID, goID)
}
