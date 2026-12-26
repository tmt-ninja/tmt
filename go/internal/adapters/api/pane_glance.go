package api

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A glance reads what any agent's terminal shows a person right now: the
// status line above its prompt and an open choice menu. It knows terminal
// conventions, not providers or versions, so one reader serves every driver.

const (
	glanceMaxBody    = 24
	glanceMaxOptions = 16
	glanceMaxText    = 400
)

type paneGlance struct {
	// Phase is compacting, working or menu; empty when the screen says nothing.
	Phase  string    `json:"phase"`
	Status string    `json:"status,omitempty"`
	Menu   *paneMenu `json:"menu,omitempty"`
	// Mark changes when a working screen shows anything new. Its timers and
	// what stands below the status line do not count.
	Mark string `json:"mark,omitempty"`
	// Asks is what the agent's screen asks before its first conversation:
	// "sign-in" or "trust"; empty when it asks neither or cannot be told.
	Asks string `json:"asks,omitempty"`
}

type paneMenu struct {
	Scope    string `json:"scope,omitempty"`
	tabOrder bool
	// ID names the question and its options, not the cursor or the checks.
	ID      string       `json:"id"`
	State   string       `json:"state"`
	Title   string       `json:"title"`
	Tabs    string       `json:"tabs,omitempty"`
	Body    []string     `json:"body"`
	Options []paneOption `json:"options"`
	Hint    string       `json:"hint"`
	// Cut: this may not be the whole request. Its start is not on the screen,
	// or a part of it was dropped or shortened here.
	Cut bool `json:"cut,omitempty"`
}

// cancels: the menu itself says that Escape closes it.
func (m *paneMenu) cancels() bool { return glanceCancel.MatchString(m.Hint) }

type paneOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Cursor      bool   `json:"cursor,omitempty"`
	// Check is on or off for an option that toggles.
	Check string `json:"check,omitempty"`
	// Text: the option takes a typed answer.
	Text bool `json:"text,omitempty"`
}

var (
	glanceEscape = regexp.MustCompile(`\x1b\[[0-9;:?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][0-9A-B]`)
	glanceOption = regexp.MustCompile(`^(\s*)([❯›>]\s*)?(\d{1,2})\.\s+(\S.*)$`)
	glanceButton = regexp.MustCompile(`^\s*([❯›>]\s*)?(Submit|Next|Submit answers|Cancel)$`)
	glanceCheck  = regexp.MustCompile(`^(?:\[([ xX✔✓])\]|([☐☑☒]))\s*`)
	glanceHint   = regexp.MustCompile(`(?i)\besc(?:ape)? to (?:cancel|go back|exit|skip|close|reject)|\benter to (?:select|confirm|submit|continue|approve)|to navigate`)
	glanceCancel = regexp.MustCompile(`(?i)\besc(?:ape)? to `)
	glanceTimer  = regexp.MustCompile(`(?:\b\d+(?:\.\d+)?(?:ms|s|m|h)\b\s*)+`)
	glanceStatus = regexp.MustCompile(`^[✻✽✶✳✢·•∗*⠁-⣿◦]\s*(\S.*)$`)
	glanceLive   = regexp.MustCompile(`…(?:\s*\(.*\)?.*)?$|esc to interrupt`)
	glanceTyped  = regexp.MustCompile(`(?i)^(?:type something|other\b|type (?:your|an) )`)
	glanceBullet = regexp.MustCompile(`^\s*[⏺●•✻✶✳✢⎿]`)
)

// glanceTrust and glanceSignIn are what the providers' first screens ask before
// a conversation can start. They are read only while none is recorded, so an
// agent that writes about these words is not one that waits at them.
var (
	glanceTrust  = regexp.MustCompile(`(?i)\btrust (?:the (?:files|contents) (?:in|of)|this (?:folder|directory|project|workspace))|\bor one you trust\b`)
	glanceSignIn = regexp.MustCompile(`(?i)\bselect login method\b|\b(?:sign|log)(?:ing)? in (?:with|via|using|to continue)\b|` +
		`\buse the url below to sign in\b|\bpaste code here\b|\bhow would you like to authenticate\b`)
)

