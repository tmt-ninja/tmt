package core

import (
	"strings"
	"testing"
)

// Native session.rs a_plain_program_name_is_a_bounded_basename_without_arguments_or_controls.
func TestPlainProgramNameMatchesNative(t *testing.T) {
	for argv0, want := range map[string]string{
		"/bin/zsh": "zsh", "htop": "htop", "/opt/tool/": "tool", "ev\x1bil": "evil",
		strings.Repeat("x", 100): strings.Repeat("x", 64), "/": "", "\a": "",
	} {
		got := PlainProgramName(argv0)
		if want == "" && got != nil || want != "" && (got == nil || *got != want) {
			t.Fatalf("PlainProgramName(%q) = %v; want %q", argv0, got, want)
		}
	}
}
