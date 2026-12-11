package launchopts

import (
	"slices"
	"testing"
)

func TestScriptedKeepsLiteralArgumentsIncludingNonUTF8(t *testing.T) {
	original := []string{"/script", string([]byte{0xff})}
	if got, err := Scripted(slices.Clone(original)); err != nil || !slices.Equal(got, original) {
		t.Fatalf("Scripted = %q (%v)", got, err)
	}
	unknown := []string{"--unknown", "/cli", "/scenario", "/report"}
	if got, err := Scripted(slices.Clone(unknown)); err != nil || !slices.Equal(got, unknown) {
		t.Fatalf("unknown arguments = %q (%v)", got, err)
	}
}

func TestScriptedRefusesMalformedManagedOptions(t *testing.T) {
	for _, raw := range [][]string{
		{"--no-daemon", "--add-dir"},
		{"--no-daemon", "--add-dir", "relative", "/cli", "/scenario", "/report"},
		{"/script", "--settings", "{"},
		{"/script", "--settings", "[]"},
		{"/script", "-c", "hooks=["},
		{"/script", "-c", "model='wrong'"},
	} {
		if got, err := Scripted(raw); err == nil {
			t.Errorf("%q accepted as %q", raw, got)
		}
	}
}

func TestScriptedDropsManagedCodexOptionsWithOrWithoutHooksAndListen(t *testing.T) {
	for _, listen := range []bool{false, true} {
		for _, hooks := range []bool{false, true} {
			for _, root := range []bool{false, true} {
				original := []string{"/cli", "/scenario", "/report"}
				if listen {
					original = append(original, "--listen")
				}
				args := []string{"--no-daemon"}
				if root {
					args = append(args, "--add-dir", "/private-state")
				}
				args = append(args, original...)
				if hooks {
					args = append(args, "-c", "hooks={Stop=[]}")
				}
				if got, err := Scripted(args); err != nil || !slices.Equal(got, original) {
					t.Errorf("listen=%t hooks=%t root=%t: %q (%v)", listen, hooks, root, got, err)
				}
			}
		}
	}
	if got, err := Scripted([]string{"/script", "--settings", `{"hooks":{}}`}); err != nil || !slices.Equal(got, []string{"/script"}) {
		t.Fatalf("settings = %q (%v)", got, err)
	}
}