// glanceStart reads a screen on which no conversation has started.
func glanceStart(screen string) string {
	lines, _ := glanceLines(screen)
	screen = strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
	trust, signIn := glanceTrust.MatchString(screen), glanceSignIn.MatchString(screen)
	switch {
	case trust && !signIn:
		return "trust"
	case signIn && !trust:
		return "sign-in"
	}
	return ""
}

// glanceLines also says which lines lost something that may be a part of their text.
func glanceLines(screen string) (lines []string, short []bool) {
	screen = strings.ReplaceAll(glanceEscape.ReplaceAllString(screen, ""), "\r", "")
	lines = strings.Split(screen, "\n")
	short = make([]bool, len(lines))
	for i, line := range lines {
		line = strings.ReplaceAll(line, "\u00a0", " ")
		full := line
		line = strings.TrimRight(line, " \t│┃|")
		short[i] = strings.Contains(full[len(line):], "|")
		if trimmed := strings.TrimLeft(line, " "); strings.HasPrefix(trimmed, "│") {
			line = " " + strings.TrimPrefix(trimmed, "│")
		}
		// A preview box to the right of the options is not part of a label.
		if at := strings.IndexAny(line, "┌╭│└╰├"); at > 0 && strings.HasSuffix(line[:at], "  ") {
			line, short[i] = strings.TrimRight(line[:at], " "), true
		}
		lines[i] = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, line)
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines, short
}

func glanceRule(line string) bool {
	line = strings.TrimSpace(line)
	return utf8.RuneCountInString(line) >= 3 && strings.Trim(line, "─━═╌┄-▔▁╭╮╰╯") == ""
}

func glanceCap(text string) string {
	runes := []rune(text)
	if len(runes) > glanceMaxText {
		return string(runes[:glanceMaxText-1]) + "…"
	}
	return text
}

func glancePane(screen string) paneGlance {
	lines, short := glanceLines(screen)
	if scoped := permissionMenu(lines); scoped != nil {
		return paneGlance{Phase: "menu", Menu: scoped}
	}
	if menu := glanceMenu(lines, short); menu != nil {
		return paneGlance{Phase: "menu", Menu: menu}
	}
	for i, seen := len(lines)-1, 0; i >= 0 && seen < 14; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		seen++
		match := glanceStatus.FindStringSubmatch(line)
		if match == nil || !glanceLive.MatchString(match[1]) {
			continue
		}
		phase := "working"
		if strings.Contains(strings.ToLower(match[1]), "compact") {
			phase = "compacting"
		}
		seen := sha256.Sum256([]byte(strings.Join(append(slices.Clone(lines[:i]), glanceTimer.ReplaceAllString(match[1], "")), "\n")))
		return paneGlance{Phase: phase, Status: glanceCap(match[1]), Mark: hex.EncodeToString(seen[:8])}
	}
	return paneGlance{}
}

