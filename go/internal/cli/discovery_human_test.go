package cli

import (
	"bytes"
	"testing"
)

// Native's human `ls --detected` line is "{:?} on {:?}: {}" with the socket a
// serde_json Value (tmt-cli discovery_command.rs :331-338), and a Value's
// Debug names its variant (serde_json value/mod.rs :178-184): String("...")
// for a path and Null for none.
func TestDiscoveryHumanLinePrintsTheSocketAsNative(t *testing.T) {
	socket := "/tmp/tmux-501/default"
	var out bytes.Buffer
	err := discoveryReport{Sources: []discoverySource{
		{Host: "tmux", Socket: &socket, Status: "ok"}, {Host: "herdr", Status: "unknown"},
	}}.Human(&out)
	want := "\"tmux\" on String(\"/tmp/tmux-501/default\"): ok\n\"herdr\" on Null: unknown\n"
	if err != nil || out.String() != want {
		t.Fatalf("%q (%v), want %q", out.String(), err, want)
	}
}
