package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestEventNamesFollowTheNativeBindingNames(t *testing.T) {
	for _, each := range []struct {
		key  tui.KeyEvent
		name string
	}{
		{tui.NewKeyEvent(tui.CharKey('x'), tui.KeyModNone), "x"},
		{tui.NewKeyEvent(tui.CharKey('X'), tui.KeyModShift), "X"},
		{tui.NewKeyEvent(tui.CharKey('R'), tui.KeyModControl|tui.KeyModShift), "ctrl-r"},
		{tui.NewKeyEvent(tui.CharKey('g'), tui.KeyModControl), "ctrl-g"},
		{tui.NewKeyEvent(tui.CharKey(' '), tui.KeyModNone), "space"},
		{tui.NewKeyEvent(tui.KeyCode{Kind: tui.KeyTab}, tui.KeyModShift), "backtab"},
		{tui.NewKeyEvent(tui.KeyCode{Kind: tui.KeyUp}, tui.KeyModShift), "shift-up"},
		{tui.NewKeyEvent(tui.CharKey('B'), tui.KeyModAlt|tui.KeyModShift), "alt-shift-b"},
		{tui.NewKeyEvent(tui.FKey(5), tui.KeyModNone), "f5"},
	} {
		if got, ok := eventName(each.key); !ok || got != each.name {
			t.Errorf("%+v: %q, want %q", each.key, got, each.name)
		}
	}
	if _, ok := eventName(tui.NewKeyEvent(tui.CharKey('x'), tui.KeyModMeta)); ok {
		t.Error("meta keys have no name")
	}
}
