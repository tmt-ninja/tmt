package tui

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// IsTerminalLeave recognizes Ctrl-backslash and its unenhanced Ctrl-4
// spelling. A release or Alt-modified key does not leave the terminal.
func IsTerminalLeave(key KeyEvent) bool {
	return key.Kind != KeyRelease && key.Modifiers.Contains(KeyModControl) &&
		!key.Modifiers.Contains(KeyModAlt) && key.Code.Kind == KeyChar &&
		(key.Code.Char == '\\' || key.Code.Char == '4')
}

// TerminalKeyBytes returns the xterm bytes for a key press or repeat.
func TerminalKeyBytes(key KeyEvent, modes vt100.Modes) []byte {
	if key.Kind == KeyRelease {
		return nil
	}
	control := key.Modifiers.Contains(KeyModControl)
	alt := key.Modifiers.Contains(KeyModAlt)
	modifier := 1
	if key.Modifiers.Contains(KeyModShift) {
		modifier++
	}
	if alt {
		modifier += 2
	}
	if control {
		modifier += 4
	}
	if key.Modifiers.Contains(KeyModSuper) {
		// A Cmd chord is never the letter alone; only the keys whose
		// sequence carries modifiers can tell the program about it.
		if key.Code.Kind == KeyChar {
			return nil
		}
		modifier += 8
	}
	cursor := func(letter byte, application bool) []byte {
		switch {
		case modifier != 1:
			return fmt.Appendf(nil, "\x1b[1;%d%c", modifier, letter)
		case application:
			return []byte{0x1b, 'O', letter}
		default:
			return []byte{0x1b, '[', letter}
		}
	}
	tilde := func(number int) []byte {
		if modifier == 1 {
			return fmt.Appendf(nil, "\x1b[%d~", number)
		}
		return fmt.Appendf(nil, "\x1b[%d;%d~", number, modifier)
	}
	var prefix []byte
	if alt {
		prefix = []byte{0x1b}
	}
	switch key.Code.Kind {
	case KeyChar:
		if control {
			b, ok := terminalControlByte(key.Code.Char)
			if ok {
				return append(prefix, b)
			}
			return nil
		}
		return utf8.AppendRune(prefix, key.Code.Char)
	case KeyEnter:
		return append(prefix, '\r')
	case KeyTab:
		return append(prefix, '\t')
	case KeyBackTab:
		return []byte("\x1b[Z")
	case KeyBackspace:
		if control {
			return append(prefix, 8)
		}
		return append(prefix, 127)
	case KeyEsc:
		return append(prefix, 27)
	case KeyUp:
		return cursor('A', modes.ApplicationCursor)
	case KeyDown:
		return cursor('B', modes.ApplicationCursor)
	case KeyRight:
		return cursor('C', modes.ApplicationCursor)
	case KeyLeft:
		return cursor('D', modes.ApplicationCursor)
	case KeyHome:
		return cursor('H', modes.ApplicationCursor)
	case KeyEnd:
		return cursor('F', modes.ApplicationCursor)
	case KeyInsert:
		return tilde(2)
	case KeyDelete:
		return tilde(3)
	case KeyPageUp:
		return tilde(5)
	case KeyPageDown:
		return tilde(6)
	case KeyF:
		switch n := key.Code.F; {
		case 1 <= n && n <= 4:
			return cursor('P'+n-1, true)
		case 5 <= n && n <= 12:
			return tilde([...]int{15, 17, 18, 19, 20, 21, 23, 24}[n-5])
		}
	}
	return nil
}

func terminalControlByte(r rune) (byte, bool) {
	switch {
	case 'a' <= r && r <= 'z':
		return byte(r - 'a' + 1), true
	case 'A' <= r && r <= 'Z':
		return byte(r - 'A' + 1), true
	}
	switch r {
	case ' ', '@', '2':
		return 0, true
	case '[', '3':
		return 27, true
	case '\\', '4':
		return 28, true
	case ']', '5':
		return 29, true
	case '^', '6':
		return 30, true
	case '_', '/', '7':
		return 31, true
	case '?', '8':
		return 127, true
	default:
		return 0, false
	}
}

// TerminalPasteBytes wraps input if the program requested bracketed paste.
// A closing marker in the text cannot end the paste early.
func TerminalPasteBytes(text string, modes vt100.Modes) []byte {
	if modes.BracketedPaste {
		return []byte("\x1b[200~" + strings.ReplaceAll(text, "\x1b[201~", "") + "\x1b[201~")
	}
	text = strings.ReplaceAll(text, "\r\n", "\r")
	return []byte(strings.ReplaceAll(text, "\n", "\r"))
}

// TerminalMouseBytes encodes a mouse event at zero-based screen coordinates
// for the mouse mode the program asked for, or nothing when that mode does
// not report it. Without a mouse mode, a full-screen program gets the wheel
// as arrow keys.
func TerminalMouseBytes(event MouseEvent, column, row uint16, modes vt100.Modes) []byte {
	wheel := event.Kind == MouseScrollUp || event.Kind == MouseScrollDown
	if modes.Mouse == vt100.MouseOff {
		if !wheel || !modes.AlternateScreen {
			return nil
		}
		key := KeyCode{Kind: KeyDown}
		if event.Kind == MouseScrollUp {
			key.Kind = KeyUp
		}
		return bytes.Repeat(TerminalKeyBytes(NewKeyEvent(key, KeyModNone), modes), 3)
	}
	button := [...]uint16{MouseLeft: 0, MouseMiddle: 1, MouseRight: 2}[event.Button]
	needs := vt100.MousePressRelease
	switch event.Kind {
	case MouseDown:
		needs = vt100.MousePress
	case MouseUp:
	case MouseDrag:
		button, needs = button+32, vt100.MouseButtonMotion
	case MouseMoved:
		button, needs = 35, vt100.MouseAnyMotion
	case MouseScrollUp:
		button = 64
	case MouseScrollDown:
		button = 65
	case MouseScrollLeft:
		button = 66
	case MouseScrollRight:
		button = 67
	}
	if modes.Mouse < needs {
		return nil
	}
	final := byte('M')
	if event.Kind == MouseUp {
		// Only SGR says which button went up.
		if final = 'm'; modes.MouseEncoding != vt100.MouseSGR {
			button = 3
		}
	}
	// Press-only reporting has no modifiers.
	if modes.Mouse != vt100.MousePress {
		for _, each := range [...]struct {
			flag KeyModifiers
			bit  uint16
		}{{KeyModShift, 4}, {KeyModAlt, 8}, {KeyModControl, 16}} {
			if event.Modifiers.Contains(each.flag) {
				button += each.bit
			}
		}
	}
	x := uint16(min(int(column)+1, 65535))
	y := uint16(min(int(row)+1, 65535))
	switch modes.MouseEncoding {
	case vt100.MouseSGR:
		return fmt.Appendf(nil, "\x1b[<%d;%d;%d%c", button, x, y, final)
	case vt100.MouseUTF8:
		out := []byte("\x1b[M")
		for _, value := range [...]uint16{32 + button, 32 + x, 32 + y} {
			if !utf8.ValidRune(rune(value)) {
				return nil
			}
			out = utf8.AppendRune(out, rune(value))
		}
		return out
	default:
		if x > 223 || y > 223 {
			return nil
		}
		return []byte{27, '[', 'M', byte(32 + button), byte(32 + x), byte(32 + y)}
	}
}
