package cli

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native skill_reminder.rs works_with_hosts (:101-127) behind main.rs's
// early returns.
func TestDriverHintEligibilityMatchesNative(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"whoami"}, true},
		{[]string{"ls"}, true},
		{[]string{"talk", "peer", "hello"}, true},
		{[]string{"run", "claude"}, true},
		{[]string{"install"}, true},
		{[]string{"add", "%1", "worker"}, true},
		{[]string{"__allowance", "claude"}, true},
		{[]string{"__flush", "x"}, false},
		{[]string{"whoami", "--json"}, false},
		{[]string{"driver", "ls"}, false},
		{[]string{"extension", "ls"}, true},
		{[]string{"extension", "hooks", "ls"}, true},
		// ExtensionInstall: these three return before root resolution and
		// reach the hint through presentPostamble.
		{[]string{"extension", "install", "ops"}, true},
		{[]string{"extension", "upgrade", "ops"}, true},
		{[]string{"extension", "rm", "ops"}, true},
		{[]string{"extension", "install", "ops", "--json"}, false},
		{[]string{"mcp", "--identity", "worker"}, false},
		{[]string{"api"}, false},
		{[]string{"completion", "zsh"}, false},
		{[]string{"providers", "show"}, false},
		{[]string{"discover"}, false},
		{[]string{"workspace", "show"}, false},
		{[]string{"add", "%1", "worker", "--expect", "0000000000000000000000000000000000000000000000000000000000000000"}, false},
	} {
		inv, failure := parse(tc.args)
		if failure != nil {
			t.Fatalf("%v: %v", tc.args, failure)
		}
		if got := driverHintEligible(inv); got != tc.want {
			t.Errorf("%v eligible = %v, want %v", tc.args, got, tc.want)
		}
	}
	// The schema exporter's grammar differs by flavor (its arguments are
	// required only where it exists), so its row does not go through parse.
	if driverHintEligible(invocation{path: []string{"__native-schema"}}) {
		t.Error("__native-schema is eligible")
	}
}

// Native skill_reminder.rs driver_hint (:146-160).
func TestDriverHintNeedsAnUnapprovedHerdrPane(t *testing.T) {
	hint, place, ok := driverHint("herdr", "Herdr", "w1:p1", "/run/herdr.sock", false)
	if want := "Herdr panes need the Herdr driver: " + flavor.Binary + " driver install herdr"; !ok || hint != want || place != "/run/herdr.sock w1:p1" {
		t.Fatalf("hint = %q at %q (%v)", hint, place, ok)
	}
	for _, tc := range []struct {
		pane, socket string
		approved     bool
	}{{"", "/s", false}, {"w1:p1", "", false}, {"w1:p1", "/s", true}} {
		if _, _, ok := driverHint("herdr", "Herdr", tc.pane, tc.socket, tc.approved); ok {
			t.Errorf("%+v: hinted", tc)
		}
	}
}
