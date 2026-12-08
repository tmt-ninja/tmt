package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func blockPublishedExtensionTransportForTests() {
	defaultPublishedExtensionSource = func() *release.NativeSource {
		panic("default published extension transport constructed in a CLI test")
	}
}

func TestRetiredSquadIsNotASelectableExtension(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, extension upgrade, extension rm): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.Trial {
		t.Skip("the trial refuses install and upgrade before product resolution")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("main Rust executable not configured")
	}
	world := t.TempDir()
	prefix := filepath.Join(world, "absent-prefix")
	env := []string{
		"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
		"TMT_HOME=" + filepath.Join(world, "native"), "TMT_GO_HOME=" + filepath.Join(world, "go"),
		"PATH=" + clitest.ToolPath, "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1",
	}
	for _, verb := range []string{"install", "upgrade", "rm"} {
		t.Run(verb, func(t *testing.T) {
			args := []string{"extension", verb, "squad", "--prefix", prefix, "--yes", "--json"}
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: native, Args: args, Dir: world, Env: env, Timeout: 8 * time.Second, MaxOut: 16_384,
			})
			if err != nil || result.ExitCode != 1 || len(result.Stderr) != 0 || result.Truncated ||
				!strings.Contains(string(result.Stdout), `"code":"EXTENSION_UNKNOWN"`) {
				t.Fatalf("native Squad %s = %+v (%v), stdout %s", verb, result, err, result.Stdout)
			}
			var stdout, stderr bytes.Buffer
			status := (application{}).run(t.Context(), args, &stdout, &stderr)
			if status != result.ExitCode || stderr.Len() != 0 || !bytes.Equal(stdout.Bytes(), result.Stdout) {
				t.Fatalf("Go Squad %s = %d %q %q, native %q", verb, status, &stdout, &stderr, result.Stdout)
			}
			if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
				t.Fatalf("%s accessed the absent prefix: %v", verb, err)
			}
		})
	}
}

func TestFreshLocalExtensionInstallRequiresConsentBeforeAcquisition(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension rm): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.Trial {
		t.Skip("the trial has its own unconditional installation refusal test")
	}
	world := t.TempDir()
	environment := installProviderFixture(t, world)
	environment["TMT_GO_HOME"] = environment["TMT_HOME"]
	for key, value := range environment {
		t.Setenv(key, value)
	}
	prefix := filepath.Join(world, "new-prefix")
	manifest := filepath.Join(world, "manifest.json")
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	archiveRoot := "tmt-ops-" + target
	name := archiveRoot + ".tar.gz"
	archive := filepath.Join(world, name)
	args := []string{"extension", "install", "ops", "--archive", archive, "--manifest", manifest, "--prefix", prefix, "--json"}
	app := application{}
	var stdout, stderr bytes.Buffer
	if code := app.run(t.Context(), args, &stdout, &stderr); code != 1 || stderr.Len() != 0 ||
		!strings.Contains(stdout.String(), "EXTENSION_CONSENT_REQUIRED") {
		t.Fatalf("consent refusal = %d %s %s", code, &stdout, &stderr)
	}
	if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
		t.Fatalf("refusal created prefix (%v)", err)
	}
	const version = "1.2.3"
	body, payload := privateOpsExtensionArchive(t, name, target, version, "")
	for path, content := range map[string][]byte{manifest: body, archive: payload} {
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := app.run(t.Context(), append(args, "--yes", "--channel=stable"), &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("fresh install = %d %s %s", code, &stdout, &stderr)
	}
	var report struct {
		Extension, Version, Executable string
		Installed, Changed             bool
	}
	expected, err := filepath.EvalSymlinks(prefix)
	if err != nil || json.Unmarshal(stdout.Bytes(), &report) != nil || report.Extension != "ops" ||
		report.Version != version || report.Executable != filepath.Join(expected, "bin", "tmt-ops") || !report.Installed || !report.Changed {
		t.Fatalf("install report = %s (%v)", &stdout, err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := app.run(t.Context(), append(args, "--yes"), &stdout, &stderr); code != 0 || stderr.Len() != 0 ||
		json.Unmarshal(stdout.Bytes(), &report) != nil || report.Changed || report.Version != version {
		t.Fatalf("replay should inherit stable and report unchanged: %d %s %s", code, &stdout, &stderr)
	}
	repair := append(slices.Clone(args), "--repair")
	stdout.Reset()
	stderr.Reset()
	if code := app.run(t.Context(), repair, &stdout, &stderr); code != 1 ||
		!strings.Contains(stdout.String(), "EXTENSION_CONSENT_REQUIRED") || !strings.Contains(stdout.String(), "retain the damaged release") {
		t.Fatalf("repair consent = %d %s %s", code, &stdout, &stderr)
	}
	missing := append(slices.Clone(repair), "--yes")
	missing[4] = filepath.Join(world, "missing.tar.gz")
	missing[6] = filepath.Join(world, "missing.json")
	stdout.Reset()
	stderr.Reset()
	var repairReport map[string]json.RawMessage
	if code := app.run(t.Context(), missing, &stdout, &stderr); code != 0 || stderr.Len() != 0 ||
		json.Unmarshal(stdout.Bytes(), &repairReport) != nil || string(repairReport["retainedRelease"]) != "null" ||
		string(repairReport["changed"]) != "false" || repairReport["skills"] != nil {
		t.Fatalf("verified repair = %d %s %s", code, &stdout, &stderr)
	}
	previous, err := filepath.EvalSymlinks(filepath.Join(prefix, "lib", "tmt-ops", "current"))
	if err != nil {
		t.Fatal(err)
	}
	oldBinary := filepath.Join(previous, "tmt-ops")
	if err := os.WriteFile(oldBinary, []byte("damaged fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	// Native extension_install_command.rs failure() (:199-210): an install over
	// a damaged managed release names its one exact repair, with the archive
	// placeholders of repair_argv (:170-190), and changes nothing.
	stdout.Reset()
	stderr.Reset()
	if code := app.run(t.Context(), append(slices.Clone(args), "--yes"), &stdout, &stderr); code != 1 ||
		!strings.Contains(stdout.String(), `"EXTENSION_REPAIR_REQUIRED"`) ||
		!strings.Contains(stdout.String(), "Managed ops release "+version+" failed verification: ") ||
		!strings.Contains(stdout.String(), "No files were changed. Repair this release with: ") ||
		!strings.Contains(stdout.String(), "--repair --yes --prefix ") ||
		!strings.Contains(stdout.String(), "--archive '<original-archive>' --manifest '<matching-manifest>'") ||
		strings.Contains(stdout.String(), "Inspect with:") {
		t.Fatalf("install over damage = %d %s %s", code, &stdout, &stderr)
	}
	// Removal reads the same receipt (native_install/remove.rs :91-93 through
	// Receipt::read_product) and goes through the same failure(): it names
	// the repair, not the inspection advice, and removes nothing.
	stdout.Reset()
	stderr.Reset()
	if code := app.run(t.Context(), []string{"extension", "rm", "ops", "--prefix", prefix, "--yes", "--json"}, &stdout, &stderr); code != 1 ||
		!strings.Contains(stdout.String(), `"EXTENSION_REPAIR_REQUIRED"`) ||
		!strings.Contains(stdout.String(), "Managed ops release "+version+" failed verification: ") ||
		!strings.Contains(stdout.String(), "No files were changed. Repair this release with: ") ||
		strings.Contains(stdout.String(), "Inspect with:") {
		t.Fatalf("removal over damage = %d %s %s", code, &stdout, &stderr)
	}
	if old, err := os.ReadFile(oldBinary); err != nil || string(old) != "damaged fixture" {
		t.Fatalf("refused install changed old payload %q (%v)", old, err)
	}
	// The same failure inside a whole plan's row (complete.rs rows are built
	// by super::failed over native failure()): both row mappers name the
	// repair too, and no acquisition is attempted over the damage.
	probe := app
	probe.extensionAcquire = func(context.Context, string, release.NativeChannel, string, string,
		func(release.NativeProgress), release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
		t.Fatal("a damaged release reached acquisition")
		return release.NativeReleaseEvidence{}, nil
	}
	applied, _, upgradeErr := probe.applyInstalledExtensionUpgrade(t.Context(), prefix,
		extensionUpgradePlanPending{Product: "ops", Version: version, Selected: "9.9.9"}, prefetchedExtensionUpgrade{}, false,
		&extensionProgressSender{}, nil, nil)
	for name, failure := range map[string]*extensionUpgradePlanError{
		"upgrade row": applied.Error, "offer row": new(completeProductApplyError(upgradeErr, false)),
	} {
		if upgradeErr == nil || failure == nil || failure.Code != "EXTENSION_REPAIR_REQUIRED" ||
			!strings.HasPrefix(failure.Message, "Managed ops release "+version+" failed verification: ") ||
			!strings.Contains(failure.Message, "Repair this release with: ") || strings.Contains(failure.Message, "Inspect with:") {
			t.Fatalf("%s over damage = %+v (%v)", name, failure, upgradeErr)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := app.run(t.Context(), append(repair, "--yes"), &stdout, &stderr); code != 0 || stderr.Len() != 0 ||
		json.Unmarshal(stdout.Bytes(), &repairReport) != nil || string(repairReport["changed"]) != "true" {
		t.Fatalf("damaged repair = %d %s %s", code, &stdout, &stderr)
	}
	var retained string
	if json.Unmarshal(repairReport["retainedRelease"], &retained) != nil || retained != previous {
		t.Fatalf("repair returned the wrong retained release: %s", &stdout)
	}
	if old, err := os.ReadFile(oldBinary); err != nil || string(old) != "damaged fixture" {
		t.Fatalf("repair changed old payload %q (%v)", old, err)
	}
	if _, err := os.Lstat(environment["TMT_HOME"]); !os.IsNotExist(err) {
		t.Fatalf("extension install opened Core storage (%v)", err)
	}
}

func privateOpsExtensionArchive(t *testing.T, name, target, version, requiresCLI string) (manifest, archive []byte) {
	t.Helper()
	var declaration string
	if requiresCLI != "" {
		declaration = fmt.Sprintf(`{"version":1,"uses":[],"requiresCli":%q}`, requiresCLI)
	}
	return privateExtensionArchive(t, "ops", name, target, version, declaration)
}

func privateExtensionArchive(t *testing.T, product, name, target, version, declaration string, overrides ...map[string]string) (manifest, archive []byte) {
	t.Helper()
	appName := "tmt-" + product
	binary := appName
	if product == "cli" {
		binary = "tmt"
	}
	archiveRoot := strings.TrimSuffix(name, ".tar.gz")
	var payload bytes.Buffer
	gz := gzip.NewWriter(&payload)
	tarball := tar.NewWriter(gz)
	assets := []map[string]string{}
	leaves := []string{binary, "LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"}
	if declaration != "" {
		leaves = append(leaves, "TMT-USES.json")
	}
	contents := map[string]string{}
	for _, tree := range overrides {
		maps.Copy(contents, tree)
	}
	hasSkills := false
	for _, path := range slices.Sorted(maps.Keys(contents)) {
		if !slices.Contains(leaves, path) {
			leaves = append(leaves, path)
		}
		hasSkills = hasSkills || strings.HasPrefix(path, "skills/")
	}
	if hasSkills {
		assets = append(assets, map[string]string{"path": "skills"})
	}
	for _, leaf := range leaves {
		body, mode := []byte("private extension fixture"), int64(0644)
		switch leaf {
		case binary:
			body, mode = []byte("#!/bin/sh\nexit 49\n"), 0755
		case "TMT-USES.json":
			body = []byte(declaration)
		}
		if content, exists := contents[leaf]; exists {
			body = []byte(content)
		}
		if err := tarball.WriteHeader(&tar.Header{Name: archiveRoot + "/" + leaf, Size: int64(len(body)), Mode: mode}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarball.Write(body); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(leaf, "skills/") {
			assets = append(assets, map[string]string{"path": leaf})
		}
	}
	if err := tarball.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"artifacts": map[string]any{name: map[string]any{
			"kind": "executable-zip", "name": name, "target_triples": []string{target},
			"checksums": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(payload.Bytes()))}, "assets": assets,
		}},
		"releases": []map[string]any{{"app_name": appName, "app_version": version, "artifacts": []string{name}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return body, payload.Bytes()
}

func TestFreshPublishedExtensionInstallPinsOnlyExactAndFencesTheSlot(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial has an unconditional published installation refusal test")
	}
	world := t.TempDir()
	environment := installProviderFixture(t, world)
	environment["TMT_GO_HOME"] = environment["TMT_HOME"]
	for key, value := range environment {
		t.Setenv(key, value)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	for _, tc := range []struct {
		name, version, exact, failure, minimum string
		channel                                release.NativeChannel
	}{
		{name: "latest default alpha", version: "1.2.3-alpha.4", channel: release.NativeAlpha},
		{name: "exact stable", version: "1.2.3", exact: "1.2.3", channel: release.NativeStable},
		{name: "declined", version: "1.2.3-alpha.4", channel: release.NativeAlpha, failure: "EXTENSION_CONSENT_REQUIRED"},
		{name: "bad evidence", version: "1.2.3-alpha.4", channel: release.NativeAlpha, failure: "Published extension manifest integrity does not match."},
		{name: "CLI floor", version: "1.2.3-alpha.4", channel: release.NativeAlpha, minimum: ">=999.0.0", failure: "ops requires tmt 999.0.0 or newer"},
		{name: "publisher failure", version: "1.2.3-alpha.4", channel: release.NativeAlpha, failure: "fixture acquisition failed"},
		{name: "concurrent creator", version: "1.2.3-alpha.4", channel: release.NativeAlpha, failure: "EXTENSION_INSTALLATION_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix := filepath.Join(world, tc.name, "extension-prefix")
			archiveName := "tmt-ops-" + target + ".tar.gz"
			manifest, archive := privateOpsExtensionArchive(t, archiveName, target, tc.version, tc.minimum)
			evidence := release.NativeReleaseEvidence{Version: tc.version, Channel: tc.channel, Target: target, ArchiveName: archiveName,
				ReleaseID: 42, ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
			args := []string{"extension", "install", "ops", "--prefix", prefix, "--json"}
			if tc.name != "declined" {
				args = append(args, "--yes")
			}
			if tc.exact != "" {
				args = append(args, "--to", tc.exact, "--channel", string(tc.channel))
			}
			calls := 0
			var winner string
			app := application{extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, gotTarget string,
				_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				calls++
				if product != "ops" || channel != tc.channel || exact != tc.exact || gotTarget != target {
					t.Fatalf("acquisition selection = %q %q %q %q", product, channel, exact, gotTarget)
				}
				if calls == 1 {
					if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
						t.Fatalf("prefix already exists before acquisition (%v)", err)
					}
				}
				if checks.SkipVerification != nil {
					skip, err := checks.SkipVerification(evidence)
					if err != nil || skip {
						t.Fatalf("equal version selection = %v (%v)", skip, err)
					}
				}
				switch tc.name {
				case "bad evidence":
					evidence.ManifestSHA256 = strings.Repeat("0", 64)
				case "publisher failure":
					return release.NativeReleaseEvidence{}, errors.New("fixture acquisition failed")
				case "concurrent creator":
					local := t.TempDir()
					manifestPath, archivePath := filepath.Join(local, "manifest.json"), filepath.Join(local, archiveName)
					for path, content := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
						if err := os.WriteFile(path, content, 0600); err != nil {
							t.Fatal(err)
						}
					}
					var out, diagnostic bytes.Buffer
					creator := application{}
					createArgs := append(slices.Clone(args), "--archive", archivePath, "--manifest", manifestPath)
					if code := creator.run(t.Context(), createArgs, &out, &diagnostic); code != 0 {
						t.Fatalf("concurrent fixture failed: %d %s %s", code, &out, &diagnostic)
					}
					var err error
					winner, err = os.Readlink(filepath.Join(prefix, "lib", "tmt-ops", "current"))
					if err != nil {
						t.Fatal(err)
					}
				}
				return evidence, checks.Verify(evidence, manifest, archive)
			}}
			var stdout, stderr bytes.Buffer
			code := app.run(t.Context(), args, &stdout, &stderr)
			expectedCalls := 1
			if tc.name == "declined" {
				expectedCalls = 0
			}
			if calls != expectedCalls {
				t.Fatalf("acquisition calls = %d, want %d", calls, expectedCalls)
			}
			control := filepath.Join(prefix, "lib", "tmt-ops")
			if tc.failure != "" {
				if code != 1 || !strings.Contains(stdout.String(), tc.failure) {
					t.Fatalf("published refusal = %d %s %s", code, &stdout, &stderr)
				}
				if winner == "" {
					if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
						t.Fatalf("refusal created a prefix (%v)", err)
					}
				} else {
					current, err := os.Readlink(filepath.Join(control, "current"))
					releases, readErr := os.ReadDir(filepath.Join(control, "releases"))
					if err != nil || readErr != nil || current != winner || len(releases) != 1 {
						t.Fatalf("competing install changed the winner: %q %v (%v, %v)", current, releases, err, readErr)
					}
				}
				return
			}
			var result struct {
				Changed, Installed bool
				Version            string
			}
			if code != 0 || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &result) != nil ||
				!result.Changed || !result.Installed || result.Version != tc.version {
				t.Fatalf("published install = %d %s %s", code, &stdout, &stderr)
			}
			receipt, err := os.ReadFile(filepath.Join(control, "current", "receipt.json"))
			var installed struct {
				Pinned           *string `json:"pinned_version"`
				Version, Channel string
				Source           struct {
					Kind, Repository string
					ReleaseID        uint64 `json:"release_id"`
					ManifestSHA      string `json:"manifest_sha256"`
				}
			}
			if err != nil || json.Unmarshal(receipt, &installed) != nil || installed.Version != tc.version ||
				installed.Channel != string(tc.channel) || installed.Source.Kind != "github-release" ||
				installed.Source.Repository != "tmt-ninja/tmt" || installed.Source.ReleaseID != evidence.ReleaseID ||
				installed.Source.ManifestSHA != evidence.ManifestSHA256 ||
				(tc.exact == "" && installed.Pinned != nil) || (tc.exact != "" && (installed.Pinned == nil || *installed.Pinned != tc.exact)) {
				t.Fatalf("published receipt did not preserve pin and provenance: %s (%v)", receipt, err)
			}
			stdout.Reset()
			stderr.Reset()
			if code := app.run(t.Context(), args, &stdout, &stderr); code != 0 || calls != 2 ||
				json.Unmarshal(stdout.Bytes(), &result) != nil || result.Changed || result.Version != tc.version {
				t.Fatalf("exact replay = %d %s %s, %d calls", code, &stdout, &stderr, calls)
			}
			if tc.exact != "" {
				checkPinnedPublishedExtension(t, app, prefix, control, receipt, tc.exact)
				if calls != 2 {
					t.Fatalf("pinned or refused intent reached acquisition: %d calls", calls)
				}
			}
		})
	}
}

func checkPinnedPublishedExtension(t *testing.T, app application, prefix, control string, receipt []byte, version string) {
	t.Helper()
	current := filepath.Join(control, "current")
	command := filepath.Join(prefix, "bin", "tmt-ops")
	beforeCurrent, err := os.Lstat(current)
	if err != nil {
		t.Fatal(err)
	}
	beforeCommand, err := os.Lstat(command)
	if err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(current, "receipt.json")
	beforeReceipt, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(control, "install.lock")
	if err := os.Rename(lock, filepath.Join(t.TempDir(), "held-install.lock")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		action    string
		flags     []string
		errorText string
	}{
		{action: "install"},
		{action: "upgrade"},
		{action: "upgrade", flags: []string{"--channel=alpha"}, errorText: "The installation is pinned"},
		{action: "install", flags: []string{"--channel=alpha"}, errorText: "The installation is pinned"},
		{action: "upgrade", flags: []string{"--to=1.2.2"}, errorText: "Native installation does not permit a version downgrade."},
		{action: "upgrade", flags: []string{"--to=1.2.3", "--unpin"}, errorText: "error: the argument '--to <to>' cannot be used with '--unpin'"},
	} {
		args := append([]string{"extension", tc.action, "ops", "--prefix", prefix, "--yes", "--json"}, tc.flags...)
		var stdout, stderr bytes.Buffer
		code := app.run(t.Context(), args, &stdout, &stderr)
		if tc.errorText != "" {
			if code != 1 || !strings.Contains(stdout.String(), tc.errorText) {
				t.Fatalf("%v = %d %s %s", args, code, &stdout, &stderr)
			}
			continue
		}
		var report struct {
			Installed, Changed, SkippedPinned bool
			Version                           string
		}
		if code != 0 || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &report) != nil ||
			!report.Installed || report.Changed || report.Version != version || report.SkippedPinned != (tc.action == "upgrade") {
			t.Fatalf("%v returned unexpected report: %d %s %s", args, code, &stdout, &stderr)
		}
	}
	for path, before := range map[string]os.FileInfo{current: beforeCurrent, command: beforeCommand} {
		if live, err := os.Lstat(path); err != nil || !os.SameFile(live, before) {
			t.Fatalf("pinned selection changed %s (%v)", path, err)
		}
	}
	if live, err := os.Stat(receiptPath); err != nil || !os.SameFile(live, beforeReceipt) || !live.ModTime().Equal(beforeReceipt.ModTime()) {
		t.Fatalf("pinned selection rewrote receipt (%v)", err)
	}
	if body, err := os.ReadFile(receiptPath); err != nil || !bytes.Equal(body, receipt) {
		t.Fatalf("pinned selection changed receipt bytes (%v)", err)
	}
	if _, err := os.Lstat(lock); !os.IsNotExist(err) {
		t.Fatalf("read-only selection opened or recreated the lock (%v)", err)
	}
	if releases, err := os.ReadDir(filepath.Join(control, "releases")); err != nil || len(releases) != 1 {
		t.Fatalf("pinned selection staged a release: %v (%v)", releases, err)
	}
	assertInvalid := func() {
		t.Helper()
		var stdout, stderr bytes.Buffer
		args := []string{"extension", "upgrade", "ops", "--prefix", prefix, "--yes", "--json"}
		if code := app.run(t.Context(), args, &stdout, &stderr); code != 1 ||
			!strings.Contains(stdout.String(), "EXTENSION_INSTALLATION_INVALID") {
			t.Fatalf("unverified current release was accepted: %d %s %s", code, &stdout, &stderr)
		}
	}
	held := filepath.Join(t.TempDir(), "held-command")
	if err := os.Rename(command, held); err != nil {
		t.Fatal(err)
	}
	assertInvalid()
	if err := os.Rename(held, command); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receiptPath, []byte("private invalid receipt"), 0600); err != nil {
		t.Fatal(err)
	}
	assertInvalid()

}

