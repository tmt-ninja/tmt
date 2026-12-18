package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestGuidedExtensionWriterMatchesNativeInstalledRows(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (setup): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	goFixture := prepareGuidedExtensionWriterFixture(t)
	before := snapshotInstallFixture(t, goFixture.prefix)
	app := application{extensionAcquire: unexpectedGuidedAcquisition(t)}
	runGo := func(want int, args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if status := app.run(t.Context(), args, &stdout, &stderr); status != want || stderr.Len() != 0 {
			t.Fatalf("Go %v: exit=%d stdout=%q stderr=%q", args, status, &stdout, &stderr)
		}
		return stdout.Bytes()
	}
	unchanged := snapshotInstallFixture(t, goFixture.world)
	const refusal = `{"error":{"code":"SETUP_CONSENT_REQUIRED","message":"` + guidedSetupConsentRefusal + `"}}` + "\n"
	if got := runGo(1, "setup", "--json"); string(got) != refusal {
		t.Fatalf("Go consent refusal = %q", got)
	}
	if after := snapshotInstallFixture(t, goFixture.world); !reflect.DeepEqual(unchanged, after) {
		t.Fatal("Go consent refusal changed the private namespace")
	}
	applied := runGo(0, "setup", "--yes", "--json")
	if !bytes.Contains(applied, []byte(`"applied":true`)) {
		t.Fatalf("Go setup did not report application: %s", applied)
	}
	goFixture.checkSettlement(t, before)
	unchanged = snapshotInstallFixture(t, goFixture.world)
	current := runGo(0, "setup", "--json")
	if !bytes.Contains(current, []byte(`"applied":false`)) {
		t.Fatalf("Go setup did not report current: %s", current)
	}
	if after := snapshotInstallFixture(t, goFixture.world); !reflect.DeepEqual(unchanged, after) {
		t.Fatal("Go replay changed the current private namespace")
	}
}

func TestGuidedExtensionWriterKeepsInvalidOrDriftedRelease(t *testing.T) {
	fixture := prepareGuidedExtensionWriterFixture(t)
	app := application{extensionAcquire: unexpectedGuidedAcquisition(t)}
	ops := install.ReadExtensionInstallation(fixture.prefix, "ops", Version).SelectedRelease()
	path := filepath.Join(fixture.prefix, "lib", "tmt-ops", "current", "receipt.json")
	receipt, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(receipt, []byte("1.2.3-alpha.4"), []byte("1.2.3-alpha.5"), 1)
	if bytes.Equal(changed, receipt) {
		t.Fatal("missing fixture version in receipt")
	}
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if current := install.ReadExtensionInstallation(fixture.prefix, "ops", Version); current.Version == nil {
		t.Fatalf("replacement receipt should verify on its own: %+v", current)
	}
	before := snapshotInstallFixture(t, fixture.world)
	out := finishGuidedExtensionProduct(fixture.root, fixture.env["HOME"], fixture.prefix, "ops", ops, false)
	if out.failure == nil || out.failure.Code != "EXTENSION_INSTALLATION_INVALID" ||
		!strings.Contains(out.failure.Message, "changed") {
		t.Fatalf("stale selection result = %+v", out.failure)
	}
	if after := snapshotInstallFixture(t, fixture.world); !reflect.DeepEqual(before, after) {
		t.Fatal("stale release selection changed the private fixture")
	}

	if err := os.Remove(filepath.Join(fixture.prefix, "bin", "tmt-colab")); err != nil {
		t.Fatal(err)
	}
	before = snapshotInstallFixture(t, fixture.world)
	out = app.applyGuidedExtensionProduct(t.Context(), fixture.root, fixture.env["HOME"], fixture.prefix, "colab", nil)
	if out.failure == nil || out.failure.Code != "EXTENSION_INSTALLATION_INVALID" ||
		!strings.Contains(out.failure.Message, "Finish removal with: tmt extension rm colab --yes") {
		t.Fatalf("partial release result = %+v", out.failure)
	}
	if after := snapshotInstallFixture(t, fixture.world); !reflect.DeepEqual(before, after) {
		t.Fatal("partial release preview changed the private fixture")
	}
}

