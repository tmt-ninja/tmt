//go:build darwin || linux

package usage

import (
	"reflect"
	"testing"
)

// Native setup/record.rs read_document sorts and deduplicates what it READS
// (:175-176 the hooks, :206-207 the per-launch choices), by the derived
// order of its records: driver, then the settings and launcher paths by
// their components, then usage with none before false before true. Go
// returned the file's order and its repeats; only an update sorted them.
func TestSetupRecordIsReadSortedAndDeduplicatedAsNative(t *testing.T) {
	no, yes := false, true
	record, ok := decodeSetupRecord([]byte(`{"version":1,"hooks":[
		{"driver":"codex","settings":"/h/.codex/hooks.json","launcher":"/b/tmt","usage":true},
		{"driver":"claude","settings":"/h/.claude-work/settings.json","launcher":"/b/tmt"},
		{"driver":"claude","settings":"/h/.claude/settings.json","launcher":"/b/tmt","usage":false},
		{"driver":"codex","settings":"/h/.codex/hooks.json","launcher":"/b/tmt","usage":true},
		{"driver":"claude","settings":"/h/.claude//settings.json","launcher":"/b/./tmt","usage":false}
	],"perLaunch":[{"driver":"pi","usage":true},{"driver":"agy","usage":false},{"driver":"pi","usage":true}]}`))
	if !ok {
		t.Fatal("the record was refused")
	}
	// "/h/.claude/x" is before "/h/.claude-work/x" by components; the
	// entry spelled with a doubled separator equals the one before it
	// (PathBuf equality is by components) and the first of the two stays.
	wantHooks := []SetupHookConsent{
		{Driver: "claude", Settings: "/h/.claude/settings.json", Launcher: "/b/tmt", Usage: &no},
		{Driver: "claude", Settings: "/h/.claude-work/settings.json", Launcher: "/b/tmt"},
		{Driver: "codex", Settings: "/h/.codex/hooks.json", Launcher: "/b/tmt", Usage: &yes},
	}
	if !reflect.DeepEqual(record.Hooks, wantHooks) {
		t.Errorf("hooks as read\n   got %+v\n  want %+v", record.Hooks, wantHooks)
	}
	wantLaunch := []SetupLaunchConsent{{Driver: "agy", Usage: false}, {Driver: "pi", Usage: true}}
	if !reflect.DeepEqual(record.PerLaunch, wantLaunch) {
		t.Errorf("per-launch as read\n   got %+v\n  want %+v", record.PerLaunch, wantLaunch)
	}
}

// Native usage_opted_out (setup/record.rs :66-70) finds the entry by
// `entry.settings == settings`, two paths compared by components.
func TestSettingsOptOutIsFoundByPathComponentsAsNative(t *testing.T) {
	no := false
	record := SetupRecord{Hooks: []SetupHookConsent{{Driver: "claude", Settings: "/h/.claude//settings.json", Launcher: "/b/tmt", Usage: &no}}}
	if settingsAllowed(record, nil, "claude", "/h/.claude/settings.json") {
		t.Error("an opt-out recorded with a doubled separator was not found")
	}
	if !settingsAllowed(record, nil, "claude", "/h/.claude-work/settings.json") {
		t.Error("another settings file took the opt-out")
	}
}
