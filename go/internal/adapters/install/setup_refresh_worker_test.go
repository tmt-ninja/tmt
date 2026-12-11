package install

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func testRecordedIntegrationWorker(t *testing.T, active, superseded string) {
	t.Helper()
	worker := func(executable string, root home.Root) []byte {
		result := invokeNativeManagedFixture(t, executable, root.Dir, "__native-refresh-integrations", "--json")
		if result.ExitCode != 0 || len(result.Stderr) != 0 {
			t.Fatalf("integration worker exit %d: %s %s", result.ExitCode, result.Stdout, result.Stderr)
		}
		return result.Stdout
	}
	run := func(executable, old string) []string {
		t.Helper()
		world := integrationPlanFixture(t)
		root := home.Root{Dir: filepath.Join(world, "state")}
		empty := worker(executable, root)
		if string(empty) != "{\"integrations\":[],\"error\":null}\n" {
			t.Fatalf("empty integration report = %s", empty)
		}
		if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
			t.Fatalf("empty integration refresh provisioned a root: %v", err)
		}
		entry := usage.SetupHookConsent{
			Driver: "claude", Settings: filepath.Join(world, "fake-claude", "settings.json"),
			Launcher: filepath.Join(world, "launcher", "tmt"),
		}
		missing := usage.SetupHookConsent{
			Driver: "codex", Settings: filepath.Join(world, "missing-codex", "hooks.json"),
			Launcher: entry.Launcher,
		}
		before, _, err := planSetupDocument([]byte(`{"opaque":1e999}`), entry.Driver, entry.Launcher, false, true)
		if err != nil {
			t.Fatal(err)
		}
		writeIntegrationFixture(t, entry.Settings, before)
		written := writeIntegrationRecord(t, root, entry, missing)
		if old != "" {
			body := worker(old, root)
			var refusal IntegrationRefreshReport
			if err := json.Unmarshal(body, &refusal); err != nil || len(refusal.Integrations) != 0 ||
				refusal.Error == nil || refusal.Error.Reason != "refresh_unavailable" {
				t.Fatalf("superseded integration worker = %s, %v", body, err)
			}
			assertIntegrationFixture(t, entry.Settings, before)
			assertIntegrationFixture(t, filepath.Join(root.Dir, setupRecordName), written)
		}
		provider := guidanceProvider{directory: filepath.Join(filepath.Dir(entry.Settings), "skills")}
		mod, err := claudeAllowanceMod(provider)
		if err != nil {
			t.Fatal(err)
		}
		if err := mod.publish(modAbsent); err != nil {
			t.Fatal(err)
		}

		updated, replay := worker(executable, root), worker(executable, root)
		var report IntegrationRefreshReport
		if err := json.Unmarshal(updated, &report); err != nil || report.Error != nil ||
			len(report.Integrations) != 2 || report.Integrations[0].Status != "updated" ||
			report.Integrations[1].Reason != "missing_settings" {
			t.Fatalf("updated integrations = %s, %v", updated, err)
		}
		if err := json.Unmarshal(replay, &report); err != nil || report.Error != nil ||
			len(report.Integrations) != 2 || report.Integrations[0].Status != "unchanged" ||
			report.Integrations[1].Reason != "missing_settings" {
			t.Fatalf("replayed integrations = %s, %v", replay, err)
		}
		consent, err := usage.ReadSetupRecord(root)
		if err != nil || len(consent.Hooks) != 2 || consent.Hooks[0].Usage == nil || *consent.Hooks[0].Usage {
			t.Fatalf("legacy usage after integration refresh = %+v, %v", consent, err)
		}
		for _, path := range []string{mod.target, filepath.Dir(missing.Settings)} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("refresh recreated an unapproved entry %s: %v", path, err)
			}
		}
		after, err := os.ReadFile(entry.Settings)
		if err != nil || !strings.Contains(string(after), `"Stop"`) || !strings.Contains(string(after), "1e999") {
			t.Fatalf("refreshed settings = %s, %v", after, err)
		}
		return []string{
			strings.ReplaceAll(string(updated), world, "<fixture>"),
			strings.ReplaceAll(string(replay), world, "<fixture>"),
			strings.ReplaceAll(string(after), world, "<fixture>"),
		}
	}
	got := run(active, superseded)
	if oracle := os.Getenv("TMT_GO_PARITY_NATIVE"); oracle != "" && flavor.NativeCompatible {
		want := run(managedIntegrationOracle(t, oracle), "")
		if !slices.Equal(got, want) {
			t.Fatalf("private managed integration reports/settings differ\nGo: %q\nRust: %q", got, want)
		}
	}
}

func managedIntegrationOracle(t *testing.T, source string) string {
	t.Helper()
	prefix := integrationPlanFixture(t)
	id := "8faaf368-2d20-4720-aa4c-7731aa7bfb15"
	namespace := filepath.Join(prefix, "lib", "tmt")
	dir := filepath.Join(namespace, "releases", id)
	executable := filepath.Join(dir, "tmt")
	digests := map[string]string{}
	binary, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"tmt": binary, "LICENSE": []byte("private fixture"),
		"NATIVE-INSTALL.md": []byte("private fixture"), "THIRD-PARTY-NOTICES.txt": []byte("private fixture"),
	} {
		writeIntegrationFixture(t, filepath.Join(dir, name), body)
		digests[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	if err := os.Chmod(executable, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(prefix, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", id), filepath.Join(namespace, "current")); err != nil {
		t.Fatal(err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported native fixture target")
	}
	receipt := nativeInstallReceipt{
		SchemaVersion: 1, ReleaseID: id, Prefix: prefix, Version: "1.2.3-alpha.5", Channel: release.NativeAlpha,
		PinnedVersion: []byte("null"), Archive: "tmt-cli-" + target + ".tar.gz", ArchiveSHA256: strings.Repeat("a", 64),
		Target: target, Source: []byte(`"local-archive"`), FileSHA256: digests,
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	writeIntegrationFixture(t, filepath.Join(dir, nativeReceiptName), body)
	return executable
}
