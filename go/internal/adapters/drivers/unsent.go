package drivers

import (
	"slices"
	"strings"
)

// inputMarks begin the input line of Claude and Codex, "!" that of a shell command.
var inputMarks = []string{"❯", "›", "!"}

// Unsent is the text that a person typed and did not send, read from a screen of
// Claude or Codex. Faint text is the tool's own hint. From a screen without its
// colours a hint may be taken for a person's text.
func Unsent(screen string) string {
	lines := strings.Split(strings.TrimRight(withoutFaint(screen), " \t\r\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(strings.ReplaceAll(line, "\u00a0", " "))
	}
	// Both tools draw the input line between two rules, with their status below.
	end := -1
	for i, line := range slices.Backward(lines) {
		if len(line) < 10 || strings.Trim(line, "─") != "" {
			continue
		}
		if end > i+1 {
			if text, ok := typed(lines[i+1 : end]); ok {
				return text
			}
		}
		end = i
	}
	// An older Codex draws none.
	for i, line := range slices.Backward(lines) {
		if i < len(lines)-12 {
			break
		}
		if !strings.HasPrefix(line, "›") && !strings.HasPrefix(line, "❯") {
			continue
		}
		rest := lines[i:]
		if blank := slices.Index(rest, ""); blank > 0 {
			rest = rest[:blank]
		}
		text, _ := typed(rest)
		return text
	}
	return ""
}

func typed(lines []string) (string, bool) {
	for _, mark := range inputMarks {
		first, found := strings.CutPrefix(lines[0], mark)
		if !found || first != "" && first[0] != ' ' {
			continue
		}
		text := strings.TrimSpace(first + " " + strings.Join(lines[1:], " "))
		if text == "Ask Codex to do anything" {
			text = ""
		}
		return text, true
	}
	return "", false
}

// withoutFaint removes faint text and then every colour.
func withoutFaint(screen string) string {
	var text strings.Builder
	faint, from := false, 0
	for _, at := range screenSGR.FindAllStringIndex(screen, -1) {
		if !faint {
			text.WriteString(screen[from:at[0]])
		} else {
			// Lines keep their places.
			text.WriteString(strings.Repeat("\n", strings.Count(screen[from:at[0]], "\n")))
		}
		from = at[1]
		codes := strings.Split(screen[at[0]+2:at[1]-1], ";")
		for i := 0; i < len(codes); i++ {
			switch codes[i] {
			case "", "0", "22":
				faint = false
			case "2":
				faint = true
			case "38", "48", "58":
				// A colour: "5" and its number, or "2" and three.
				if i+1 < len(codes) && codes[i+1] == "5" {
					i += 2
				} else {
					i += 4
				}
			}
		}
	}
	if !faint {
		text.WriteString(screen[from:])
	}
	return text.String()
}
