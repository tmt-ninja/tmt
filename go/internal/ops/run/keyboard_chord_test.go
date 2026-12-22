package run

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The bytes Rex 1.0.1 sends in the kitty keyboard mode, and the longer forms
// the protocol allows for the same keys.
func TestKeyboardInputKeepsCmdEventTypesAndAlternateCodes(t *testing.T) {
	for raw, want := range map[string]tui.KeyEvent{
		"\x1b[99;9u":      {Code: tui.CharKey('c'), Modifiers: tui.KeyModSuper},
		"\x1b[118;9u":     {Code: tui.CharKey('v'), Modifiers: tui.KeyModSuper},
		"\x1b[120;9u":     {Code: tui.CharKey('x'), Modifiers: tui.KeyModSuper},
		"\x1b[97;9u":      {Code: tui.CharKey('a'), Modifiers: tui.KeyModSuper},
		"\x1b[99;5u":      {Code: tui.CharKey('c'), Modifiers: tui.KeyModControl},
		"\x1b[99;5:1u":    {Code: tui.CharKey('c'), Modifiers: tui.KeyModControl},
		"\x1b[99:67;5:2u": {Code: tui.CharKey('c'), Modifiers: tui.KeyModControl, Kind: tui.KeyRepeat},
		"\x1b[99;5:3u":    {Code: tui.CharKey('c'), Modifiers: tui.KeyModControl, Kind: tui.KeyRelease},
		"\x1b[27u":        {Code: tui.KeyCode{Kind: tui.KeyEsc}},
	} {
		event, ok := keyboardInput(raw)
		if !ok || event.Kind != tui.EventKey || event.Key != want {
			t.Errorf("%q = %+v, %v, want %+v", raw, event.Key, ok, want)
		}
	}
	for _, raw := range []string{"\x1b[99;5:9u", "\x1b[99;0u", "\x1b[;5u"} {
		if event, ok := keyboardInput(raw); ok {
			t.Errorf("%q = %+v", raw, event)
		}
	}
}
