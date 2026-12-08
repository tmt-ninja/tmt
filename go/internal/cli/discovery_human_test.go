package cli

import (
	"bytes"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/output"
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

// Rust's Debug of a str is not Go's %q: NUL is \0, another control or
// unprintable character is \u{hex}, and a printable non-ASCII letter stays.
func TestRustDebugStringEscapesAsRust(t *testing.T) {
	text := "a" + string(rune(9)) + string(rune(0x1b)) + string(rune(0)) + string(rune(0xe9)) + string(rune(0xad)) + `"` + `\` + string(rune(0x7f))
	want := `"a\t\u{1b}\0` + string(rune(0xe9)) + `\u{ad}\"\\\u{7f}"`
	if got := output.RustDebug(text); got != want {
		t.Fatalf("%s, want %s", got, want)
	}
	socket := "/tmp/a" + string(rune(0x1b)) + "b"
	var out bytes.Buffer
	_ = discoveryReport{Sources: []discoverySource{{Host: "h" + string(rune(7)), Socket: &socket, Status: "ok"}}}.Human(&out)
	if out.String() != `"h\u{7}" on String("/tmp/a\u{1b}b"): ok`+"\n" {
		t.Fatalf("%q", out.String())
	}
}
