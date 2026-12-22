package tui

// EditResult is what a text field did with a clipboard chord. A field never
// touches the clipboard: the caller copies Copied and reads what Paste asks.
type EditResult struct {
	Taken  bool
	Copied string
	Paste  bool
}

// EditChord is key as a text field's clipboard chord. Cmd and Ctrl are the
// same for C, X and V. Alt is included because tmux hands on a Cmd chord
// that a terminal sent it as Alt. Only Cmd-A selects all: Ctrl-A moves to the
// line start, and typing after it must not replace the text.
func EditChord(key KeyEvent) (KeyEvent, bool) {
	mods := key.Modifiers &^ KeyModShift
	if key.Kind == KeyRelease || key.Code.Kind != KeyChar || mods != KeyModControl && mods != KeyModSuper && mods != KeyModAlt {
		return KeyEvent{}, false
	}
	var kind KeyCodeKind
	switch key.Code.Char {
	case 'c', 'C':
		kind = KeyCopy
	case 'x', 'X':
		kind = KeyCut
	case 'v', 'V':
		kind = KeyPasteClipboard
	case 'a', 'A':
		if mods == KeyModControl {
			return KeyEvent{}, false
		}
		kind = KeySelectAll
	default:
		return KeyEvent{}, false
	}
	return KeyEvent{Code: KeyCode{Kind: kind}, Kind: key.Kind, Edit: &EditResult{}}, true
}

// chord answers a clipboard chord. Copy and cut without a selection are not
// taken, so Ctrl-C keeps its other meaning.
func (e *Editor) chord(key KeyEvent) bool {
	result := key.Edit
	if result == nil {
		return false
	}
	switch key.Code.Kind {
	case KeySelectAll:
		e.moveTo(0, false)
		e.moveTo(len(e.text), true)
		e.preferredColumn = nil
	case KeyPasteClipboard:
		result.Paste = true
	default:
		selected := e.Selection()
		if selected.IsEmpty() {
			return false
		}
		result.Copied = e.text[selected.Start:selected.End]
		if key.Code.Kind == KeyCut {
			e.eraseTo(selected.Start)
		}
	}
	result.Taken = true
	return true
}