// glanceMenu finds the one open menu at the end of the screen: numbered
// options, exactly one of them under the cursor, and below them a line that
// says which keys answer. A numbered list in a prompt or a reply has no such line.
func glanceMenu(lines []string, short []bool) *paneMenu {
	hint := -1
	for i, seen := len(lines)-1, 0; i >= 0 && seen < 8; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		seen++
		if glanceOption.MatchString(lines[i]) {
			break
		}
		if glanceHint.MatchString(lines[i]) {
			hint = i
			break
		}
	}
	if hint < 0 {
		return nil
	}
	first, expected := -1, 0
	for i := hint - 1; i >= 0; i-- {
		match := glanceOption.FindStringSubmatch(lines[i])
		if match == nil {
			if first >= 0 && (glanceBullet.MatchString(lines[i]) || hint-i > 60) {
				break
			}
			continue
		}
		number, _ := strconv.Atoi(match[3])
		if first >= 0 && number != expected-1 {
			break
		}
		first, expected = i, number
		if number == 1 {
			break
		}
	}
	if first < 0 {
		return nil
	}
	menu := &paneMenu{Hint: glanceCap(strings.TrimSpace(lines[hint])), Body: []string{}, Options: []paneOption{}}
	cursors := 0
	for i := first; i < hint; i++ {
		line := lines[i]
		if match := glanceOption.FindStringSubmatch(line); match != nil {
			option := paneOption{Label: strings.TrimSpace(match[4]), Cursor: match[2] != ""}
			if check := glanceCheck.FindStringSubmatch(option.Label); check != nil {
				option.Label, option.Check = strings.TrimSpace(option.Label[len(check[0]):]), "on"
				if check[1] == " " || check[2] == "☐" {
					option.Check = "off"
				}
			}
			option.Text = glanceTyped.MatchString(option.Label)
			menu.Options = append(menu.Options, option)
		} else if match := glanceButton.FindStringSubmatch(line); match != nil {
			menu.Options = append(menu.Options, paneOption{Label: match[2], Cursor: match[1] != ""})
		} else if text := strings.TrimSpace(line); text != "" && !glanceRule(line) {
			last := &menu.Options[len(menu.Options)-1]
			last.Description = glanceCap(strings.TrimSpace(last.Description + " " + text))
		}
	}
	for i := range menu.Options {
		menu.Options[i].Label = menu.cap(menu.Options[i].Label)
		if menu.Options[i].Cursor {
			cursors++
		}
	}
	if cursors != 1 || len(menu.Options) < 2 || len(menu.Options) > glanceMaxOptions {
		return nil
	}
	indent := len(lines[hint]) - len(strings.TrimLeft(lines[hint], " "))
	menu.about(lines[:first], short, indent)
	return menu.identify()
}

func (menu *paneMenu) identify() *paneMenu {
	names := sha256.New()
	if menu.Scope != "" {
		names.Write([]byte(menu.Scope + "\x00" + menu.Hint + "\x00"))
	}
	state := sha256.New()
	for _, text := range append([]string{menu.Title, menu.Tabs}, menu.Body...) {
		names.Write([]byte(text + "\x00"))
	}
	if menu.Cut {
		names.Write([]byte("cut\x00"))
	}
	for _, option := range menu.Options {
		names.Write([]byte(option.Label + "\x00"))
		state.Write([]byte(option.Check + "\x00"))
	}
	menu.ID = hex.EncodeToString(names.Sum(nil)[:12])
	menu.State = menu.ID + "." + hex.EncodeToString(state.Sum(nil)[:4])
	return menu
}

func (m *paneMenu) cap(text string) string {
	short := glanceCap(text)
	m.Cut = m.Cut || short != text
	return short
}

// glanceEdge: the line surely stands outside a request. What an agent wants to
// run may hold rules and bullets of its own, but a provider indents that text.
func glanceEdge(line string) bool {
	return glanceRule(line) && !strings.HasPrefix(line, " ") && !strings.Contains(line, "-") ||
		glanceBullet.MatchString(line) && !strings.HasPrefix(line, " ")
}

// about takes the question right above the options and what stands above it,
// up to the rule or the message bullet where the menu began.
func (m *paneMenu) about(lines []string, short []bool, indent int) {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	start, whole := end, false
	for start > 0 && end-start < glanceMaxBody && !glanceRule(lines[start-1]) {
		start--
		if glanceBullet.MatchString(lines[start]) {
			whole = glanceEdge(lines[start])
			// The message itself ends at its first blank line.
			for at := start; at < end; at++ {
				if strings.TrimSpace(lines[at]) == "" {
					start = at + 1
					break
				}
			}
			break
		}
	}
	whole = whole || start > 0 && glanceEdge(lines[start-1])
	block := lines[start:end]
	for i, line := range block {
		// Codex draws no rule: its request starts with this line, at the indent of its key line.
		whole = whole || strings.HasPrefix(line, strings.Repeat(" ", indent)+"Would you like to ")
		m.Cut = m.Cut || short[start+i]
	}
	m.Cut = m.Cut || !whole
	title := len(block)
	for title > 0 && strings.TrimSpace(block[title-1]) != "" {
		title--
	}
	var words []string
	for _, line := range block[title:] {
		words = append(words, strings.TrimSpace(line))
	}
	m.Title = m.cap(strings.Join(words, " "))
	for _, line := range block[:title] {
		text := strings.TrimSpace(line)
		switch {
		case m.Tabs == "" && len(m.Body) == 0 && text != "" && strings.ContainsAny(text[:min(len(text), 4)], "☐☒☑✔←"):
			m.Tabs = glanceCap(text)
		case text != "" || len(m.Body) > 0 && m.Body[len(m.Body)-1] != "":
			m.Body = append(m.Body, m.cap(strings.TrimRight(line, " ")))
		}
	}
	for len(m.Body) > 0 && m.Body[len(m.Body)-1] == "" {
		m.Body = m.Body[:len(m.Body)-1]
	}
}

