package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestReadSetupRecordKeepsLauncherAndExistingConsent(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "state")}
	path := filepath.Join(root.Dir, "setup-record.json")
	settings := filepath.Join(world, "fake-codex", "hooks.json")
	launcher := filepath.Join(world, "bin", "tmt")
	empty, err := ReadSetupRecord(root)
	if err != nil || len(empty.Hooks) != 0 || len(empty.PerLaunch) != 0 {
		t.Fatalf("absent setup record: %+v (%v)", empty, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("read provisioned absent root: %v", err)
	}
	if !SettingsAllowed(root, "codex", settings) || PerLaunchAllowed(root, "pi") {
		t.Fatal("absent setup record changed existing consent policy")
	}
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	document := map[string]any{
		"version": 1,
		"hooks": []map[string]any{
			{"driver": "codex", "settings": settings, "launcher": launcher, "usage": false},
			{"driver": "claude", "settings": filepath.Join(world, "fake-claude", "settings.json"), "launcher": launcher},
		},
		"perLaunch": []map[string]any{{"driver": "pi", "usage": true}},
	}
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadSetupRecord(root)
	if err != nil || len(got.Hooks) != 2 || len(got.PerLaunch) != 1 {
		t.Fatalf("setup read: %+v (%v)", got, err)
	}
	// The record is read sorted, as native reads it (setup/record.rs
	// read_document :175): the claude entry comes before the codex one.
	codex := got.Hooks[1]
	if codex.Driver != "codex" || codex.Settings != settings || codex.Launcher != launcher ||
		codex.Usage == nil || *codex.Usage || got.Hooks[0].Driver != "claude" || got.Hooks[0].Usage != nil {
		t.Fatalf("hook evidence = %+v", got.Hooks)
	}
	if SettingsAllowed(root, "codex", settings) || !SettingsAllowed(root, "codex", settings+".other") || !PerLaunchAllowed(root, "pi") {
		t.Fatal("setup record changed exact opt-out or per-launch approval")
	}
	if current, err := os.ReadFile(path); err != nil || string(current) != string(body) {
		t.Fatalf("read altered setup record: %q (%v)", current, err)
	}
}

func TestReadSetupRecordRefusesMalformedAndLinkedRecords(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "state")}
	path := filepath.Join(root.Dir, "setup-record.json")
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	refused := func() {
		t.Helper()
		if _, err := ReadSetupRecord(root); err == nil {
			t.Fatal("record should be refused")
		}
		if SettingsAllowed(root, "codex", "/fake/hooks.json") || PerLaunchAllowed(root, "pi") {
			t.Fatal("malformed state granted consent")
		}
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"hooks":null}`), 0600); err != nil {
		t.Fatal(err)
	}
	refused()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(world, "external")
	if err := os.WriteFile(external, []byte(`{"version":1,"hooks":[],"perLaunch":[{"driver":"pi","usage":true}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, path); err != nil {
		t.Fatal(err)
	}
	refused()
}