func TestPublishedExtensionUpgradeActivationAndLaggingPointer(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.Trial {
		t.Skip("the trial has an unconditional published installation refusal test")
	}
	const installed = "1.2.3-alpha.4"
	prefix := filepath.Join(t.TempDir(), "prefix")
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	archiveName := "tmt-ops-" + target + ".tar.gz"
	control := filepath.Join(prefix, "lib", "tmt-ops")
	releases := filepath.Join(control, "releases")
	pointer := filepath.Join(control, "current")
	command := filepath.Join(prefix, "bin", "tmt-ops")
	var candidate, requirement string
	var releaseID uint64
	var afterDownload func()
	var verified, skipped bool
	app := application{extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, requestedTarget string,
		_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
		if product != "ops" || channel != release.NativeAlpha || requestedTarget != target || exact != "" && exact != candidate {
			t.Fatalf("unexpected acquisition = %s %s %s %s", product, channel, exact, requestedTarget)
		}
		manifest, archive := privateOpsExtensionArchive(t, archiveName, target, candidate, requirement)
		if candidate == "1.2.3-alpha.3" {
			archive = []byte("authenticated but not a valid archive")
		}
		evidence := release.NativeReleaseEvidence{Version: candidate, Channel: channel, Target: target, ArchiveName: archiveName,
			ReleaseID: releaseID, ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
		if afterDownload != nil {
			afterDownload()
		}
		if checks.SkipVerification != nil {
			var err error
			skipped, err = checks.SkipVerification(evidence)
			if skipped || err != nil {
				return evidence, err
			}
		}
		verified = true
		return evidence, checks.Verify(evidence, manifest, archive)
	}}
	run := func(action, version string, flags ...string) (int, string) {
		t.Helper()
		candidate = version
		releaseID++
		verified, skipped = false, false
		var stdout, stderr bytes.Buffer
		args := append([]string{"extension", action, "ops", "--prefix", prefix, "--yes", "--json"}, flags...)
		code := app.run(t.Context(), args, &stdout, &stderr)
		if stderr.Len() != 0 {
			t.Fatalf("unexpected diagnostic for %v: %s", args, &stderr)
		}
		return code, stdout.String()
	}
	check := func(action, version, reported string, changed bool, flags ...string) {
		t.Helper()
		code, body := run(action, version, flags...)
		var report struct {
			Installed, Changed, SkippedPinned bool
			Version                           string
		}
		if code != 0 || json.Unmarshal([]byte(body), &report) != nil || !report.Installed ||
			report.Changed != changed || report.Version != reported || report.SkippedPinned {
			t.Fatalf("%s %s %v = %d %s", action, version, flags, code, body)
		}
	}
	active := func() string {
		t.Helper()
		relative, err := os.Readlink(pointer)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(control, relative, "receipt.json")
	}
	read := func(path string) []byte {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	checkReceipt := func(version string, wantPin bool, id uint64) string {
		t.Helper()
		path := active()
		var result struct {
			Version, Channel string
			Pin              *string `json:"pinned_version"`
			Source           struct {
				Kind      string
				ReleaseID uint64 `json:"release_id"`
			}
		}
		body := read(path)
		if json.Unmarshal(body, &result) != nil || result.Version != version || result.Channel != "alpha" ||
			result.Source.Kind != "github-release" || result.Source.ReleaseID != id ||
			(result.Pin != nil) != wantPin || wantPin && *result.Pin != version {
			t.Fatalf("unexpected active receipt: %s", body)
		}
		return path
	}
	check("install", installed, installed, true)
	original := checkReceipt(installed, false, releaseID)
	originalBytes := read(original)
	commandInfo, err := os.Lstat(command)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(control, "install.lock")
	if err := os.Rename(lock, filepath.Join(t.TempDir(), "held-install.lock")); err != nil {
		t.Fatal(err)
	}
	// A create-and-remove staging attempt also changes this directory's time.
	stamp := time.Unix(1_000, 0)
	if err := os.Chtimes(releases, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	check("upgrade", "1.2.3-alpha.3", installed, false)
	releaseDir, err := os.Stat(releases)
	if err != nil || !releaseDir.ModTime().Equal(stamp) || verified || !skipped || active() != original ||
		!bytes.Equal(read(original), originalBytes) {
		t.Fatalf("lagging pointer verified or staged an update: verified=%v skipped=%v (%v)", verified, skipped, err)
	}
	if _, err := os.Lstat(lock); !os.IsNotExist(err) {
		t.Fatalf("lagging pointer created a lock (%v)", err)
	}
	code, body := run("upgrade", "1.2.3-alpha.3", "--unpin")
	if code != 1 || !strings.Contains(body, "does not permit a version downgrade") || verified || skipped {
		t.Fatalf("explicit unpin bypassed downgrade policy: %d %s", code, body)
	}
	check("upgrade", installed, installed, false)
	if !verified || checkReceipt(installed, false, 1) != original || !bytes.Equal(read(original), originalBytes) {
		t.Fatal("equal unchanged update rewrote original provenance")
	}
	requirement = ">=0.0.0-0"
	code, body = run("upgrade", installed, "--to="+installed)
	if code != 1 || !verified || !strings.Contains(body, "equal-version artifact integrity does not match") || active() != original {
		t.Fatalf("different equal-version bytes accepted: %d %s", code, body)
	}
	requirement = ""
	check("upgrade", installed, installed, true, "--to="+installed)
	pinned := checkReceipt(installed, true, releaseID)
	pinnedBytes := read(pinned)
	if !bytes.Equal(read(original), originalBytes) {
		t.Fatal("pinning changed the exact predecessor")
	}
	check("upgrade", installed, installed, true, "--unpin")
	clear := checkReceipt(installed, false, releaseID)
	clearBytes := read(clear)
	if !bytes.Equal(read(pinned), pinnedBytes) {
		t.Fatal("unpinning changed the exact predecessor")
	}
	if _, err := os.Lstat(filepath.Dir(original)); !os.IsNotExist(err) {
		t.Fatalf("unpinning retained the superseded original: %v", err)
	}
	const next = "1.2.4-alpha.1"
	check("install", next, next, true)
	winner := checkReceipt(next, false, releaseID)
	if _, err := os.Lstat(filepath.Dir(pinned)); !os.IsNotExist(err) {
		t.Fatalf("replacement retained the superseded pinned generation: %v", err)
	}

	// Change valid receipt bytes without changing the active UUID or link.
	afterDownload = func() {
		if err := os.WriteFile(winner, append(read(winner), '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}
	code, body = run("upgrade", "1.2.5-alpha.1")
	if code != 1 || !verified || !strings.Contains(body, "changed") || active() != winner {
		t.Fatalf("changed receipt admitted: %d %s", code, body)
	}

	// Replacing the command link with the same target during acquisition
	// still invalidates the snapshot. Hold the old link to prevent inode reuse.
	held := filepath.Join(t.TempDir(), "held-command")
	afterDownload = func() {
		relative, err := os.Readlink(command)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(command, held); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(relative, command); err != nil {
			t.Fatal(err)
		}
	}
	code, body = run("upgrade", "1.2.5-alpha.1")
	if code != 1 || !verified || !strings.Contains(body, "changed") || active() != winner {
		t.Fatalf("changed command link admitted: %d %s", code, body)
	}
	entries, err := os.ReadDir(releases)
	if err != nil || len(entries) != 2 || !bytes.Equal(read(clear), clearBytes) {
		t.Fatalf("exact predecessor changed or a refused update staged: %v (%v)", entries, err)
	}
	if live, err := os.Lstat(held); err != nil || !os.SameFile(live, commandInfo) {
		t.Fatalf("a successful replacement changed the command link (%v)", err)
	}
}

func TestPublishedExtensionRepairRequiresExactRecordedSource(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial has an unconditional published repair refusal test")
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	const version = "1.2.3-alpha.4"
	name := "tmt-ops-" + target + ".tar.gz"
	for _, tc := range []struct {
		name, refusal   string
		calls, verifies int
	}{
		{name: "healthy"},
		{name: "no consent", refusal: "EXTENSION_CONSENT_REQUIRED"},
		{name: "exact repair", calls: 1, verifies: 1},
		{name: "local source", refusal: "requires the original archive and matching manifest"},
		{name: "PR source", refusal: "Invalid native PR provenance"},
		{name: "wrong release ID", refusal: "original release provenance does not match", calls: 1},
		{name: "wrong manifest", refusal: "original release provenance does not match", calls: 1},
		{name: "bad archive", refusal: "checksum mismatch", calls: 1, verifies: 1},
		{name: "wrong recorded artifact", refusal: "original release artifact does not match", calls: 1, verifies: 1},
		{name: "CLI floor", refusal: "ops requires tmt 999.0.0 or newer", calls: 1, verifies: 1},
		{name: "receipt drift", refusal: "installed release or receipt changed", calls: 1, verifies: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix := filepath.Join(t.TempDir(), "prefix")
			control := filepath.Join(prefix, "lib", "tmt-ops")
			pointer := filepath.Join(control, "current")
			releases := filepath.Join(control, "releases")
			requirement := ""
			if tc.name == "CLI floor" {
				requirement = ">=999.0.0"
			}
			manifest, archive := privateOpsExtensionArchive(t, name, target, version, requirement)
			evidence := release.NativeReleaseEvidence{
				Channel: release.NativeAlpha, Version: version, Target: target, ArchiveName: name, ReleaseID: 42,
				ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest)),
			}
			calls, verifies := 0, 0
			var mutate func()
			source := func(_ context.Context, product string, channel release.NativeChannel, exact, gotTarget string,
				_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				calls++
				if product != "ops" || channel != release.NativeAlpha || exact != version || gotTarget != target {
					t.Fatalf("repair requested %s %s %s %s", product, channel, exact, gotTarget)
				}
				if mutate != nil {
					mutate()
				}
				if checks.SkipVerification != nil {
					skip, err := checks.SkipVerification(evidence)
					if skip {
						t.Fatal("repair skipped strict verification")
					}
					if err != nil {
						return release.NativeReleaseEvidence{}, err
					}
				}
				verifies++
				return evidence, checks.Verify(evidence, manifest, archive)
			}
			if _, err := install.InstallPublishedExtension(t.Context(), "ops", prefix, new(string(version)), release.NativeAlpha, "1000.0.0", source, nil); err != nil {
				t.Fatal(err)
			}
			calls, verifies = 0, 0
			relative, err := os.Readlink(pointer)
			if err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(control, relative)
			receiptPath := filepath.Join(old, "receipt.json")
			payload := filepath.Join(old, "tmt-ops")
			read := func(path string) []byte {
				t.Helper()
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return body
			}
			originalPayload := read(payload)
			receipt := read(receiptPath)
			if tc.name != "healthy" {
				if err := os.WriteFile(payload, []byte("damaged private payload"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "local source", "PR source", "wrong recorded artifact":
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(receipt, &fields); err != nil {
					t.Fatal(err)
				}
				switch tc.name {
				case "local source":
					fields["source"] = json.RawMessage(`"local-archive"`)
				case "PR source":
					fields["source"] = json.RawMessage(`{"kind":"github-actions"}`)
				case "wrong recorded artifact":
					fields["archive_sha256"] = json.RawMessage(fmt.Sprintf("%q", strings.Repeat("a", 64)))
				}
				receipt, err = json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(receiptPath, receipt, 0600); err != nil {
					t.Fatal(err)
				}
			case "wrong release ID":
				evidence.ReleaseID++
			case "wrong manifest":
				evidence.ManifestSHA256 = strings.Repeat("a", 64)
				archive = []byte("strict verification must not reach these bytes")
			case "bad archive":
				archive = []byte("damaged archive")
			case "receipt drift":
				mutate = func() {
					receipt = append(receipt, '\n')
					if err := os.WriteFile(receiptPath, receipt, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			// With an old mtime, even a stage created and removed is visible.
			stamp := time.Unix(1_000, 0)
			if err := os.Chtimes(releases, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			args := []string{"extension", "install", "ops", "--repair", "--prefix", prefix, "--json"}
			if tc.name != "no consent" {
				args = append(args, "--yes")
			}
			app := application{extensionAcquire: source}
			var stdout, stderr bytes.Buffer
			code := app.run(t.Context(), args, &stdout, &stderr)
			if calls != tc.calls || verifies != tc.verifies {
				t.Fatalf("acquisitions=%d verifications=%d, want %d / %d: %s", calls, verifies, tc.calls, tc.verifies, &stdout)
			}
			if tc.refusal != "" {
				if code != 1 || !strings.Contains(stdout.String(), tc.refusal) {
					t.Fatalf("repair refusal = %d %s %s", code, &stdout, &stderr)
				}
			} else {
				var report struct {
					Changed, Installed bool
					Version            string
					RetainedRelease    *string
				}
				if code != 0 || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &report) != nil || !report.Installed ||
					report.Version != version || report.Changed != (tc.name == "exact repair") ||
					(report.RetainedRelease != nil) != report.Changed {
					t.Fatalf("repair = %d %s %s", code, &stdout, &stderr)
				}
				if report.Changed {
					canonicalOld, err := filepath.EvalSymlinks(old)
					if err != nil || *report.RetainedRelease != canonicalOld {
						t.Fatalf("retained=%q, want %q (%v)", *report.RetainedRelease, canonicalOld, err)
					}
				}
			}
			live, err := os.Readlink(pointer)
			if err != nil || (live != relative) != (tc.name == "exact repair") {
				t.Fatalf("current = %q, was %q (%v)", live, relative, err)
			}
			if !bytes.Equal(read(receiptPath), receipt) {
				t.Fatal("repair rewrote the old receipt")
			}
			if tc.name != "healthy" && string(read(payload)) != "damaged private payload" {
				t.Fatal("repair changed the retained damaged bytes")
			}
			if tc.name != "exact repair" {
				info, err := os.Stat(releases)
				if err != nil || !info.ModTime().Equal(stamp) {
					t.Fatalf("repair staged a release (%v)", err)
				}
				return
			}
			var oldFields, newFields map[string]json.RawMessage
			if json.Unmarshal(receipt, &oldFields) != nil ||
				json.Unmarshal(read(filepath.Join(control, live, "receipt.json")), &newFields) != nil {
				t.Fatal("could not decode retained or replacement receipt")
			}
			for _, key := range []string{"version", "channel", "pinned_version", "source", "archive_sha256"} {
				if !bytes.Equal(oldFields[key], newFields[key]) {
					t.Fatalf("replacement changed %s: %s -> %s", key, oldFields[key], newFields[key])
				}
			}
			var oldDigests, newDigests map[string]string
			if json.Unmarshal(oldFields["file_sha256"], &oldDigests) != nil ||
				json.Unmarshal(newFields["file_sha256"], &newDigests) != nil || len(oldDigests) == 0 || !maps.Equal(oldDigests, newDigests) {
				t.Fatal("replacement changed the recorded file digests")
			}
			if !bytes.Equal(read(filepath.Join(control, live, "tmt-ops")), originalPayload) {
				t.Fatal("replacement payload differs from original publication")
			}
		})
	}
}

func TestExtensionAffectsNamesOnlyCurrentlyWorkingFeatures(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension upgrade, extension rm): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.Trial {
		t.Skip("trial refuses extension publication")
	}
	world := t.TempDir()
	prefix := filepath.Join(world, "prefix")
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	publishFixture := func(product, version, declaration string) {
		t.Helper()
		inputs := t.TempDir()
		name := "tmt-" + product + "-" + target + ".tar.gz"
		manifest, archive := privateExtensionArchive(t, product, name, target, version, declaration)
		manifestPath, archivePath := filepath.Join(inputs, "manifest.json"), filepath.Join(inputs, name)
		for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
			if err := os.WriteFile(path, body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := install.InstallLocalExtension(t.Context(), product, prefix, archivePath, manifestPath, release.NativeAlpha, Version, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Native uses_tests::removal_and_exact_versions_name_only_features_that_stop_working,
	// extended to pin product/declaration order and ignore an already unavailable use.
	publishFixture("colab", "0.1.0-alpha.2", `{"version":1,"uses":[
		{"feature":"browser-access","label":"Browser access","extension":"remote","requires":">=0.1.0-alpha.1"}
	]}`)
	if got := extensionAffects(prefix, "remote", ""); len(got) != 0 {
		t.Fatalf("missing Remote affects = %+v", got)
	}
	publishFixture("remote", "0.1.0-alpha.2", "")
	want := []install.ExtensionAffectedUse{{Extension: "colab", Feature: "browser-access", Label: "Browser access"}}
	for _, tc := range []struct {
		target, replacement string
		want                []install.ExtensionAffectedUse
	}{
		{"remote", "", want},
		{"remote", "0.1.0-alpha.0", want},
		{"remote", "0.1.0-alpha.1", nil},
		{"remote", "0.1.0", nil},
		{"remote", "bad-version", nil},
		{"ops", "", nil},
	} {
		if got := extensionAffects(prefix, tc.target, tc.replacement); !slices.Equal(got, tc.want) {
			t.Fatalf("affects %q %q = %+v, want %+v", tc.target, tc.replacement, got, tc.want)
		}
	}
	publishFixture("ops", "0.1.0-alpha.2", `{"version":1,"uses":[
		{"feature":"second-by-name","label":"First declaration","extension":"remote","requires":">=0.1.0-alpha.1"},
		{"feature":"first-by-name","label":"Second declaration","extension":"remote","requires":">=0.1.0-alpha.1"},
		{"feature":"unavailable","label":"Unavailable","extension":"remote","requires":">=0.1.0-alpha.3"}
	]}`)
	ordered := append([]install.ExtensionAffectedUse{
		{Extension: "ops", Feature: "second-by-name", Label: "First declaration"},
		{Extension: "ops", Feature: "first-by-name", Label: "Second declaration"},
	}, want...)
	if got := extensionAffects(prefix, "remote", ""); !slices.Equal(got, ordered) {
		t.Fatalf("ordered affects = %+v, want %+v", got, ordered)
	}
	pointer := filepath.Join(prefix, "lib", "tmt-remote", "current")
	before, err := os.Lstat(pointer)
	if err != nil {
		t.Fatal(err)
	}
	app := application{}
	var stdout, stderr bytes.Buffer
	args := []string{"extension", "upgrade", "remote", "--prefix", prefix, "--to=0.1.0-alpha.0", "--json"}
	code := app.run(t.Context(), args, &stdout, &stderr)
	wantWarning := "Update the remote extension. This stops ops's First declaration, ops's Second declaration, colab's Browser access from working"
	if code != 1 || !strings.Contains(stdout.String(), "EXTENSION_CONSENT_REQUIRED") ||
		!strings.Contains(stdout.String(), wantWarning) || stderr.Len() != 0 {
		t.Fatalf("exact upgrade consent = %d %s %s", code, &stdout, &stderr)
	}
	if live, err := os.Lstat(pointer); err != nil || !os.SameFile(before, live) {
		t.Fatalf("impact preview changed the activation (%v)", err)
	}

	t.Run("native removal projection", func(t *testing.T) {
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if native == "" {
			t.Skip("no explicit native tmt parity executable")
		}
		out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: native, Dir: world, Timeout: 8 * time.Second, MaxOut: 32 << 10,
			Args: []string{"extension", "rm", "remote", "--prefix", prefix, "--yes", "--json"},
			Env: []string{"HOME=" + filepath.Join(world, "home"), "TMT_HOME=" + filepath.Join(world, "core"),
				"TMT_GO_HOME=" + filepath.Join(world, "go"), "TMUX_TMPDIR=" + filepath.Join(world, "tmux")},
		})
		var report struct {
			Affects []install.ExtensionAffectedUse
		}
		if err != nil || out.ExitCode != 0 || json.Unmarshal(out.Stdout, &report) != nil || !slices.Equal(report.Affects, ordered) {
			t.Fatalf("native removal affects = %d %s %s (%v)", out.ExitCode, out.Stdout, out.Stderr, err)
		}
		if got := extensionAffects(prefix, "remote", ""); len(got) != 0 {
			t.Fatalf("removed Remote affects = %+v", got)
		}
	})
}

func TestExtensionRemoveConsentAndOwnedSkills(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension rm): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	if flavor.Trial {
		t.Skip("trial removal refusal is covered separately")
	}
	for _, tc := range []struct {
		name, failure string
		native        bool
	}{
		{name: "go"},
		{name: "native", native: true},
		{name: "skill writer failed", failure: "EXTENSION_SKILLS_FAILED"},
		{name: "foreign command", failure: "EXTENSION_UNINSTALL_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			native := os.Getenv("TMT_GO_PARITY_NATIVE")
			if tc.native && native == "" {
				t.Skip("no explicit native tmt parity executable")
			}
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			prefix, global := filepath.Join(world, "prefix"), filepath.Join(world, "state")
			env := installProviderFixture(t, world)
			env["PATH"] = world
			env["TMT_HOME"] = filepath.Join(world, "native-state")
			env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
			if tc.native {
				env["TMT_HOME"] = global
			} else {
				env[flavor.EnvHome] = global
			}
			for key, value := range env {
				t.Setenv(key, value)
			}
			target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
			if !ok {
				t.Fatal("unsupported fixture target")
			}
			name := "tmt-ops-" + target + ".tar.gz"
			manifest, archive := privateOpsExtensionArchive(t, name, target, "1.2.3-alpha.4", "")
			manifestPath, archivePath := filepath.Join(world, "manifest.json"), filepath.Join(world, name)
			for path, data := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := install.InstallLocalExtension(t.Context(), "ops", prefix, archivePath, manifestPath, release.NativeAlpha, Version, nil); err != nil {
				t.Fatal(err)
			}
			run := func(command string, yes bool) (int, []byte) {
				t.Helper()
				args := []string{"extension", command, "ops", "--prefix", prefix, "--json"}
				if yes {
					args = append(args, "--yes")
				}
				if tc.native {
					var processEnv []string
					for key, value := range env {
						processEnv = append(processEnv, key+"="+value)
					}
					out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
						Path: native, Dir: world, Args: args, Env: processEnv, Timeout: 8 * time.Second, MaxOut: 32 << 10,
					})
					if err != nil {
						t.Fatal(err)
					}
					return out.ExitCode, out.Stdout
				}
				var out, stderr bytes.Buffer
				app := application{}
				status := app.run(t.Context(), args, &out, &stderr)
				if stderr.Len() != 0 {
					t.Fatalf("unexpected stderr: %s", &stderr)
				}
				return status, out.Bytes()
			}
			if !tc.native {
				code, body := run("rm", false)
				if code != 1 || !bytes.Contains(body, []byte("EXTENSION_CONSENT_REQUIRED")) {
					t.Fatalf("noninteractive removal = %d %s", code, body)
				}
				if _, err := os.Lstat(global); !os.IsNotExist(err) {
					t.Fatalf("no-consent removal touched the global root (%v)", err)
				}
			}
			owned := func(owner string, names ...string) map[string]string {
				t.Helper()
				var input []install.OwnedSkill
				for _, name := range names {
					input = append(input, install.OwnedSkill{Name: name, Files: []install.SkillFile{{Path: "SKILL.md", Content: "private " + name}}})
				}
				result, err := install.InstallOwnedSkills(home.Root{Dir: global}, owner, input, false)
				if err != nil || len(result) != len(names) {
					t.Fatalf("fixture skills = %+v (%v)", result, err)
				}
				targets := make(map[string]string)
				for _, item := range result {
					targets[item.Name] = item.Target
				}
				return targets
			}
			targets := owned("ops", "ops-exact", "ops-edited", "ops-foreign")
			other := owned("colab", "colab-private")["colab-private"]
			for _, file := range []string{"extension-hooks.json", "private-extension-data"} {
				if err := os.WriteFile(filepath.Join(global, file), []byte(file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			owners, err := skills.ReadOwners(global)
			if err != nil {
				t.Fatal(err)
			}
			record := owners["ops-exact"]
			record.Targets = append(record.Targets, record.Targets...)
			owners["ops-exact"] = record
			wantPaths := []string{targets["ops-edited"], targets["ops-exact"], targets["ops-foreign"]}
			slices.Sort(wantPaths)
			wantWarning := " and its agent skills ops-edited, ops-exact, ops-foreign from " + strings.Join(wantPaths, ", ")
			if warning := extensionOwnedSkillsWarning(owners, "ops"); warning != wantWarning {
				t.Fatalf("owned preview = %q, want %q", warning, wantWarning)
			}

			editedFile := filepath.Join(targets["ops-edited"], "SKILL.md")
			if err := os.WriteFile(editedFile, []byte("locally edited"), 0600); err != nil {
				t.Fatal(err)
			}
			foreign := targets["ops-foreign"]
			if err := os.Remove(foreign); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(foreign, []byte("foreign"), 0600); err != nil {
				t.Fatal(err)
			}
			command := filepath.Join(prefix, "bin", "tmt-ops")
			control := filepath.Join(prefix, "lib", "tmt-ops")
			current := filepath.Join(control, "current")
			releaseLink, err := os.Readlink(current)
			if err != nil {
				t.Fatal(err)
			}
			retained := filepath.Join(control, releaseLink)
			beforeRelease := snapshotInstallFixture(t, retained)
			if tc.failure == "EXTENSION_SKILLS_FAILED" {
				lock := filepath.Join(global, "skill-install.lock")
				if err := os.Rename(lock, lock+".held"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(lock, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.failure == "EXTENSION_UNINSTALL_FAILED" {
				if err := os.Remove(command); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(command, []byte("foreign command"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			code, body := run("rm", true)
			if tc.failure != "" {
				if code != 1 || !bytes.Contains(body, []byte(tc.failure)) {
					t.Fatalf("removal failure = %d %s", code, body)
				}
				if tc.failure == "EXTENSION_SKILLS_FAILED" {
					if !bytes.Contains(body, []byte("Removed the ops extension's commands, but not all of its agent skills:")) {
						t.Fatalf("missing partial failure context: %s", body)
					}
					if _, err := os.Lstat(current); !os.IsNotExist(err) {
						t.Fatalf("partial failure did not deactivate (%v)", err)
					}
				} else if live, err := os.Readlink(current); err != nil || live != releaseLink {
					t.Fatalf("failed command removal changed activation (%v)", err)
				}
				if _, err := os.Readlink(targets["ops-exact"]); err != nil {
					t.Fatalf("first failure changed a skill (%v)", err)
				}
				return
			}
			var report struct {
				Extension                       string
				Installed, Changed              *bool
				Kept, SkillsRemoved, SkillsKept []string
			}
			if code != 0 || json.Unmarshal(body, &report) != nil || report.Extension != "ops" ||
				report.Installed == nil || *report.Installed || report.Changed == nil || !*report.Changed ||
				!slices.Equal(report.Kept, []string{"releases", "hookConsent"}) ||
				!slices.Equal(report.SkillsRemoved, []string{targets["ops-exact"]}) ||
				!slices.Equal(report.SkillsKept, []string{targets["ops-edited"], foreign}) {
				t.Fatalf("removal = %d %s, targets %+v", code, body, targets)
			}
			for _, path := range []string{command, current, targets["ops-exact"]} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("entry still present %s (%v)", path, err)
				}
			}
			for path, want := range map[string]string{editedFile: "locally edited", foreign: "foreign", filepath.Join(other, "SKILL.md"): "private colab-private"} {
				if body, err := os.ReadFile(path); err != nil || string(body) != want {
					t.Fatalf("retained target %s = %q (%v)", path, body, err)
				}
			}
			for _, file := range []string{"extension-hooks.json", "private-extension-data"} {
				if body, err := os.ReadFile(filepath.Join(global, file)); err != nil || string(body) != file {
					t.Fatalf("removal changed %s (%v)", file, err)
				}
			}
			owners, err = skills.ReadOwners(global)
			if err != nil || len(owners) != 1 || owners["colab-private"].Owner != "colab" {
				t.Fatalf("retained owners = %+v (%v)", owners, err)
			}
			if !maps.Equal(beforeRelease, snapshotInstallFixture(t, retained)) {
				t.Fatal("remove changed the retained release")
			}
			report.Changed = nil
			code, body = run("uninstall", true)
			if code != 0 || json.Unmarshal(body, &report) != nil || report.Changed == nil || *report.Changed ||
				report.SkillsRemoved == nil || len(report.SkillsRemoved) != 0 || report.SkillsKept == nil || len(report.SkillsKept) != 0 {
				t.Fatalf("removal replay = %d %s", code, body)
			}
		})
	}
}

type installFixtureEntry struct {
	mode fs.FileMode
	body string
}

func snapshotInstallFixture(t *testing.T, world string) map[string]installFixtureEntry {
	t.Helper()
	entries := make(map[string]installFixtureEntry)
	err := filepath.WalkDir(world, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		snapshot := installFixtureEntry{mode: info.Mode()}
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			snapshot.body, err = os.Readlink(path)
		case info.Mode().IsRegular():
			var body []byte
			body, err = os.ReadFile(path)
			snapshot.body = string(body)
		}
		entries[path] = snapshot
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestExtensionExplicitSkillsUsesOwnedPublisher(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension install --skills): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	if flavor.Trial {
		t.Skip("trial extension installation is covered separately")
	}
	for _, test := range []string{"exact", "no consent", "split roots", "unmanaged directory", "unmanaged link"} {
		t.Run(test, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			env["TMT_HOME"] = filepath.Join(world, "native-state")
			env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
			global := filepath.Join(env["HOME"], "state")
			if test == "split roots" {
				global = filepath.Join(world, "outside-state")
			}
			env[flavor.EnvHome] = global
			for key, value := range env {
				t.Setenv(key, value)
			}
			prefix := filepath.Join(world, "fresh-prefix")
			target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
			if !ok {
				t.Fatal("unsupported archive target")
			}
			name := "tmt-ops-" + target + ".tar.gz"
			manifest, archive := privateExtensionArchive(t, "ops", name, target, "1.2.3-alpha.4", "",
				map[string]string{"skills/ops-test/SKILL.md": "private bundled skill\n"})
			manifestPath, archivePath := filepath.Join(world, "manifest.json"), filepath.Join(world, name)
			for path, bytes := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
				if err := os.WriteFile(path, bytes, 0600); err != nil {
					t.Fatal(err)
				}
			}
			seedPrevious := func(t *testing.T, world, target string) {
				t.Helper()
				if test != "unmanaged directory" && test != "unmanaged link" {
					return
				}
				external := filepath.Join(world, "external")
				if err := os.Mkdir(external, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(external, "outside.txt"), []byte("private external bytes"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					t.Fatal(err)
				}
				link := target
				if test == "unmanaged directory" {
					if err := os.Mkdir(target, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(target, "retired.txt"), []byte("previous directory"), 0600); err != nil {
						t.Fatal(err)
					}
					link = filepath.Join(target, "nested")
				}
				if err := os.Symlink(external, link); err != nil {
					t.Fatal(err)
				}
			}
			checkPublished := func(t *testing.T, world, global, target string) {
				t.Helper()
				owners, err := skills.ReadOwners(global)
				record := owners["ops-test"]
				if err != nil || record.Owner != "ops" || !slices.Equal(record.Targets, []string{target}) {
					t.Fatalf("owned publication = %+v (%v)", owners, err)
				}
				source := filepath.Join(global, "skill-assets", "owners", "ops", record.Digest, "ops-test")
				if link, err := os.Readlink(target); err != nil || link != source {
					t.Fatalf("published skill points to %q, expected %q (%v)", link, source, err)
				}
				if data, err := os.ReadFile(filepath.Join(target, "SKILL.md")); err != nil || string(data) != "private bundled skill\n" {
					t.Fatalf("published wrong verified bytes %q (%v)", data, err)
				}
				if test == "unmanaged directory" {
					for _, leaf := range []string{"retired.txt", "nested"} {
						if _, err := os.Lstat(filepath.Join(target, leaf)); !os.IsNotExist(err) {
							t.Fatalf("prior directory entry survived publication: %s (%v)", leaf, err)
						}
					}
				}
				if test == "unmanaged directory" || test == "unmanaged link" {
					path := filepath.Join(world, "external", "outside.txt")
					if data, err := os.ReadFile(path); err != nil || string(data) != "private external bytes" {
						t.Fatalf("skill replacement changed the link's external destination: %q (%v)", data, err)
					}
				}
				stages, err := filepath.Glob(filepath.Join(filepath.Dir(target), ".tmt-install-*"))
				if err != nil || len(stages) != 0 {
					t.Fatalf("skill publisher left staging entries: %v (%v)", stages, err)
				}
				if _, err := os.Lstat(filepath.Join(filepath.Dir(filepath.Dir(target)), ".tmt-skill-backups")); !os.IsNotExist(err) {
					t.Fatalf("release publication backed up a target: %v", err)
				}
			}
			skill := filepath.Join(env["HOME"], ".agents", "skills", "ops-test")
			seedPrevious(t, world, skill)
			app := application{}
			args := []string{"extension", "install", "ops", "--prefix", prefix, "--archive", archivePath, "--manifest", manifestPath, "--skills", "--json"}
			if test != "no consent" {
				args = append(args, "--yes")
			}
			var stdout, stderr bytes.Buffer
			code := app.run(t.Context(), args, &stdout, &stderr)
			if test == "no consent" || test == "split roots" {
				want := "EXTENSION_CONSENT_REQUIRED"
				if test == "split roots" {
					want = "outside HOME"
				}
				if code != 1 || !strings.Contains(stdout.String(), want) {
					t.Fatalf("publication refused = %d %s %s", code, &stdout, &stderr)
				}
				for _, path := range []string{prefix, global, skill} {
					if _, err := os.Lstat(path); !os.IsNotExist(err) {
						t.Fatalf("preflight created %s (%v)", path, err)
					}
				}
				return
			}
			type explicitSkillReport struct {
				Changed bool
				Skills  struct {
					Status             string
					Available, Removed []string
					Published          []install.OwnedPublication
					Warning            *struct{ Code, Message string }
				}
			}
			var report explicitSkillReport
			if code != 0 || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &report) != nil ||
				!report.Changed || !slices.Equal(report.Skills.Available, []string{"ops-test"}) || report.Skills.Removed == nil {
				t.Fatalf("installation = %d %s %s", code, &stdout, &stderr)
			}

			if report.Skills.Status != "current" || report.Skills.Warning != nil || len(report.Skills.Published) != 1 ||
				!report.Skills.Published[0].Changed || report.Skills.Published[0].Target != skill || report.Skills.Published[0].Backup != nil {
				t.Fatalf("published skill report = %s", &stdout)
			}
			checkPublished(t, world, global, skill)

			t.Run("native verified publication", func(t *testing.T) {
				native := os.Getenv("TMT_GO_PARITY_NATIVE")
				if native == "" {
					t.Skip("no explicit native tmt parity executable")
				}
				nativeWorld, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				nativeEnv := installProviderFixture(t, nativeWorld)
				nativeEnv["TMT_HOME"] = filepath.Join(nativeEnv["HOME"], "state")
				nativeEnv["TMT_GO_HOME"] = filepath.Join(nativeWorld, "unused-go-state")
				nativeEnv["TMUX_TMPDIR"] = filepath.Join(nativeWorld, "tmux")
				var processEnv []string
				for key, value := range nativeEnv {
					processEnv = append(processEnv, key+"="+value)
				}
				nativeSkill := filepath.Join(nativeEnv["HOME"], ".agents", "skills", "ops-test")
				seedPrevious(t, nativeWorld, nativeSkill)
				spec := ports.ProcessSpec{
					Path: native, Dir: nativeWorld, Timeout: 8 * time.Second, MaxOut: 32 << 10, Env: processEnv,
					Args: []string{"extension", "install", "ops", "--prefix", nativeEnv["PREFIX"], "--archive", archivePath,
						"--manifest", manifestPath, "--skills", "--yes", "--json"},
				}
				out, err := clitest.RunSpec(t.Context(), spec)
				var nativeReport explicitSkillReport
				if err != nil || out.ExitCode != 0 || json.Unmarshal(out.Stdout, &nativeReport) != nil ||
					nativeReport.Changed != report.Changed || nativeReport.Skills.Status != report.Skills.Status ||
					!slices.Equal(nativeReport.Skills.Available, report.Skills.Available) ||
					len(nativeReport.Skills.Published) != 1 || !nativeReport.Skills.Published[0].Changed || nativeReport.Skills.Published[0].Backup != nil {
					t.Fatalf("native verified publication = %d %s %s (%v)", out.ExitCode, out.Stdout, out.Stderr, err)
				}
				if nativeSkill != nativeReport.Skills.Published[0].Target {
					t.Fatalf("unexpected native skill target %s", nativeReport.Skills.Published[0].Target)
				}
				checkPublished(t, nativeWorld, nativeEnv["TMT_HOME"], nativeSkill)
				spec.Args = append(spec.Args, "--repair")
				replay, err := clitest.RunSpec(t.Context(), spec)
				if err != nil || replay.ExitCode != 0 || json.Unmarshal(replay.Stdout, &nativeReport) != nil ||
					nativeReport.Changed || nativeReport.Skills.Status != "current" || len(nativeReport.Skills.Published) != 1 ||
					nativeReport.Skills.Published[0].Changed || nativeReport.Skills.Published[0].Backup != nil {
					t.Fatalf("native skill repair = %d %s %s (%v)", replay.ExitCode, replay.Stdout, replay.Stderr, err)
				}
			})

			stdout.Reset()
			stderr.Reset()
			args = append(args, "--repair")
			if code := app.run(t.Context(), args, &stdout, &stderr); code != 0 || json.Unmarshal(stdout.Bytes(), &report) != nil ||
				report.Changed || report.Skills.Status != "current" || len(report.Skills.Published) != 1 || report.Skills.Published[0].Changed {
				t.Fatalf("repair replay = %d %s %s", code, &stdout, &stderr)
			}
		})
	}
}

func TestExtensionUpgradeRefreshesOnlyOwnedSkills(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	if flavor.Trial {
		t.Skip("trial refuses extension activation")
	}
	for _, tc := range []string{"pinned", "unowned", "changed", "unchanged", "explicit", "native explicit", "warning", "native warning", "retire warning"} {
		t.Run(tc, func(t *testing.T) {
			native := os.Getenv("TMT_GO_PARITY_NATIVE")
			nativeCase := strings.HasPrefix(tc, "native ")
			if nativeCase && native == "" {
				t.Skip("no explicit native tmt parity executable")
			}
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			env["TMT_HOME"] = filepath.Join(world, "native-state")
			env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
			global := filepath.Join(env["HOME"], "state")
			env[flavor.EnvHome] = global
			if nativeCase {
				env["TMT_HOME"] = global
				env["TMUX_TMPDIR"] = filepath.Join(world, "tmux")
			}
			for key, value := range env {
				t.Setenv(key, value)
			}
			root := home.Root{Dir: global}
			prefix := env["PREFIX"]
			parent := filepath.Join(env["HOME"], ".agents", "skills")
			target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
			if !ok {
				t.Fatal("unsupported fixture target")
			}
			makeArchive := func(version string, files map[string]string) (string, string, []byte, []byte) {
				t.Helper()
				name := "tmt-ops-" + target + ".tar.gz"
				manifest, archive := privateExtensionArchive(t, "ops", name, target, version, "", files)
				dir := t.TempDir()
				manifestPath, archivePath := filepath.Join(dir, "manifest.json"), filepath.Join(dir, name)
				for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
					if err := os.WriteFile(path, body, 0600); err != nil {
						t.Fatal(err)
					}
				}
				return manifestPath, archivePath, manifest, archive
			}
			const previous, next = "1.2.3-alpha.4", "1.2.4-alpha.1"
			oldManifest, oldArchive, oldManifestBytes, oldArchiveBytes := makeArchive(previous, map[string]string{
				"skills/old/SKILL.md": "old", "skills/edited/SKILL.md": "edited",
				"skills/same/SKILL.md": "same", "skills/transferred/SKILL.md": "transferred",
			})
			if _, err := install.InstallLocalExtension(t.Context(), "ops", prefix, oldArchive, oldManifest, release.NativeAlpha, Version, nil); err != nil {
				t.Fatal(err)
			}
			active := filepath.Join(prefix, "lib", "tmt-ops", "current")
			oldTarget, err := os.Readlink(active)
			if err != nil {
				t.Fatal(err)
			}
			own := func(owner string, names ...string) {
				t.Helper()
				var input []install.OwnedSkill
				for _, name := range names {
					input = append(input, install.OwnedSkill{Name: name, Files: []install.SkillFile{{Path: "SKILL.md", Content: name}}})
				}
				if _, err := install.InstallOwnedSkills(root, owner, input, false); err != nil {
					t.Fatal(err)
				}
			}
			if tc != "pinned" && tc != "unowned" {
				own("ops", "old", "edited", "same", "unrelated")
				own("colab", "transferred")
				if err := os.WriteFile(filepath.Join(parent, "edited", "SKILL.md"), []byte("local edit"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "pinned" {
				if err := os.MkdirAll(global, 0700); err != nil {
					t.Fatal(err)
				}
				// Any attempted ledger read would emit a skills warning.
				if err := os.WriteFile(filepath.Join(global, skills.OwnersFile), []byte("broken"), 0600); err != nil {
					t.Fatal(err)
				}
				receipt := filepath.Join(active, "receipt.json")
				body, err := os.ReadFile(receipt)
				var fields map[string]json.RawMessage
				if err != nil || json.Unmarshal(body, &fields) != nil {
					t.Fatalf("private receipt: %v", err)
				}
				fields["pinned_version"] = json.RawMessage(fmt.Sprintf("%q", previous))
				body, err = json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(receipt, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "unchanged" {
				if err := os.Remove(filepath.Join(parent, "same")); err != nil {
					t.Fatal(err)
				}
				// The unchanged bundle includes edited; restore its owned bytes
				// so this scenario tests replay rather than the refusal path.
				if err := os.WriteFile(filepath.Join(parent, "edited", "SKILL.md"), []byte("edited"), 0600); err != nil {
					t.Fatal(err)
				}
				// That bundle includes transferred, so make it an existing ops
				// claim for the unchanged scenario.
				if _, err := install.RemoveOwnedSkills(root, "colab", nil); err != nil {
					t.Fatal(err)
				}
				own("ops", "transferred")
			}
			var claimBytes []byte
			if tc == "warning" || tc == "native warning" {
				own("colab", "new")
				claimBytes, err = os.ReadFile(filepath.Join(global, skills.OwnersFile))
				if err != nil {
					t.Fatal(err)
				}
			}

			if tc == "retire warning" {
				owners, err := skills.ReadOwners(global)
				if err != nil {
					t.Fatal(err)
				}
				old := owners["old"]
				old.Targets = []string{filepath.Join(global, "skill-assets", "old")}
				owners["old"] = old
				body, err := skills.EncodeOwners(owners)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(global, skills.OwnersFile), body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			manifest, archive, manifestBytes, archiveBytes := makeArchive(next, map[string]string{
				"skills/same/SKILL.md": "updated", "skills/new/SKILL.md": "new",
			})
			version := next
			if tc == "unchanged" {
				version, archive, manifestBytes, archiveBytes = previous, oldArchive, oldManifestBytes, oldArchiveBytes
			}
			calls := 0
			app := application{extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, gotTarget string,
				_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				calls++
				if tc == "pinned" || product != "ops" || channel != release.NativeAlpha || exact != "" || gotTarget != target {
					t.Fatalf("unexpected acquisition %s %s %s %s", product, channel, exact, gotTarget)
				}
				evidence := release.NativeReleaseEvidence{
					Channel: channel, Version: version, Target: target, ArchiveName: filepath.Base(archive), ReleaseID: 42,
					ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archiveBytes)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifestBytes)),
				}
				if skip, err := checks.SkipVerification(evidence); err != nil || skip {
					t.Fatalf("candidate preflight = %v (%v)", skip, err)
				}
				return evidence, checks.Verify(evidence, manifestBytes, archiveBytes)
			}}
			args := []string{"extension", "upgrade", "ops", "--prefix", prefix, "--yes", "--json"}
			explicit := tc == "explicit" || nativeCase
			if explicit {
				args[1] = "install"
				args = append(args, "--archive", archive, "--manifest", manifest, "--skills")
			}
			var stdout, stderr bytes.Buffer
			var code int
			if nativeCase {
				var processEnv []string
				for key, value := range env {
					processEnv = append(processEnv, key+"="+value)
				}
				out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: native, Dir: world, Args: args, Env: processEnv,
					Timeout: 8 * time.Second, MaxOut: 32 << 10})
				if err != nil {
					t.Fatal(err)
				}
				code = out.ExitCode
				stdout.Write(out.Stdout)
				stderr.Write(out.Stderr)
			} else {
				code = app.run(t.Context(), args, &stdout, &stderr)
			}
			var report struct {
				Changed, SkippedPinned bool
				Skills                 *struct {
					Status             string
					Available, Removed []string
					Published          []install.OwnedPublication
				}
			}
			if code != 0 || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &report) != nil {
				t.Fatalf("skill settlement = %d %s %s", code, &stdout, &stderr)
			}
			current, err := os.Readlink(active)
			wantChanged := tc != "pinned" && tc != "unchanged"
			if err != nil || (oldTarget != current) != wantChanged || report.Changed != wantChanged {
				t.Fatalf("unexpected activation: %s -> %s %s (%v)", oldTarget, current, &stdout, err)
			}
			if tc == "pinned" {
				if !report.SkippedPinned || report.Skills != nil || calls != 0 {
					t.Fatalf("pinned no-op accessed the publisher or ledger: %s", &stdout)
				}
				return
			}
			if report.Skills == nil {
				t.Fatalf("missing skills settlement: %s", &stdout)
			}
			if tc == "unowned" {
				if report.Skills.Status != "skipped" || !slices.Equal(report.Skills.Available, []string{"new", "same"}) || len(report.Skills.Published) != 0 {
					t.Fatalf("unowned upgrade published skills: %s", &stdout)
				}
				if _, err := os.Lstat(global); !os.IsNotExist(err) {
					t.Fatalf("unowned upgrade created a global root (%v)", err)
				}
				return
			}
			if tc == "warning" || tc == "native warning" {
				if report.Skills.Status != "warning" || len(report.Skills.Removed) != 0 ||
					len(report.Skills.Published) != 0 || !strings.Contains(stdout.String(), "colab") {
					t.Fatalf("publication failure retired previous skills: %s", &stdout)
				}
				if _, err := os.Readlink(filepath.Join(parent, "old")); err != nil {
					t.Fatalf("publication failure removed old skill: %v", err)
				}
				if got, err := os.ReadFile(filepath.Join(global, skills.OwnersFile)); err != nil || !bytes.Equal(got, claimBytes) {
					t.Fatalf("publication failure changed another owner's claim: %s (%v)", got, err)
				}
				return
			}
			if tc == "retire warning" {
				if report.Skills.Status != "warning" || len(report.Skills.Published) != 2 || len(report.Skills.Removed) != 0 ||
					!strings.Contains(stdout.String(), "Skill target overlaps bundled source") {
					t.Fatalf("retirement failure lost the publication result: %s", &stdout)
				}
				if _, err := os.Readlink(filepath.Join(parent, "old")); err != nil {
					t.Fatalf("retirement failure touched an unrecorded target: %v", err)
				}
				return
			}
			if tc == "unchanged" {
				if got, err := os.ReadFile(filepath.Join(parent, "same", "SKILL.md")); err != nil || string(got) != "same" ||
					report.Skills.Status != "current" || len(report.Skills.Removed) != 0 {
					t.Fatalf("unchanged refresh = %s (%v)", &stdout, err)
				}
				return
			}
			if report.Skills.Status != "current" || len(report.Skills.Published) != 2 ||
				!slices.Equal(report.Skills.Removed, []string{filepath.Join(parent, "old")}) {
				t.Fatalf("changed skill refresh = %s", &stdout)
			}
			for name, want := range map[string]string{"new": "new", "same": "updated", "edited": "local edit", "transferred": "transferred", "unrelated": "unrelated"} {
				if got, err := os.ReadFile(filepath.Join(parent, name, "SKILL.md")); err != nil || string(got) != want {
					t.Fatalf("skill %s = %q (%v)", name, got, err)
				}
			}
			if _, err := os.Lstat(filepath.Join(parent, "old")); !os.IsNotExist(err) {
				t.Fatalf("old skill remained (%v)", err)
			}
		})
	}
}

type extensionTestRunner func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (run extensionTestRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return run(ctx, spec)
}

func TestExtensionRemoteNoticeBindsExactReplacement(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.Trial {
		t.Skip("the trial refusal has its own fixture")
	}
	const beforeScript = `#!/bin/sh
[ "$#" = 2 ] && [ "$1" = status ] && [ "$2" = --json ] || exit 90
printf '%s\n' '{"running":true,"origin":"http://127.0.0.1","path":"/fixture"}'
`
	const afterScript = `#!/bin/sh
[ "$#" = 3 ] && [ "$1" = restart ] && [ "$2" = --json ] && [ "$3" = --no-open ] || exit 91
printf '%s\n' '{"outcome":"restarted","reason":null}'
`
	const restartHint = "Remote upgraded and restarted in the background."
	for _, tc := range []string{"published upgrade", "published install", "local replacement", "fresh", "pinned", "repair", "drift", "non-remote",
		"frozen", "frozen stale", "frozen pinned", "frozen drift", "frozen unchanged", "frozen whole plan"} {
		t.Run(tc, func(t *testing.T) {
			if !flavor.NativeCompatible && strings.HasPrefix(tc, "frozen") {
				t.Skip("the shared extension worker requires merged nativecompat")
			}
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			frozen := strings.HasPrefix(tc, "frozen")
			drift := tc == "drift" || tc == "frozen drift"
			stale, pinned := tc == "frozen stale", tc == "frozen pinned"
			env := installProviderFixture(t, world)
			var coreExecutable string
			if frozen {
				coreExecutable = writeExtensionPlanRelease(t, env["PREFIX"],
					"cli", flavor.Binary, "", buildExtensionPlanCore(t))
			}
			env["TMT_HOME"] = filepath.Join(world, "native-state")
			env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
			env["TMUX_TMPDIR"] = filepath.Join(world, "tmux")
			for key, value := range env {
				t.Setenv(key, value)
			}
			product := "remote"
			if tc == "non-remote" {
				product = "ops"
			}
			binary, prefix := "tmt-"+product, env["PREFIX"]
			control := filepath.Join(prefix, "lib", binary)
			current := filepath.Join(control, "current")
			target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
			if !ok {
				t.Fatal("unsupported extension fixture target")
			}
			archiveName := binary + "-" + target + ".tar.gz"
			writeArchive := func(version, executable string) (string, string, []byte, []byte) {
				t.Helper()
				manifest, archive := privateExtensionArchive(t, product, archiveName, target, version, "", map[string]string{binary: executable})
				dir := t.TempDir()
				manifestPath, archivePath := filepath.Join(dir, "manifest.json"), filepath.Join(dir, archiveName)
				for path, bytes := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
					if err := os.WriteFile(path, bytes, 0600); err != nil {
						t.Fatal(err)
					}
				}
				return manifestPath, archivePath, manifest, archive
			}
			const oldVersion, newVersion = "1.2.3-alpha.4", "1.2.4-alpha.1"
			oldManifest, oldArchive, _, _ := writeArchive(oldVersion, beforeScript)
			var predecessor string
			if tc != "fresh" {
				if _, err := install.InstallLocalExtension(t.Context(), product, prefix, oldArchive, oldManifest, release.NativeAlpha, Version, nil); err != nil {
					t.Fatal(err)
				}
				link, err := os.Readlink(current)
				if err != nil {
					t.Fatal(err)
				}
				predecessor = filepath.Join(control, link, binary)
				if tc == "pinned" || pinned {
					receipt := filepath.Join(filepath.Dir(predecessor), "receipt.json")
					data, err := os.ReadFile(receipt)
					var fields map[string]json.RawMessage
					if err != nil || json.Unmarshal(data, &fields) != nil {
						t.Fatalf("pinned receipt fixture: %v", err)
					}
					fields["pinned_version"] = json.RawMessage(fmt.Sprintf("%q", oldVersion))
					data, err = json.Marshal(fields)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(receipt, data, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			selected, script := newVersion, afterScript
			if tc == "frozen unchanged" {
				selected, script = oldVersion, beforeScript
			}
			manifestPath, archivePath, manifest, archive := writeArchive(selected, script)
			wantReplacement := tc == "published upgrade" || tc == "published install" || tc == "local replacement" || tc == "frozen" || tc == "frozen whole plan"
			var commands []string
			app := application{
				hookFlusherExecutable: coreExecutable,
				extensionRemoteRunner: extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					relative, err := filepath.Rel(prefix, spec.Path)
					if err != nil || !filepath.IsLocal(relative) || filepath.Base(spec.Path) != binary || len(spec.Args) == 0 {
						t.Fatalf("guard refused Remote process outside fixture: %s", spec.Path)
					}
					switch spec.Args[0] {
					case "status":
						if (!wantReplacement && !drift) || spec.Path != predecessor ||
							!slices.Equal(spec.Args, []string{"status", "--json"}) {
							t.Fatalf("wrong status executable or arguments: %s %q", spec.Path, spec.Args)
						}
					case "restart":
						link, err := os.Readlink(current)
						if err != nil || !wantReplacement || spec.Path == predecessor ||
							spec.Path != filepath.Join(control, link, binary) ||
							!slices.Equal(spec.Args, []string{"restart", "--json", "--no-open"}) {
							t.Fatalf("wrong replacement restart: %s %q (%v)", spec.Path, spec.Args, err)
						}
					default:
						t.Fatalf("unexpected fixture command: %q", spec.Args)
					}
					commands = append(commands, spec.Args[0])
					spec.Dir = world
					return clitest.RunSpec(ctx, spec)
				}),
				extensionAcquire: func(_ context.Context, gotProduct string, channel release.NativeChannel, exact, gotTarget string,
					_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
					expected := ""
					if frozen {
						expected = selected
					}
					if gotProduct != product || tc == "pinned" || pinned || stale || gotTarget != target || channel != release.NativeAlpha || exact != expected {
						t.Fatalf("unexpected acquisition %s %s %q %s", gotProduct, channel, exact, gotTarget)
					}
					// A whole plan downloads ahead of the step that observes the
					// predecessor (complete.rs run, then list_upgrade.rs capture):
					// there the status precedes the activation, not the download.
					if tc == "frozen whole plan" {
						if len(commands) != 0 {
							t.Errorf("the download did not run ahead of the Remote step: %v", commands)
						}
					} else if (wantReplacement || drift) && !slices.Equal(commands, []string{"status"}) {
						t.Fatalf("status did not precede acquisition: %v", commands)
					}
					if drift {
						receipt := filepath.Join(filepath.Dir(predecessor), "receipt.json")
						body, err := os.ReadFile(receipt)
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(receipt, append(body, '\n'), 0600); err != nil {
							t.Fatal(err)
						}
					}
					evidence := release.NativeReleaseEvidence{Channel: channel, Version: selected, Target: target, ArchiveName: archiveName, ReleaseID: 42,
						ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
					if checks.SkipVerification != nil {
						if skip, err := checks.SkipVerification(evidence); skip || err != nil {
							t.Fatalf("acquisition preflight = %v (%v)", skip, err)
						}
					}
					return evidence, checks.Verify(evidence, manifest, archive)
				},
			}
			args := []string{"extension", "upgrade", product, "--prefix", prefix, "--yes", "--json"}
			switch tc {
			case "published install", "fresh":
				args[1] = "install"
			case "local replacement":
				args[1] = "install"
				args = append(args, "--archive", archivePath, "--manifest", manifestPath)
			case "repair":
				args[1] = "install"
				args = append(args, "--repair", "--archive", oldArchive, "--manifest", oldManifest)
			}
			if frozen {
				previous := oldVersion
				if stale {
					previous = "1.2.3-alpha.3"
				}
				input := fmt.Sprintf(`{"products":[],"pending":[{"product":%q,"version":%q,"selected":%q}]}`, product, previous, selected)
				path := filepath.Join(t.TempDir(), "frozen-plan")
				if err := os.WriteFile(path, []byte(input), 0600); err != nil {
					t.Fatal(err)
				}
				app.stdin, err = os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer app.stdin.Close()
				args = []string{"__native-upgrade-extensions", "--yes", "--json"}
				if tc == "frozen whole plan" {
					// The whole-plan worker defers the restart of the running
					// Remote to the end of the plan (complete.rs Run::restart):
					// the same status-then-restart pair and the hint on its row.
					if err := os.WriteFile(path, []byte(`{"version":2,"installed":`+input+`,"missing":[],"providers":[]}`), 0600); err != nil {
						t.Fatal(err)
					}
					args = append(args, "--complete")
				}
			}
			var stdout, stderr bytes.Buffer
			code := app.run(t.Context(), args, &stdout, &stderr)
			if frozen {
				if drift || stale || pinned {
					wantCommands := []string(nil)
					if drift {
						wantCommands = []string{"status"}
					}
					if code != 1 || stderr.Len() != 0 || strings.Contains(stdout.String(), restartHint) || !slices.Equal(commands, wantCommands) {
						t.Fatalf("frozen refusal = %d %s %s, commands %v", code, &stdout, &stderr, commands)
					}
					return
				}
				var frozenReport struct {
					Products []struct {
						Status  string
						Details struct{ RestartHint string }
					}
				}
				if code != 0 || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &frozenReport) != nil || len(frozenReport.Products) != 1 {
					t.Fatalf("frozen result = %d %s %s", code, &stdout, &stderr)
				}
				row := frozenReport.Products[0]
				if tc == "frozen unchanged" {
					if row.Status != "unchanged" || row.Details.RestartHint != "" || len(commands) != 0 {
						t.Fatalf("unchanged apply = %+v, commands %v", row, commands)
					}
					return
				}
				if row.Status != "changed" || row.Details.RestartHint != restartHint || !slices.Equal(commands, []string{"status", "restart"}) {
					t.Fatalf("frozen notice = %+v, commands %v", row, commands)
				}
				if _, err := app.stdin.Seek(0, io.SeekStart); err != nil {
					t.Fatal(err)
				}
				stdout.Reset()
				if code := app.run(t.Context(), args, &stdout, &stderr); code != 1 || stderr.Len() != 0 ||
					!strings.Contains(stdout.String(), "EXTENSION_UPGRADE_PLAN_INVALID") ||
					!slices.Equal(commands, []string{"status", "restart"}) {
					t.Fatalf("frozen replay = %d %s %s, commands %v", code, &stdout, &stderr, commands)
				}
				return
			}
			if tc == "drift" {
				if code != 1 || strings.Contains(stdout.String(), "restartHint") || !slices.Equal(commands, []string{"status"}) {
					t.Fatalf("drifted replacement = %d %s %s, commands %v", code, &stdout, &stderr, commands)
				}
				return
			}
			var report struct {
				RestartHint   string
				Changed       bool
				SkippedPinned bool
			}
			if code != 0 || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &report) != nil ||
				report.SkippedPinned != (tc == "pinned") || report.Changed != (tc != "pinned" && tc != "repair") {
				t.Fatalf("extension result = %d %s %s", code, &stdout, &stderr)
			}
			if wantReplacement {
				if report.RestartHint != restartHint || !slices.Equal(commands, []string{"status", "restart"}) {
					t.Fatalf("replacement notice = %q, commands %v", report.RestartHint, commands)
				}
			} else if report.RestartHint != "" || len(commands) != 0 {
				t.Fatalf("ineligible notice = %q, commands %v", report.RestartHint, commands)
			}
		})
	}
}

func TestRemoteRestartHintPreservesActivatedFailure(t *testing.T) {
	failure := bindingFailure("EXTENSION_UPGRADE_FAILED", "installation finalization failed", 1)
	failure.Suggestion = "Existing recovery."
	got := retainRemoteRestartHint(failure, "Remote restart notice.")
	if got.Code != "EXTENSION_UPGRADE_FAILED" || got.Status != 1 || got.Message != "installation finalization failed" ||
		got.Suggestion != "Existing recovery. Remote restart notice." {
		t.Fatalf("failure projection = %+v", got)
	}
	worker := extensionUpgradeApplyError("remote", errors.New("installation finalization failed"), "Remote restart notice.")
	if worker.Code != "EXTENSION_UPGRADE_FAILED" ||
		worker.Message != "installation finalization failed Inspect with: tmt extension ls" ||
		worker.Suggestion != "Remote restart notice." {
		t.Fatalf("worker failure projection = %+v", worker)
	}
}

func TestStandaloneExtensionPreConsentAdmissionMatchesNative(t *testing.T) {
	if flavor.Trial {
		t.Skip("trial refuses before the standalone preflight")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	for _, test := range []struct {
		name, verb, layout, code, message string
		defaultPrefix                     bool
	}{
		{"absent upgrade", "upgrade", "", "EXTENSION_NOT_INSTALLED",
			"ops is not installed. Install it with: " + flavor.Binary + " extension install ops", false},
		{"partial default prefix", "upgrade", "partial", "EXTENSION_INSTALLATION_INVALID",
			"ops has an activation but no command link. Finish removal with: " + flavor.Binary + " extension rm ops --yes", true},
		{"dangling command", "upgrade", "dangling", "EXTENSION_CONSENT_REQUIRED",
			"Update the ops extension requires explicit --yes; no changes were made.", false},
		{"foreign command", "upgrade", "foreign", "EXTENSION_CONSENT_REQUIRED",
			"Update the ops extension requires explicit --yes; no changes were made.", false},
		{"invalid bin parent", "upgrade", "invalid bin", "EXTENSION_INSTALLATION_INVALID",
			"Not a directory (os error 20) Inspect with: " + flavor.Binary + " extension ls", false},
		{"invalid current parent", "upgrade", "invalid current", "EXTENSION_INSTALLATION_INVALID",
			"Not a directory (os error 20) Inspect with: " + flavor.Binary + " extension ls", false},
		{"default install without consent", "install", "", "EXTENSION_CONSENT_REQUIRED",
			"Install the verified ops extension requires explicit --yes; no changes were made.", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			world := t.TempDir()
			env := installProviderFixture(t, world)
			env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
			env["HTTP_PROXY"], env["HTTPS_PROXY"] = "http://127.0.0.1:1", "http://127.0.0.1:1"
			for key, value := range env {
				t.Setenv(key, value)
			}
			prefix := filepath.Join(world, "absent-prefix")
			args := []string{"extension", test.verb, "ops", "--json"}
			if test.defaultPrefix {
				prefix = filepath.Join(env["HOME"], ".local")
			} else {
				args = append(args, "--prefix", prefix)
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			command := filepath.Join(prefix, "bin", "tmt-ops")
			control := filepath.Join(prefix, "lib", "tmt-ops")
			switch test.layout {
			case "partial":
				must(os.MkdirAll(control, 0700))
				must(os.Symlink("releases/absent", filepath.Join(control, "current")))
			case "dangling", "foreign":
				must(os.MkdirAll(filepath.Dir(command), 0700))
				must(os.MkdirAll(filepath.Dir(control), 0700))
				// If the preflight inspects current despite an existing command,
				// following this ancestor would fail with a symlink loop.
				must(os.Symlink("tmt-ops", control))
				if test.layout == "dangling" {
					must(os.Symlink("../lib/tmt-ops/current/tmt-ops", command))
				} else {
					must(os.WriteFile(command, []byte("private foreign sentinel"), 0600))
				}
			case "invalid bin":
				must(os.Mkdir(prefix, 0700))
				must(os.WriteFile(filepath.Join(prefix, "bin"), []byte("private bin sentinel"), 0600))
			case "invalid current":
				must(os.MkdirAll(filepath.Dir(control), 0700))
				must(os.WriteFile(control, []byte("private control sentinel"), 0600))
			}
			before := snapshotInstallFixture(t, world)
			app := application{extensionAcquire: func(context.Context, string, release.NativeChannel, string, string,
				func(release.NativeProgress), release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				t.Fatal("pre-consent outcome allowed acquisition")
				return release.NativeReleaseEvidence{}, nil
			}}
			var stdout, stderr bytes.Buffer
			status := app.run(t.Context(), args, &stdout, &stderr)
			code, message := test.code, test.message
			if !flavor.NativeCompatible && test.defaultPrefix {
				code, message = "ISOLATED_EXTENSION_PREFIX_REQUIRED", "Choose an explicit --prefix outside the native installation."
			}
			want, err := json.Marshal(bindingFailure(code, message, 1).JSON())
			must(err)
			if status != 1 || stderr.Len() != 0 || stdout.String() != string(want)+"\n" {
				t.Fatalf("Go admission = %d %q %q, want %s", status, &stdout, &stderr, want)
			}
			if !maps.Equal(before, snapshotInstallFixture(t, world)) {
				t.Fatal("Go pre-consent admission changed the private namespace")
			}
			t.Run("Rust", func(t *testing.T) {
				if native == "" || !flavor.NativeCompatible {
					t.Skip("merged native oracle not configured")
				}
				var entries []string
				for key, value := range env {
					entries = append(entries, key+"="+value)
				}
				out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: native, Args: args, Dir: world, Env: entries, Timeout: 8 * time.Second, MaxOut: 16 << 10,
				})
				must(err)
				if out.Truncated || out.ExitCode != status || len(out.Stderr) != 0 || !bytes.Equal(out.Stdout, stdout.Bytes()) {
					t.Fatalf("Rust admission = %d %q %q, Go %q", out.ExitCode, out.Stdout, out.Stderr, &stdout)
				}
				if !maps.Equal(before, snapshotInstallFixture(t, world)) {
					t.Fatal("Rust pre-consent admission changed the private namespace")
				}
			})
		})
	}
}

func TestStandaloneExtensionTmuxOfferRendering(t *testing.T) {
	const offer = "On tmux, Ops can add prefix keys: S opens the board, B opens it beside your pane, G goes back to it after a jump. See what would be written: tmt ops hotkeys install --print"
	report := localExtensionInstallReport{
		product: "ops", version: "1.2.3", executable: "/fixture/bin/tmt-ops", changed: true,
		offer: offer, hint: "Publish its agent skills with: tmt extension install ops --skills --yes",
	}
	var human bytes.Buffer
	if err := report.Human(&human); err != nil {
		t.Fatal(err)
	}
	want := "✓ Installed ops 1.2.3 at /fixture/bin/tmt-ops\n" + offer + "\n" + report.hint + "\n"
	if human.String() != want {
		t.Fatalf("offer placement = %q, want %q", &human, want)
	}
	body, err := json.Marshal(report.JSON())
	if err != nil || bytes.Contains(body, []byte("hotkeys")) || !bytes.Contains(body, []byte(report.hint)) {
		t.Fatalf("offer leaked into JSON or skill hint was lost: %s (%v)", body, err)
	}
}

func TestStandaloneExtensionReportNativeJSONOrder(t *testing.T) {
	base := localExtensionInstallReport{product: "ops", changed: true, version: "1.2.3",
		executable: "/fixture/bin/tmt-ops", skills: []string{"tmt-ops"}, hint: "Publish skills"}
	const common = `{"extension":"ops","installed":true,"changed":true,"version":"1.2.3",`
	for _, tc := range []struct {
		name      string
		configure func(*localExtensionInstallReport)
		want      string
	}{
		{"install", nil, common + `"executable":"/fixture/bin/tmt-ops","skills":{"status":"skipped","available":["tmt-ops"],"published":[],"removed":[],"hint":"Publish skills"}}`},
		{"repair", func(r *localExtensionInstallReport) {
			r.repair = true
			r.retained = new("/fixture/releases/old")
		}, common + `"executable":"/fixture/bin/tmt-ops","retainedRelease":"/fixture/releases/old"}`},
		{"upgrade", func(r *localExtensionInstallReport) {
			r.upgrade = true
			r.publication = &extensionSkillPublication{
				available: []string{"tmt-ops"}, published: []install.OwnedPublication{}, removed: []string{},
				warning: bindingFailure("EXTENSION_SKILLS_FAILED", "Private warning", 1),
			}
			r.restartHint = "Restart companion"
			r.affects = []install.ExtensionAffectedUse{{Extension: "colab", Feature: "test", Label: "Example"}}
		}, common + `"skippedPinned":false,"executable":"/fixture/bin/tmt-ops","skills":{"status":"warning","available":["tmt-ops"],"published":[],"removed":[],"warning":{"code":"EXTENSION_SKILLS_FAILED","message":"Private warning"}},"restartHint":"Restart companion","affects":[{"extension":"colab","feature":"test","label":"Example"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := base
			if tc.configure != nil {
				tc.configure(&report)
			}
			var stdout, stderr bytes.Buffer
			status := publish(&stdout, &stderr, report, true)
			if status != 0 || stderr.Len() != 0 || stdout.String() != tc.want+"\n" {
				t.Fatalf("status=%d stderr=%q stdout=%q, want %s", status, &stderr, &stdout, tc.want)
			}
		})
	}
}

func TestExtensionRemoveAndHooksDisableNativeJSONOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		report output.Report
		want   string
	}{
		{"removed with affected uses", extensionRemoveReport{
			name: "remote", changed: true,
			skills:  install.OwnedRemoval{Removed: []string{"/fixture/old"}, Kept: []string{"/fixture/active"}},
			affects: []install.ExtensionAffectedUse{{Extension: "colab", Feature: "links", Label: "Links"}},
		}, `{"extension":"remote","installed":false,"changed":true,"skillsRemoved":["/fixture/old"],"skillsKept":["/fixture/active"],"kept":["releases","hookConsent"],"affects":[{"extension":"colab","feature":"links","label":"Links"}]}`},
		{"already removed", extensionRemoveReport{
			name: "remote", skills: install.OwnedRemoval{Removed: []string{}, Kept: []string{}},
		}, `{"extension":"remote","installed":false,"changed":false,"skillsRemoved":[],"skillsKept":[],"kept":["releases","hookConsent"]}`},
		{"hooks disabled", extensionHooksDisableReport("remote", true), `{"name":"remote","changed":true}`},
		{"hooks already disabled", extensionHooksDisableReport("remote", false), `{"name":"remote","changed":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			status := publish(&stdout, &stderr, tc.report, true)
			if status != 0 || stderr.Len() != 0 || stdout.String() != tc.want+"\n" {
				t.Fatalf("status=%d stderr=%q stdout=%q, want %s", status, &stderr, &stdout, tc.want)
			}
		})
	}
}

func TestStandaloneExtensionFirstInstallTmuxOfferMatchesNative(t *testing.T) {
	if flavor.Trial {
		t.Skip("trial refuses installations")
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	binary := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if binary.err != nil {
		t.Fatal(binary.err)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	type offerCase struct {
		name, product, tmux        string
		seed, replace, json, offer bool
	}
	for _, test := range []offerCase{
		{name: "fresh Ops", product: "ops", tmux: "private", offer: true},
		{name: "empty TMUX", product: "ops", tmux: "empty", offer: true},
		{name: "TMUX absent", product: "ops"},
		{name: "non-Ops", product: "digest", tmux: "private"},
		{name: "unchanged replay", product: "ops", tmux: "private", seed: true},
		{name: "changed replacement", product: "ops", tmux: "private", seed: true, replace: true},
		{name: "JSON omits offer", product: "ops", tmux: "private", json: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var goOutput string
			for _, implementation := range []struct{ name, path string }{{"Go", binary.path}, {"Rust", native}} {
				t.Run(implementation.name, func(t *testing.T) {
					if implementation.name == "Rust" && (native == "" || !flavor.NativeCompatible) {
						t.Skip("merged native oracle not configured")
					}
					world, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					must := func(err error) {
						t.Helper()
						if err != nil {
							t.Fatal(err)
						}
					}
					env := installProviderFixture(t, world)
					env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
					env["HTTP_PROXY"], env["HTTPS_PROXY"] = "http://127.0.0.1:1", "http://127.0.0.1:1"
					marker := filepath.Join(world, "unexpected-exec")
					env["TMT_OFFER_UNEXPECTED_EXEC"] = marker
					stub := "#!/bin/sh\nprintf '%s\\n' \"$0\" >> \"$TMT_OFFER_UNEXPECTED_EXEC\"\nexit 98\n"
					for _, name := range []string{"tmux", "brew", "apt", "apt-get", "port", "dnf", "yum", "pacman", "pkg", "sudo", "tmt", "tmt-go", "tmt-ops"} {
						must(os.WriteFile(filepath.Join(env["PATH"], name), []byte(stub), 0700))
					}
					socket := filepath.Join(world, "no-server.sock")
					host, err := invoke.IsTmuxTestHostSocket(os.Getenv(invoke.TmuxGuardEnv), socket)
					must(err)
					if host || socket == tmuxtest.HostDefaultSocket() {
						t.Fatal("offer sentinel points to host tmux")
					}
					prefix := env["PREFIX"]
					archiveFor := func(version string) []string {
						t.Helper()
						name := "tmt-" + test.product + "-" + target + ".tar.gz"
						manifest, archive := privateExtensionArchive(t, test.product, name, target, version, "",
							map[string]string{"skills/offer-fixture/SKILL.md": "private bundled skill\n", "tmt-" + test.product: stub})
						dir := filepath.Join(world, "input-"+version)
						must(os.Mkdir(dir, 0700))
						archivePath, manifestPath := filepath.Join(dir, name), filepath.Join(dir, "dist-manifest.json")
						must(os.WriteFile(archivePath, archive, 0600))
						must(os.WriteFile(manifestPath, manifest, 0600))
						return []string{"extension", "install", test.product, "--yes", "--channel", "stable",
							"--prefix", prefix, "--archive", archivePath, "--manifest", manifestPath}
					}
					base := archiveFor("1.2.3")
					args, version := base, "1.2.3"
					if test.replace {
						version = "1.2.4"
						args = archiveFor(version)
					}
					snapshotOutsidePrefix := func() map[string]installFixtureEntry {
						t.Helper()
						state := snapshotInstallFixture(t, world)
						for path := range state {
							if path == prefix || strings.HasPrefix(path, prefix+string(os.PathSeparator)) {
								delete(state, path)
							}
						}
						return state
					}
					protected := snapshotOutsidePrefix()
					run := func(args []string, tmuxEnv string) string {
						t.Helper()
						var entries []string
						for k, v := range env {
							entries = append(entries, k+"="+v)
						}
						switch tmuxEnv {
						case "private":
							entries = append(entries, "TMUX="+socket+",987654,0")
						case "empty":
							entries = append(entries, "TMUX=")
						}
						out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
							Path: implementation.path, Args: args, Env: entries, Dir: world, Timeout: 8 * time.Second, MaxOut: 16 << 10,
						})
						must(err)
						if out.Truncated || out.ExitCode != 0 || len(out.Stderr) != 0 {
							t.Fatalf("local offer fixture = %d %q %q", out.ExitCode, out.Stdout, out.Stderr)
						}
						if _, err := os.Lstat(marker); !os.IsNotExist(err) {
							t.Fatalf("offer executed a fake child or wrote its marker: %v", err)
						}
						if _, err := os.Lstat(socket); !os.IsNotExist(err) {
							t.Fatalf("offer created a socket: %v", err)
						}
						if !maps.Equal(protected, snapshotOutsidePrefix()) {
							t.Fatal("offer changed state outside the private installation")
						}
						return strings.ReplaceAll(string(out.Stdout), prefix, "/fixture/prefix")
					}
					command := flavor.Binary
					if implementation.name == "Rust" {
						command = "tmt"
					}
					hint := "Publish its agent skills with: " + command + " extension install " + test.product + " --skills --yes\n"
					if !flavor.NativeCompatible {
						hint = ""
					}
					if test.seed {
						run(base, "")
					}
					if test.json {
						args = append(args, "--json")
					}
					out := run(args, test.tmux)
					if test.json {
						if strings.Contains(out, "hotkeys") || strings.Contains(out, "Publish its agent skills with:") != (hint != "") {
							t.Fatalf("offer entered JSON or skill guidance was lost: %q", out)
						}
					} else {
						want := fmt.Sprintf("✓ Installed %s %s at /fixture/prefix/bin/tmt-%s\n", test.product, version, test.product)
						if test.seed && !test.replace {
							want = fmt.Sprintf("%s %s is already installed.\n", test.product, version)
						}
						if test.offer {
							want += "On tmux, Ops can add prefix keys: S opens the board, B opens it beside your pane, G goes back to it after a jump. See what would be written: " + command + " ops hotkeys install --print\n"
						}
						if out != want+hint {
							t.Fatalf("human offer = %q, want %q", out, want+hint)
						}
					}
					if implementation.name == "Go" {
						goOutput = out
					} else if out != goOutput {
						t.Fatalf("Go offer %q differs from Rust %q", goOutput, out)
					}
				})
			}
		})
	}
}

func TestIsolatedStandalonePrefixAndWorkersRefuseBeforeEffects(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension upgrade, extension rm, extension uninstall): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.NativeCompatible {
		t.Skip("only the isolated flavor refuses these entry points")
	}
	if prefix, failure := standaloneExtensionPrefix(invocation{}, func() (string, error) {
		t.Fatal("an omitted prefix resolved the native default")
		return "", nil
	}); prefix != "" || failure == nil || failure.Code != "ISOLATED_EXTENSION_PREFIX_REQUIRED" {
		t.Fatalf("prefix=%q failure=%+v", prefix, failure)
	}
	app := application{
		extensionLatest: func(context.Context, string, release.NativeChannel) (string, error) {
			t.Fatal("isolated command reached extension discovery")
			return "", nil
		},
		extensionAcquire: func(context.Context, string, release.NativeChannel, string, string,
			func(release.NativeProgress), release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
			t.Fatal("isolated command reached extension acquisition")
			return release.NativeReleaseEvidence{}, nil
		},
		upgradeRunner: extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			t.Fatal("isolated command dispatched a worker")
			return ports.Bounded{}, nil
		}),
	}
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"extension", "install", "ops", "--yes"}, "ISOLATED_EXTENSION_PREFIX_REQUIRED"},
		{[]string{"extension", "install", "ops", "--repair", "--yes"}, "ISOLATED_EXTENSION_PREFIX_REQUIRED"},
		{[]string{"extension", "upgrade", "ops", "--unpin", "--yes"}, "ISOLATED_EXTENSION_PREFIX_REQUIRED"},
		{[]string{"extension", "rm", "ops"}, "ISOLATED_EXTENSION_PREFIX_REQUIRED"},
		{[]string{"extension", "uninstall", "ops", "--yes"}, "ISOLATED_EXTENSION_PREFIX_REQUIRED"},
		{[]string{"__native-upgrade-extensions", "--yes", "--complete"}, "ISOLATED_INSTALLATION_REFUSED"},
		{[]string{"__native-upgrade-extensions", "--plan"}, "ISOLATED_INSTALLATION_REFUSED"},
		{[]string{"__native-refresh-skills", "--managed"}, "ISOLATED_INSTALLATION_REFUSED"},
		{[]string{"__native-refresh-skills"}, "ISOLATED_INSTALLATION_REFUSED"},
		{[]string{"__native-refresh-integrations"}, "ISOLATED_INSTALLATION_REFUSED"},
	} {
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), append(tc.args, "--json"), &stdout, &stderr)
		message := "Choose an explicit --prefix outside the native installation."
		if tc.code == "ISOLATED_INSTALLATION_REFUSED" {
			message = "This worker can change shared installation state and requires the merged tmt build."
		}
		want := `{"error":{"code":"` + tc.code + `","message":"` + message + `"}}` + "\n"
		if status != 1 || stderr.Len() != 0 || stdout.String() != want {
			t.Errorf("%q: status=%d stdout=%q stderr=%q", tc.args, status, &stdout, &stderr)
		}
	}
	plan, failure := app.preparePublicCompleteUpgrade(t.Context(), "/unread-native-prefix", false)
	if failure != nil || plan == nil || completeUpgradeHasActions(plan) {
		t.Fatalf("isolated upgrade plan=%+v failure=%+v", plan, failure)
	}
	report := upgradeReport{changed: true}
	report.finishActivatedUpgrade(t.Context(), app.upgradeRunner, nil, "/former", "/active", nil)
	if report.skills != nil || report.integrations != nil || report.databaseCompaction != nil {
		t.Fatalf("isolated self-upgrade reported shared work: %+v", report)
	}
}

