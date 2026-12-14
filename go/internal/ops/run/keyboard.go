package run

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// CSI-u carries modifiers on keys that would otherwise be indistinguishable
// from Enter or Escape. Leave bracketed paste and mouse reports to tui.
func keyboardInput(raw string) (tui.Event, bool) {
	params, ok := strings.CutPrefix(raw, "\x1b[")
	if !ok || !strings.HasSuffix(params, "u") {
		return tui.Event{}, false
	}
	code, mods, hasMods := strings.Cut(strings.TrimSuffix(params, "u"), ";")
	n, err := strconv.ParseUint(code, 10, 32)
	if err != nil || n > utf8.MaxRune || !utf8.ValidRune(rune(n)) {
		return tui.Event{}, false
	}
	var flags tui.KeyModifiers
	if hasMods {
		m, err := strconv.ParseUint(mods, 10, 9)
		if err != nil || m < 1 || m > 256 {
			return tui.Event{}, false
		}
		// CSI-u orders Alt before Control. The board's bitset does not.
		for bit, flag := range [...]tui.KeyModifiers{tui.KeyModShift, tui.KeyModAlt, tui.KeyModControl, tui.KeyModSuper, tui.KeyModHyper, tui.KeyModMeta} {
			if (m-1)&(1<<bit) != 0 {
				flags |= flag
			}
		}
	}
	var key tui.KeyCode
	switch n {
	case 9:
		key.Kind = tui.KeyTab
	case 13:
		key.Kind = tui.KeyEnter
	case 27:
		key.Kind = tui.KeyEsc
	case 127:
		key.Kind = tui.KeyBackspace
	default:
		if !unicode.IsPrint(rune(n)) {
			return tui.Event{}, false
		}
		key = tui.CharKey(rune(n))
	}
	return tui.KeyInputEvent(key, flags), true
}

// A tmux client can request modifyOtherKeys without changing server options.
// Outside tmux the input reader reports a positive keyboard protocol reply.
type keyboardMode struct {
	tmuxShift, enhanced bool
}

func (k keyboardMode) enable() string {
	if k.tmuxShift {
		return "\x1b[>4;1m"
	}
	if k.enhanced {
		return "\x1b[>1u"
	}
	return ""
}

func (k keyboardMode) disable() string {
	if k.tmuxShift {
		return "\x1b[>4;0m"
	}
	if k.enhanced {
		return "\x1b[<1u"
	}
	return ""
}
