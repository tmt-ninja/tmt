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

// TestBindingSuccessHintsOnlyAnInsertedIdentity pins the two meanings apart:
// entry.ownsCreation is bind's past-the-preflight flag (settleCreation, auto
// naming), while the outcome hint follows only an identity this bind
// inserted (native BindResult.created). A repeated bind sets the first and
// not the second (TestTemporaryBindingHintProcess).
func TestBindingSuccessHintsOnlyAnInsertedIdentity(t *testing.T) {
	identity := &core.Identity{ID: "i", Name: "First Agent", CanonicalName: "first agent", Lifetime: core.LifetimeTemporary}
	binding := &core.Binding{ID: "b", PaneID: "%1"}
	if report := bindingSuccess(bindingEntry{identity: identity, binding: binding, ownsCreation: true}); report.created != nil {
		t.Fatalf("a repeated bind would hint: %+v", report.created)
	}
	if report := bindingSuccess(bindingEntry{identity: identity, binding: binding, identityCreated: true}); report.created != identity {
		t.Fatalf("an inserted identity is not hinted: %+v", report.created)
	}
}

// TestFailedAutoLaunchRetiresOnlyAnInsertedIdentity is native run.rs:832:
// an automatic bind that resolved an existing identity (past the preflight,
// nothing inserted) is not retired by a later spawn failure.
func TestFailedAutoLaunchRetiresOnlyAnInsertedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name      string
		autoNamed bool
		entry     bindingEntry
		want      bool
	}{
		{"inserted automatic", true, bindingEntry{ownsCreation: true, identityCreated: true}, true},
		{"resolved automatic", true, bindingEntry{ownsCreation: true}, false},
		{"inserted named", false, bindingEntry{ownsCreation: true, identityCreated: true}, false},
	} {
		if got := retiresFailedAutoLaunch(tc.autoNamed, tc.entry); got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, got, tc.want)
		}
	}
}
