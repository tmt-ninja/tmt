//go:build nativecompat && trial

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestTrialUpgradePreservesEveryPrivateInstallEntry(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (extension rm, extension upgrade, extension install --skills, upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	prefix := filepath.Join(world, "prefix")
	namespace := filepath.Join(prefix, "lib", "tmt")
	id := "8faaf368-2d20-4720-aa0f-7731aa7dbf54"
	releaseDir := filepath.Join(namespace, "releases", id)
	executable := filepath.Join(releaseDir, "tmt")
	launcher := filepath.Join(prefix, "bin", "tmt")
	for path, body := range map[string]string{
		executable: "private native binary sentinel",
		filepath.Join(prefix, "lib", "tmux-team", "releases", id, "receipt.json"): "private former release sentinel",
		filepath.Join(releaseDir, "receipt.json"):                                 "private native receipt sentinel",
		filepath.Join(releaseDir, "LICENSE"):                                      "private license",
		filepath.Join(namespace, "install.lock"):                                  "private installation lock",
		filepath.Join(namespace, "releases", ".candidate", "dist-manifest.json"):  "private staged manifest",
		filepath.Join(namespace, "releases", ".candidate", "archive.tar.gz"):      "private staged archive",
		filepath.Join(env["TMT_HOME"], "setup-record.json"):                       "private setup record sentinel",
		filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json"):                  `{"hooks":{},"private":true}`,
		filepath.Join(env["CODEX_HOME"], "hooks.json"):                            `{"hooks":{},"private":true}`,
		filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills", "tmt", "SKILL.md"):      "private skill sentinel",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(launcher), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", id), filepath.Join(namespace, "current")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "lib", "tmt", "current", "tmt"), launcher); err != nil {
		t.Fatal(err)
	}
	temp := filepath.Join(world, "staging")
	if err := os.Mkdir(temp, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", temp)
	before := snapshotInstallFixture(t, world)

	// Invalid sentinel bytes cannot reach release acquisition if the guard
	// regresses. The required trial refusal must precede installation checks.
	app := application{
		hookFlusherExecutable: launcher,
		upgradeRunner: extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			panic("trial launched an upgrade worker")
		}),
		upgradeSource: fixtureCoreUpgradeSource{
			metadata: func() (release.NativeUpgradeMetadata, error) { panic("trial read Core metadata") },
			acquire:  func() (release.NativeCandidate, error) { panic("trial acquired a Core release") },
		},
	}
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"extension", "rm", "ops", "--prefix", filepath.Join(world, "remove-absent"), "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "upgrade", "ops", "--prefix", filepath.Join(world, "upgrade-absent"), "--unpin", "--yes", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"extension", "install", "ops", "--prefix", filepath.Join(world, "published-absent"), "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "install", "ops", "--prefix", prefix, "--to", "1.2.3", "--channel", "stable", "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "install", "ops", "--prefix", prefix, "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "install", "colab", "--repair", "--prefix", filepath.Join(world, "absent"), "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "install", "colab", "--repair", "--prefix", filepath.Join(world, "absent"), "--archive", filepath.Join(world, "private.tar.gz"), "--manifest", filepath.Join(world, "manifest.json"), "--channel", "alpha", "--skills", "--yes", "--json"}, "USAGE_ERROR"},
		{[]string{"extension", "install", "colab", "--repair", "--prefix", filepath.Join(world, "absent"), "--archive", filepath.Join(world, "private.tar.gz"), "--manifest", filepath.Join(world, "manifest.json"), "--skills", "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"upgrade", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"upgrade", "--channel", "pr42", "--allow-schema-ahead", "--yes", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"update", "--yes", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-install", "--handoff-version", "3", "--probe", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"__native-install", "--handoff-version", "3", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"__native-install", "--archive", filepath.Join(world, "missing.tar.gz"), "--manifest", filepath.Join(world, "missing.json"), "--prefix", filepath.Join(world, "offline-absent"), "--channel", "stable", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"__native-install", "--product", "ops", "--archive", filepath.Join(world, "missing.tar.gz"), "--manifest", filepath.Join(world, "missing.json"), "--prefix", filepath.Join(world, "offline-ops-absent"), "--channel", "stable", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"__native-refresh-integrations", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-refresh-skills", "--managed", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-refresh-skills", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-upgrade-extensions", "--json"}, "USAGE_ERROR"},
		{[]string{"__native-upgrade-extensions", "--plan", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-upgrade-extensions", "--yes", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-upgrade-extensions", "--plan", "--progress", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-upgrade-extensions", "--yes", "--progress", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-upgrade-extensions", "--complete", "--plan", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-upgrade-extensions", "--complete", "--yes", "--progress", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
	} {
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), tc.args, &stdout, &stderr)
		var report struct {
			Error struct{ Code, Message string }
		}
		err := json.Unmarshal(stdout.Bytes(), &report)
		message := "installed native tmt executable directly"
		if tc.code == "USAGE_ERROR" {
			message = "the argument '--repair' cannot be used with '--channel <channel>'"
			if tc.args[0] == "__native-upgrade-extensions" {
				message = "the following required arguments were not provided:\n  --plan\n  --yes"
			}
		}
		if status != 1 || stderr.Len() != 0 || err != nil || report.Error.Code != tc.code ||
			!strings.Contains(report.Error.Message, message) {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q, decode %v", tc.args, status, &stdout, &stderr, err)
		}
		if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
			t.Fatalf("%v changed the private install or provider inventory, bytes, modes or links", tc.args)
		}
	}
}
