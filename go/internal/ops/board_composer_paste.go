package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Paste into the Talk composer (app.rs paste, composer.rs paste_shell,
// composer/paste.rs label): a ! script edits as text, a long paste folds
// under a chip, anything else is inserted as typed.

// pasteThreshold: a paste over 500 characters or 10 lines folds.
const pasteThresholdChars, pasteThresholdLines = 500, 10

func pasteCounts(text string) (chars, lines int) {
	if text != "" {
		lines = 1
	}
	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		switch runes[index] {
		case '\r':
			lines++
			if index+1 < len(runes) && runes[index+1] == '\n' {
				index++
			}
		case '\n':
			lines++
		}
	}
	if strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\r") {
		lines--
	}
	return len(runes), lines
}

// groupedNumber is 12,345.
func groupedNumber(value int) string {
	raw := strconv.Itoa(value)
	var out strings.Builder
	for index, digit := range raw {
		if index > 0 && (len(raw)-index)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(digit)
	}
	return out.String()
}

// pasteLabel is the chip a long paste folds under, or "" for a short one.
func pasteLabel(text string) string {
	chars, lines := pasteCounts(text)
	switch {
	case lines > pasteThresholdLines:
		return "⧉ Pasted · " + groupedNumber(lines) + " lines"
	case chars > pasteThresholdChars:
		return "⧉ Pasted · " + groupedNumber(chars) + " chars"
	}
	return ""
}

// pasteShell edits a ! script's text; it reports false when the draft is
// not a script, else the refusal notice or "".
func pasteShell(editor *tui.Editor, pasted string) (string, bool) {
	draft := editor.String()
	_, _, wasShell := shellPrefix(draft)
	_, _, pastedShell := shellPrefix(pasted)
	if !wasShell && !(strings.TrimSpace(draft) == "" && pastedShell) {
		return "", false
	}
	// A script's line break may come as CR from tmux or an xterm (#7446).
	text := strings.ReplaceAll(strings.ReplaceAll(pasted, "\r\n", "\n"), "\r", "\n")
	selection := editor.Selection()
	candidate := draft[:selection.Start] + text + draft[selection.End:]
	_, command, ok := shellPrefix(candidate)
	if !ok {
		return "", false
	}
	if len(command) > ptyprotocol.CommandLimit {
		return "Pasted command exceeds 4,096 bytes; the draft is unchanged.", true
	}
	if _, ok := ptyprotocol.Script(command); !ok {
		return "Paste a script without hidden or control characters; the draft is unchanged.", true
	}
	editor.Insert(text, len(candidate))
	return "", true
}

// talkPaste is app.rs paste for the open Talk input.
func (a *boardApp) talkPaste(text string) {
	input := a.input
	defer a.updateMentions()
	if notice, handled := pasteShell(&input.text, text); handled {
		if notice != "" {
			a.say(notice)
		}
		return
	}
	if a.dropFiles(text) {
		return
	}
	inserted := false
	if label := pasteLabel(text); label != "" {
		if input.draftKey != nil {
			label += " ×"
		}
		inserted = input.text.InsertFolded(text, label, messageLimit)
	} else {
		inserted = input.text.Insert(text, messageLimit)
	}
	if !inserted {
		a.say("Paste exceeds " + strconv.Itoa(messageLimit) + " bytes; draft unchanged.")
	}
}
