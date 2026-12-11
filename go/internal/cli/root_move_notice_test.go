package cli

import (
	"bytes"
	"testing"
)

// Native tells the user on stderr when a command moved the former default
// data directory (tmt-adapters config/paths.rs :119-123, the paths with
// Rust's Debug). Run 47970902515: native's `extension install --skills`
// printed it and Go printed nothing.
func TestRootMoveNoticeIsNativeSentence(t *testing.T) {
	var out bytes.Buffer
	writeRootMoveNotice(&out, "/h/.config/tmux-team", "/h/.config/tmt")
	want := "tmt: moved Core data directory \"/h/.config/tmux-team\" to \"/h/.config/tmt\"\n"
	if out.String() != want {
		t.Fatalf("%q, want %q", out.String(), want)
	}
	writeRootMoveNotice(nil, "a", "b")
}
