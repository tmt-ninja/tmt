package cli

import (
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/output"
)

// TestRefusedRootReachesEachFamilysDiscoveryPoint pins the families that do
// their own checks before native ConfigPaths::discover: each still reports
// those checks first, then the refusal at its own discovery point, and never
// receives a root. Every other family is refused in execute.
func TestRefusedRootReachesEachFamilysDiscoveryPoint(t *testing.T) {
	refused := &output.Failure{Code: "SENTINEL_REFUSAL", Message: "refused", Status: 1}
	missingRoleFile := filepath.Join(t.TempDir(), "absent-role.md")
	// No caller locators: an implicit caller is IDENTITY_REQUIRED.
	app := application{}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"x", "ls", "--json"}, "IDENTITY_REQUIRED"},
		{[]string{"x", "ls", "--identity", "Someone", "--json"}, "SENTINEL_REFUSAL"},
		{[]string{"x", "flow", "--json"}, "SENTINEL_REFUSAL"},
		{[]string{"inbox", "--json"}, "IDENTITY_REQUIRED"},
		{[]string{"inbox", "--identity", "Someone", "--json"}, "SENTINEL_REFUSAL"},
		{[]string{"notes", "path", "--json"}, "IDENTITY_REQUIRED"},
		{[]string{"notes", "path", "--identity", "Someone", "--json"}, "SENTINEL_REFUSAL"},
		// profile_command.rs:114 role_input: set's input is read before the
		// identity and discovery (a missing source is a parse-time usage
		// error, parser.rs:1054-1057, so a missing file is what reaches here).
		{[]string{"role", "set", "--file", missingRoleFile, "--json"}, "ROLE_FILE_ERROR"},
		{[]string{"role", "set", "Lead", "--json"}, "IDENTITY_REQUIRED"},
		{[]string{"role", "show", "--identity", "Someone", "--json"}, "SENTINEL_REFUSAL"},
		{[]string{"preamble", "--json"}, "SENTINEL_REFUSAL"},
	} {
		inv, failure := parse(tc.args)
		if failure != nil {
			t.Fatalf("%v: %v", tc.args, failure)
		}
		report, deferred := app.runRefusedRoot(t.Context(), inv, refused, nil)
		got, ok := report.(*output.Failure)
		if !deferred || !ok || got.Code != tc.want {
			t.Errorf("%v = %#v, deferred=%t; want %s", tc.args, report, deferred, tc.want)
		}
	}
	for _, args := range [][]string{{"talk", "Someone", "hi", "--json"}, {"ls", "--json"}, {"tick", "status", "--json"}} {
		inv, failure := parse(args)
		if failure != nil {
			t.Fatalf("%v: %v", args, failure)
		}
		if report, deferred := app.runRefusedRoot(t.Context(), inv, refused, nil); deferred {
			t.Errorf("%v deferred its refusal: %#v", args, report)
		}
	}
}
