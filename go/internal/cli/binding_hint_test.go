package cli

import (
	"bytes"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// TestCreatedIdentityHintMatchesNative pins native skill_reminder.rs
// optional_hint for a bind that created its identity
// (binding_command.rs reminder): the shell-quoted name, nothing for a bind
// that created nothing, and nothing with TMT_HINTS=off.
func TestCreatedIdentityHintMatchesNative(t *testing.T) {
	t.Setenv("TMT_HINTS", "")
	for _, tc := range []struct {
		identity *core.Identity
		want     string
	}{
		{&core.Identity{Name: "First Agent", Lifetime: core.LifetimeTemporary},
			"hint: this temporary identity ends with its pane; keep it with " + flavor.Binary + " identity create -- 'First Agent'; use -s when binding\n"},
		{&core.Identity{Name: "Saved Agent", Lifetime: core.LifetimeSaved},
			"hint: receive work for this saved identity with " + flavor.Binary + " x listen --identity='Saved Agent'\n"},
		{nil, ""},
	} {
		var stderr bytes.Buffer
		writeCreatedIdentityHint(&stderr, tc.identity)
		if stderr.String() != tc.want {
			t.Errorf("hint = %q, want %q", stderr.String(), tc.want)
		}
	}
	t.Setenv("TMT_HINTS", "Off")
	var stderr bytes.Buffer
	writeCreatedIdentityHint(&stderr, &core.Identity{Name: "Quiet", Lifetime: core.LifetimeSaved})
	if stderr.Len() != 0 {
		t.Fatalf("TMT_HINTS=off wrote %q", stderr.String())
	}
}