func TestIsolatedStandalonePrefixRejectsCanonicalOverlap(t *testing.T) {
	if flavor.NativeCompatible {
		t.Skip("only the isolated flavor fences explicit prefixes")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	homeDir := filepath.Join(world, "home")
	native := filepath.Join(homeDir, ".local")
	alias := filepath.Join(world, "alias")
	for _, path := range []string{filepath.Join(native, "bin"), filepath.Join(native, "lib", "tmt-ops")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(native, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(native, "bin", "tmt-ops"), []byte("native sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	before := snapshotInstallFixture(t, world)
	for _, path := range []string{native, homeDir, filepath.Join(native, "missing"), alias, filepath.Join(alias, "missing", "prefix")} {
		inv := invocation{options: map[string]string{"prefix": path}}
		prefix, failure := standaloneExtensionPrefix(inv, func() (string, error) { return native, nil })
		if prefix != "" || failure == nil || failure.Code != "ISOLATED_EXTENSION_PREFIX_REFUSED" {
			t.Errorf("overlap %q: prefix=%q failure=%+v", path, prefix, failure)
		}
	}
	private := filepath.Join(world, "private", "not-yet-created")
	prefix, failure := standaloneExtensionPrefix(invocation{options: map[string]string{"prefix": private}},
		func() (string, error) { return native, nil })
	if prefix != private || failure != nil || !maps.Equal(before, snapshotInstallFixture(t, world)) {
		t.Fatalf("explicit private prefix=%q failure=%+v or inspection changed the fixture", prefix, failure)
	}
}
