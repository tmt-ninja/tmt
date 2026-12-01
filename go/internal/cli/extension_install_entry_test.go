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
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func blockPublishedExtensionTransportForTests() {
	defaultPublishedExtensionSource = func() *release.NativeSource {
		panic("default published extension transport constructed in a CLI test")
	}
}

func TestFreshLocalExtensionInstallRequiresConsentBeforeAcquisition(t *testing.T) {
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
	archiveRoot := strings.TrimSuffix(name, ".tar.gz")
	var payload bytes.Buffer
	gz := gzip.NewWriter(&payload)
	tarball := tar.NewWriter(gz)
	assets := []map[string]string{}
	leaves := []string{"tmt-ops", "LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"}
	if requiresCLI != "" {
		leaves = append(leaves, "TMT-USES.json")
	}
	for _, leaf := range leaves {
		body, mode := []byte("private extension fixture"), int64(0644)
		switch leaf {
		case "tmt-ops":
			body, mode = []byte("#!/bin/sh\nexit 49\n"), 0755
		case "TMT-USES.json":
			body = []byte(fmt.Sprintf(`{"version":1,"uses":[],"requiresCli":%q}`, requiresCLI))
		}
		if err := tarball.WriteHeader(&tar.Header{Name: archiveRoot + "/" + leaf, Size: int64(len(body)), Mode: mode}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarball.Write(body); err != nil {
			t.Fatal(err)
		}
		assets = append(assets, map[string]string{"path": leaf})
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
		"releases": []map[string]any{{"app_name": "tmt-ops", "app_version": version, "artifacts": []string{name}}},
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
		{action: "upgrade", flags: []string{"--to=1.2.3", "--unpin"}, errorText: "Select a valid exact version or unpin, not both."},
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
	check("upgrade", installed, installed, true, "--unpin")
	clear := checkReceipt(installed, false, releaseID)
	clearBytes := read(clear)
	const next = "1.2.4-alpha.1"
	check("install", next, next, true)
	winner := checkReceipt(next, false, releaseID)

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
	if err != nil || len(entries) != 4 || !bytes.Equal(read(original), originalBytes) ||
		!bytes.Equal(read(pinned), pinnedBytes) || !bytes.Equal(read(clear), clearBytes) {
		t.Fatalf("previous generations changed or a refused update staged: %v (%v)", entries, err)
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
			if _, err := install.InstallPublishedExtension(t.Context(), "ops", prefix, version, release.NativeAlpha, "1000.0.0", source); err != nil {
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
