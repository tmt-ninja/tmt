package cli

import (
	"strings"
	"testing"
)

// TestDriftEligibilityMatchesNative pins native skill_reminder.rs
// eligible_for_drift through the real parser: JSON, help, completion,
// launch, installation and the identity and binding commands never inspect
// drift, nor do main.rs's early returns (providers show, workspace
// snapshots, discover, the guarded add); ordinary human commands do.
func TestDriftEligibilityMatchesNative(t *testing.T) {
	for args, want := range map[string]bool{
		"config show":     true,
		"talk Peer hello": true,
		"add %1 Peer --expect " + strings.Repeat("a", 64): false,
		"providers show":                false,
		"discover":                      false,
		"workspace ls":                  false,
		"config show --json":            false,
		"help":                          false,
		"completion bash":               false,
		"run Worker /bin/true":          false,
		"install claude":                false,
		"setup":                         false,
		"identity create Saved":         false,
		"name Worker":                   false,
		"add %1 Worker":                 false,
		"whoami":                        false,
		"unbind":                        false,
		"rm Worker":                     false,
		"mv Worker Other":               false,
		"ls":                            false,
		"__native-refresh-integrations": false,
		// ExtensionInstall is not in native's exclusion list (the external
		// Extension dispatch is another variant).
		"extension install ops":        true,
		"extension upgrade ops":        true,
		"extension rm ops":             true,
		"extension install ops --json": false,
	} {
		inv, failure := parse(strings.Fields(args))
		if failure != nil {
			t.Fatalf("parse %q: %+v", args, failure)
		}
		if got := driftEligible(inv); got != want {
			t.Errorf("driftEligible(%q) = %v, want %v", args, got, want)
		}
	}
}
