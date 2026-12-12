package ops

import (
	"os"
	"testing"
)

func TestSetDriverKeyWritesTheSlotAndTheHostJumpThenClearsIt(t *testing.T) {
	config, err := configAt(t, "theme = \"dark\"\n")
	if err != nil {
		t.Fatal(err)
	}
	jump := "swap right"
	key := &DriverKey{Key: "M-x", Action: KeyAction{Kind: KeyCommand, Command: []string{"tmt", "ops"}}}
	if err := config.SetDriverKey(KeyTmux, "lead", key, &jump); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(config.path)
	want := "theme = \"dark\"\n\n[tmux]\nlead = \"M-x\"\nlead_prefix = false\nlead_action = \"command\"\nlead_command = [\"tmt\", \"ops\"]\n\n[bind]\n\n[bind.tmux]\nz = \"swap right\"\n"
	if string(raw) != want {
		t.Fatalf("ops.toml =\n%s\nwant\n%s", raw, want)
	}
	keys, err := config.DriverKeys(KeyTmux)
	if err != nil || keys.Lead == nil || keys.Lead.Key != "M-x" {
		t.Fatalf("keys %+v %v", keys, err)
	}
	if err := config.SetDriverKey(KeyTmux, "lead", nil, nil); err != nil {
		t.Fatal(err)
	}
	if keys, _ := config.DriverKeys(KeyTmux); keys.Lead != nil {
		t.Fatalf("cleared lead = %+v", keys.Lead)
	}
	if err := config.SetDriverKey(KeyHosted, "back", nil, nil); err == nil || err.Message != "Choose a return key for the hosted terminal." {
		t.Fatalf("hosted back clear = %v", err)
	}
}