// A scope picker and the actions below it are separate menus. Never infer a
// key order from a pair of button labels or treat a partial picker as approval.
var scopeField = regexp.MustCompile(`^(?:Permission|Scope)[: ]+\[\s*(Allow once|Always allow)\s*[▾▼⌄]\s*\]$`)
var scopeButtons = regexp.MustCompile(`^([❯›>]?)\s*\[\s*(Reject|Allow)\s*\]\s+([❯›>]?)\s*\[\s*(Reject|Allow)\s*\]$`)

func permissionMenu(lines []string) *paneMenu {
	start := len(lines) - 1
	for start >= 0 && start >= len(lines)-18 && strings.TrimSpace(lines[start]) != "Permission required" {
		start--
	}
	if start < 0 || start < len(lines)-18 || start == 0 || !glanceRule(lines[start-1]) {
		return nil
	}
	var rows []string
	for _, line := range lines[start+1:] {
		if text := strings.TrimSpace(line); text != "" && !glanceRule(text) {
			rows = append(rows, text)
		}
	}
	if len(rows) < 3 {
		return nil
	}
	footer := rows[len(rows)-1]
	buttons := scopeButtons.FindStringSubmatch(rows[len(rows)-2])
	if buttons == nil || buttons[2] == buttons[4] {
		return nil
	}
	field := -1
	for i, row := range rows[:len(rows)-2] {
		if scopeField.MatchString(strings.TrimSpace(strings.TrimLeft(row, "❯›>"))) {
			field = i
			break
		}
	}
	if field <= 0 {
		return nil
	}
	fallback := func() *paneMenu {
		return (&paneMenu{Scope: "terminal", Title: "Permission required", Body: []string{glanceCap(rows[0])}, Options: []paneOption{{Label: "Review in terminal"}}}).identify()
	}
	if field > 4 {
		return fallback()
	}
	for _, line := range rows[:field] {
		if utf8.RuneCountInString(line) > glanceMaxText {
			return fallback()
		}
	}
	strip := func(s string) (string, bool) {
		text := strings.TrimLeft(s, "❯›>")
		return strings.TrimSpace(text), text != s
	}
	line, focused := strip(rows[field])
	scope := scopeField.FindStringSubmatch(line)[1]
	m := &paneMenu{Scope: "decision", Title: rows[0], Body: rows[1:field], Hint: footer}
	switch len(rows) - field {
	case 3:
		if footer != "Tab to navigate · Enter to select" && footer != "↑/↓ to navigate · Enter to select" {
			return fallback()
		}
		m.tabOrder = strings.HasPrefix(footer, "Tab")
		m.Options = []paneOption{{Label: "Scope · " + scope + " ▾", Cursor: focused}, {Label: buttons[2], Cursor: buttons[1] != ""}, {Label: buttons[4], Cursor: buttons[3] != ""}}
	case 5:
		if focused || buttons[1] != "" || buttons[3] != "" || footer != "↑/↓ to navigate · Enter to select" {
			return fallback()
		}
		m.Scope = "picker"
		m.Tabs = scope
		for i, want := range []string{"Allow once", "Always allow"} {
			value, cursor := strip(rows[field+1+i])
			if value != want {
				return fallback()
			}
			m.Options = append(m.Options, paneOption{Label: value, Cursor: cursor})
		}
	default:
		return fallback()
	}
	cursors := 0
	for _, opt := range m.Options {
		if opt.Cursor {
			cursors++
		}
	}
	if cursors != 1 {
		return fallback()
	}
	return m.identify()
}
