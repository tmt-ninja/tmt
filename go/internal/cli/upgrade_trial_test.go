//go:build nativecompat && trial

package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTrialUpgradePreservesEveryPrivateInstallEntry(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	prefix := filepath.Join(world, "prefix")
	namespace := filepath.Join(prefix, "lib", "tmt")
	id := "8faaf368-2d20-4720-aa0f-7731aa7dbf54"
	release := filepath.Join(namespace, "releases", id)
	executable := filepath.Join(release, "tmt")
	launcher := filepath.Join(prefix, "bin", "tmt")
	for path, body := range map[string]string{
		executable:                               "private native binary sentinel",
		filepath.Join(release, "receipt.json"):   "private native receipt sentinel",
		filepath.Join(release, "LICENSE"):        "private license",
		filepath.Join(namespace, "install.lock"): "private installation lock",
		filepath.Join(namespace, "releases", ".candidate", "dist-manifest.json"): "private staged manifest",
		filepath.Join(namespace, "releases", ".candidate", "archive.tar.gz"):     "private staged archive",
		filepath.Join(env["TMT_HOME"], "setup-record.json"):                      "private setup record sentinel",
		filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json"):                 `{"hooks":{},"private":true}`,
		filepath.Join(env["CODEX_HOME"], "hooks.json"):                           `{"hooks":{},"private":true}`,
		filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills", "tmt", "SKILL.md"):     "private skill sentinel",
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
	before := snapshotTrialInstall(t, world)

	// Invalid sentinel bytes cannot reach release acquisition if the guard
	// regresses. The required trial refusal must precede installation checks.
	app := application{hookFlusherExecutable: launcher}
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"extension", "upgrade", "ops", "--prefix", filepath.Join(world, "upgrade-absent"), "--unpin", "--yes", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"extension", "install", "ops", "--prefix", filepath.Join(world, "published-absent"), "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "install", "ops", "--prefix", prefix, "--to", "1.2.3", "--channel", "stable", "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "install", "ops", "--prefix", prefix, "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "install", "colab", "--repair", "--prefix", filepath.Join(world, "absent"), "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"extension", "install", "colab", "--repair", "--prefix", filepath.Join(world, "absent"), "--archive", filepath.Join(world, "private.tar.gz"), "--manifest", filepath.Join(world, "manifest.json"), "--channel", "alpha", "--skills", "--yes", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"upgrade", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"update", "--yes", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-install", "--handoff-version", "3", "--probe", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"__native-install", "--handoff-version", "3", "--json"}, "NATIVE_INSTALL_TRIAL_REFUSED"},
		{[]string{"__native-refresh-integrations", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-refresh-skills", "--managed", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-refresh-skills", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
		{[]string{"__native-upgrade-extensions", "--json"}, "NATIVE_UPGRADE_TRIAL_REFUSED"},
	} {
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), tc.args, &stdout, &stderr)
		var report struct {
			Error struct{ Code, Message string }
		}
		err := json.Unmarshal(stdout.Bytes(), &report)
		if status != 1 || stderr.Len() != 0 || err != nil || report.Error.Code != tc.code ||
			!strings.Contains(report.Error.Message, "installed native tmt executable directly") {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q, decode %v", tc.args, status, &stdout, &stderr, err)
		}
		if after := snapshotTrialInstall(t, world); !reflect.DeepEqual(before, after) {
			t.Fatalf("%v changed the private install or provider inventory, bytes, modes or links", tc.args)
		}
	}
}

type trialInstallEntry struct {
	mode fs.FileMode
	body string
}

func snapshotTrialInstall(t *testing.T, world string) map[string]trialInstallEntry {
	t.Helper()
	entries := make(map[string]trialInstallEntry)
	err := filepath.WalkDir(world, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		snapshot := trialInstallEntry{mode: info.Mode()}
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
