package install

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
)

// Native compares a recorded settings path with the provider's as two
// paths, by components (setup/record.rs remember :220, forget :229,
// usage_policy :56, refresh :286 and its whole-entry `entry != expected`
// :292). Go compared them as text, so an entry spelled with a doubled
// separator was neither replaced nor found.
func TestRecordedSettingsAreMatchedByPathComponentsAsNative(t *testing.T) {
	yes := true
	spelled := usage.SetupHookConsent{Driver: "claude", Settings: "/h/.claude//settings.json", Launcher: "/b/./tmt", Usage: &yes}
	plain := usage.SetupHookConsent{Driver: "claude", Settings: "/h/.claude/settings.json", Launcher: "/b/tmt", Usage: &yes}

	record := usage.SetupRecord{Hooks: []usage.SetupHookConsent{spelled}}
	rememberSetupHook(&record, plain, false)
	if len(record.Hooks) != 1 || record.Hooks[0] != plain {
		t.Errorf("remember = %+v; want the one entry replaced", record.Hooks)
	}
	rememberSetupHook(&record, spelled, true)
	if len(record.Hooks) != 0 {
		t.Errorf("forget = %+v; want no entry", record.Hooks)
	}
	if !sameIntegration(spelled, plain) {
		t.Error("the refresh did not find its recorded integration")
	}
	if !sameSetupHook(spelled, plain) {
		t.Error("the refresh read a changed consent where the entry is equal by components")
	}
	other := plain
	other.Settings = "/h/.claude-work/settings.json"
	if sameIntegration(plain, other) || sameSetupHook(plain, other) {
		t.Error("two settings files were taken for one")
	}
}