func TestGuidedExtensionWriterUsesOrdinaryAlphaAcquisition(t *testing.T) {
	if flavor.Trial {
		t.Skip("trial does not publish extensions")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	homeDir := env["HOME"]
	root := home.Root{Dir: filepath.Join(homeDir, "core")}
	prefix := filepath.Join(homeDir, ".local")
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-ops-" + target + ".tar.gz"
	const version = "1.2.3-alpha.4"
	manifest, archive := privateExtensionArchive(t, "ops", name, target, version, "")
	calls := 0
	app := application{extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, gotTarget string,
		observe func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
		calls++
		if product != "ops" || channel != release.NativeAlpha || exact != "" || gotTarget != target || checks.SkipVerification != nil {
			t.Fatalf("guided acquisition product=%s channel=%s exact=%q target=%s", product, channel, exact, gotTarget)
		}
		if observe == nil {
			t.Fatal("guided fresh acquisition lost its observer")
		}
		observe(release.NativeProgress{Kind: "selected", Version: version, ArchiveBytes: uint64(len(archive))})
		evidence := release.NativeReleaseEvidence{Channel: channel, Version: version, ReleaseID: 1, Target: target, ArchiveName: name,
			ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
		return evidence, checks.Verify(evidence, manifest, archive)
	}}
	var events []string
	observe := func(event release.NativeProgress) { events = append(events, event.Kind) }
	out := app.applyGuidedExtensionProduct(t.Context(), root, homeDir, prefix, "ops", observe)
	if out.failure != nil || calls != 1 || !reflect.DeepEqual(events, []string{"selected", "activating", "activated"}) || out.payload.get("changed") != true || out.payload.get("version") != version {
		t.Fatalf("fresh result = %+v, calls=%d, failure=%v", out.payload, calls, out.failure)
	}
	before := snapshotInstallFixture(t, world)
	events = nil
	out = app.applyGuidedExtensionProduct(t.Context(), root, homeDir, prefix, "ops", observe)
	if out.failure != nil || calls != 1 || len(events) != 0 || out.payload.get("changed") != false {
		t.Fatalf("settled result = %+v, calls=%d, failure=%v", out.payload, calls, out.failure)
	}
	if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("already-current guided product changed the private fixture")
	}
}

type guidedExtensionWriterFixture struct {
	world, prefix string
	root          home.Root
	env           map[string]string
}

func prepareGuidedExtensionWriterFixture(t *testing.T) guidedExtensionWriterFixture {
	t.Helper()
	if flavor.Trial {
		t.Skip("private release fixture requires ordinary publication")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	prefix := filepath.Join(env["HOME"], ".local")
	root := home.Root{Dir: filepath.Join(env["HOME"], "core")}
	setPairedInstallFixtureRoot(env, root.Dir, false)
	for _, name := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "all_proxy"} {
		env[name] = "http://127.0.0.1:1"
	}
	env["NO_PROXY"], env["no_proxy"] = "", ""
	for key, value := range env {
		t.Setenv(key, value)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(env["CODEX_HOME"], 0700))
	fake := []byte("#!/bin/sh\n: > " + install.ExtensionCommandWord(filepath.Join(world, "unexpected-extension-exec")) + "\nexit 97\n")
	for _, name := range []string{"tmt", flavor.Binary} {
		must(os.WriteFile(filepath.Join(env["PATH"], name), fake, 0700))
	}
	for _, product := range officialExtensions[1:] {
		binary := "tmt-" + product.name
		writeExtensionPlanRelease(t, prefix, product.name, binary, "", fake)
		must(os.WriteFile(filepath.Join(prefix, "lib", binary, "install.lock"), nil, 0600))
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-ops-" + target + ".tar.gz"
	manifest, archive := privateExtensionArchive(t, "ops", name, target, "1.2.3-alpha.4", "", map[string]string{
		"skills/example/SKILL.md": "private bundled skill",
	})
	manifestPath, archivePath := filepath.Join(world, "manifest.json"), filepath.Join(world, name)
	must(os.WriteFile(manifestPath, manifest, 0600))
	must(os.WriteFile(archivePath, archive, 0600))
	_, err = install.InstallLocalExtension(t.Context(), "ops", prefix, archivePath, manifestPath, release.NativeAlpha, Version, nil)
	must(err)
	for _, product := range officialExtensions {
		if current := install.ReadExtensionInstallation(prefix, product.name, Version); current.Version == nil {
			t.Fatalf("native oracle requires a preinstalled %s fixture: %+v", product.name, current)
		}
	}
	return guidedExtensionWriterFixture{world: world, prefix: prefix, root: root, env: env}
}

func (f guidedExtensionWriterFixture) checkSettlement(t *testing.T, before map[string]installFixtureEntry) {
	t.Helper()
	if after := snapshotInstallFixture(t, f.prefix); !reflect.DeepEqual(before, after) {
		t.Fatal("skill repair changed an existing release or receipt")
	}
	path := filepath.Join(f.env["HOME"], ".agents", "skills", "example", "SKILL.md")
	if body, err := os.ReadFile(path); err != nil || string(body) != "private bundled skill" {
		t.Fatalf("published skill = %q (%v)", body, err)
	}
	if _, err := os.Lstat(filepath.Join(f.world, "unexpected-extension-exec")); !os.IsNotExist(err) {
		t.Fatalf("an extension command ran during guided setup: %v", err)
	}
}

func unexpectedGuidedAcquisition(t *testing.T) release.ExtensionArchiveAcquirer {
	return func(context.Context, string, release.NativeChannel, string, string, func(release.NativeProgress),
		release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
		t.Fatal("installed or invalid guided product attempted acquisition")
		return release.NativeReleaseEvidence{}, nil
	}
}
