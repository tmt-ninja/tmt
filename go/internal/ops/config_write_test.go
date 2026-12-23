package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateMeMovesTheNameIntoCoreAndClearsTheKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ops.toml")
	os.WriteFile(path, []byte("# Ops settings\nme = \"ben\"\nme_id = \""+departWorker+"\"\n\n[squad.a]\nlayout = \"team\"\n"), 0o640)
	config, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "calls")
	core := fakeTMT(t, `printf '%s\n' "$*" >> `+calls+`
case "$1:$2" in
  config:show) printf '{"sources":{"user":{"name":"default"}}}\n' ;;
  identity:show) [ "$3" = ben ] && printf '{"identity":{"id":"id-ben","name":"ben"}}\n' || { printf '%s\n' '{"error":{"code":"NAME_NOT_FOUND","message":"no"}}'; exit 1; } ;;
  identity:meta) case "$3" in list) printf '{"metadata":{}}\n' ;; *) printf '{}\n' ;; esac ;;
  config:set) printf '{}\n' ;;
  *) exit 2 ;;
esac`)
	if err := MigrateMe(core, config); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(calls)
	for _, want := range []string{"identity show " + departWorker, "identity show ben", "identity meta set user true --identity id-ben", "config set user.name ben --global"} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("missing %q in\n%s", want, log)
		}
	}
	if body, _ := os.ReadFile(path); string(body) != "\n[squad.a]\nlayout = \"team\"\n" {
		t.Fatalf("%q", body)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	if name, _ := config.Me(); name != "" {
		t.Fatal("config still reads me")
	}
}

// Only the user may record who they are. An agent's command goes on and leaves
// the legacy name for the user's next one.
func TestMigrateMeLeavesTheNameToTheUser(t *testing.T) {
	for _, refused := range []string{"identity:meta", "config:set"} {
		path := filepath.Join(t.TempDir(), "ops.toml")
		os.WriteFile(path, []byte("me = \"ben\"\n"), 0o600)
		config, err := ReadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		core := fakeTMT(t, `if [ "$1:$2:$3" != identity:meta:list ] && [ "$1:$2" = `+refused+` ]; then
  printf '%s\n' '{"error":{"code":"HUMAN_REQUIRED","message":"Only the user."}}'; exit 5
fi
case "$1:$2" in
  config:show) printf '{"sources":{"user":{"name":"default"}}}\n' ;;
  identity:show) printf '{"identity":{"id":"id-ben","name":"ben"}}\n' ;;
  identity:meta) printf '{"metadata":{}}\n' ;;
  *) exit 2 ;;
esac`)
		if err := MigrateMe(core, config); err != nil {
			t.Fatalf("%s: %+v", refused, err)
		}
		if body, _ := os.ReadFile(path); string(body) != "me = \"ben\"\n" {
			t.Fatalf("%s: the name was dropped: %q", refused, body)
		}
	}
}

func TestConfigWriteRefusesAFileChangedSinceItWasRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ops.toml")
	os.WriteFile(path, []byte("me = \"ben\"\n"), 0o600)
	config, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte("me = \"ben\"\n# edited\n"), 0o600)
	if err := config.ClearMe(); err == nil || err.Code != "SQUAD_CONFIG_CHANGED" || err.Message != path+" changed while squad was running; retry." {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(path); string(body) != "me = \"ben\"\n# edited\n" {
		t.Fatalf("%q", body)
	}
}

// The first write of a missing ops.toml creates its directory private to the
// owner, as Digest's settings directory is (#7923).
func TestConfigWriteCreatesAPrivateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "settings")
	config, err := ReadConfig(filepath.Join(dir, "ops.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.SetSetting(nil, "opener", `["firefox"]`); err != nil {
		t.Fatal(err)
	}
	info, statErr := os.Stat(dir)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Fatalf("directory mode %o, want 700", mode)
	}
}
