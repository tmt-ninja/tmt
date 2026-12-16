package settings

import (
	"os"
	"path/filepath"
	"testing"
)

const fixtureMember = "10000000-0000-4000-8000-000000000001"
const fixtureSetter = "20000000-0000-4000-8000-000000000001"

func TestGlobalSettingsPreserveMemberAndUnknownSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "digest.toml")
	original := "# user comment\ndefault = '30m'\nflushCount = 5\nfuture = 'keep'\n\n" +
		"[members." + fixtureMember + "]\nmode = '5m'\nsetAtMs = 1\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	wait, count := uint64(90_000), uint64(3)
	afterAuto := "# user comment\ndefault = \"auto\"\nflushCount = 5\nfuture = 'keep'\n" +
		"defaultSetAtMs = 7\ndefaultSetByIdentityId = \"" + fixtureSetter + "\"\nmaxWait = \"90s\"\nmaxCount = 3\n\n" +
		"[members." + fixtureMember + "]\nmode = '5m'\nsetAtMs = 1\n"
	for _, step := range []struct {
		name, want  string
		edit        GlobalEdit
		enabled     bool
		defaultMode string
	}{
		{"auto", afterAuto, GlobalEdit{Mode: "auto", Setter: fixtureSetter, AtMs: 7, MaxWaitMs: &wait, MaxCount: &count}, true, "auto"},
		{"off", "# user comment\ndefault = \"auto\"\nflushCount = 5\nfuture = 'keep'\n" +
			"defaultSetAtMs = 7\ndefaultSetByIdentityId = \"" + fixtureSetter + "\"\nmaxWait = \"90s\"\nmaxCount = 3\nenabled = false\n\n" +
			"[members." + fixtureMember + "]\nmode = '5m'\nsetAtMs = 1\n", GlobalEdit{Mode: "off"}, false, "auto"},
		{"on", afterAuto, GlobalEdit{Mode: "on"}, true, "auto"},
		{"duration with no setter", "# user comment\ndefault = \"20m\"\nflushCount = 5\nfuture = 'keep'\n" +
			"defaultSetAtMs = 8\nmaxWait = \"90s\"\nmaxCount = 3\n\n" +
			"[members." + fixtureMember + "]\nmode = '5m'\nsetAtMs = 1\n", GlobalEdit{Mode: "20m", AtMs: 8}, true, "20m"},
	} {
		t.Run(step.name, func(t *testing.T) {
			cfg, failure := SaveGlobal(t.Context(), path, step.edit)
			if failure != nil || cfg != (Config{Default: step.defaultMode, Enabled: step.enabled, FlushCount: 5}) {
				t.Fatalf("save = %+v, %+v", cfg, failure)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != step.want {
				t.Fatalf("persisted report = %s, %v; want %s", data, err, step.want)
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != ".digest.toml.lock" || entries[1].Name() != "digest.toml" {
		t.Fatalf("unexpected state files: %v, %v", entries, err)
	}
}

func TestGlobalSettingsRejectInvalidConfigurationBeforeLock(t *testing.T) {
	for _, invalid := range []string{
		"flushCount = 0\n",
		"defaultSetByIdentityId = 'worker'\n",
		"defaultSetAtMs = 9007199254740992\n",
		"members = { worker = { mode = 'off' } }\n",
		"[members." + fixtureMember + "]\nmode = 'off'\nmaxCount = 2\n",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "digest.toml")
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, failure := SaveGlobal(t.Context(), path, GlobalEdit{Mode: "off"}); failure == nil || failure.Code != "DIGEST_SETTINGS_INVALID" {
			t.Errorf("invalid configuration %q: %+v", invalid, failure)
		}
		current, err := os.ReadFile(path)
		if err != nil || string(current) != invalid {
			t.Fatalf("malformed file changed: %q, %v", current, err)
		}
		if _, err := os.Stat(filepath.Join(dir, ".digest.toml.lock")); !os.IsNotExist(err) {
			t.Fatalf("invalid configuration created lock: %v", err)
		}
	}
}

func TestGlobalSettingsKeepAbsentAndExistingNoOpsWhileUsingTheNativeLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "digest.toml")
	cfg, failure := SaveGlobal(t.Context(), path, GlobalEdit{Mode: "on"})
	if failure != nil || !cfg.Enabled {
		t.Fatalf("enable absent settings = %+v, %v", cfg, failure)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("no-op created settings: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, ".digest.toml.lock"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("native lock missing or wrong mode: %v, %v", info, err)
	}
	if err := os.WriteFile(path, []byte("default = '30m'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, failure := SaveGlobal(t.Context(), path, GlobalEdit{Mode: "on"}); failure != nil {
		t.Fatal(failure)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || after.Mode().Perm() != before.Mode().Perm() {
		t.Fatalf("no-op replaced existing settings: %v", err)
	}
	if _, failure := SaveGlobal(t.Context(), path, GlobalEdit{Mode: "off"}); failure != nil {
		t.Fatal(failure)
	}
	afterChange, err := os.Stat(path)
	if err != nil || afterChange.Mode().Perm() != 0600 {
		t.Fatalf("changed settings did not publish native mode 0600: %v, %v", afterChange, err)
	}
}

func TestGlobalSettingsCreatePrivateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "settings")
	if _, failure := SaveGlobal(t.Context(), filepath.Join(dir, "digest.toml"), GlobalEdit{Mode: "off"}); failure != nil {
		t.Fatal(failure)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0700 {
		t.Fatalf("directory mode %o", mode)
	}
}
