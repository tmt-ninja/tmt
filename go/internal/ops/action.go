package ops

import (
	"strconv"
	"strings"
	"unicode"
)

// Board actions bound to keys and links (action.rs). A verb is its action
// name; a UI action is any name in uiSpecs.

var plainVerbs = map[string]bool{
	"jump": true, "swap": true, "back": true, "open": true, "copy": true, "notes": true,
	"refresh": true, "token-window": true, "pick-tab": true, "theme": true, "settings": true,
	"view": true, "run": true, "next-pane": true, "toggle": true, "menu": true, "tab": true,
	"talk": true, "ask-lead": true, "home-message": true, "view-reply": true, "home-write": true,
	"home-pick": true, "unbound": true, "reply": true, "annotate": true, "update-status": true,
	"digest": true,
}

var retiredVerbs = map[string]bool{"overview-filter": true, "overview-view": true, "overview": true, "edit": true}

// Action is one parsed action line.
type Action struct {
	Verb    string
	Retired bool
	UI      *uiSpec
	Args    []Template
	Text    string
}

func uiAction(name string) *uiSpec {
	for i := range uiSpecs {
		if uiSpecs[i].name == name {
			return &uiSpecs[i]
		}
	}
	return nil
}

func actionTokens(text string) ([]string, string) {
	var out []string
	var current strings.Builder
	quoted, started := false, false
	chars := []rune(text)
	for i := 0; i < len(chars); i++ {
		c := chars[i]
		switch {
		case c == '"':
			quoted, started = !quoted, true
		case c == '\\' && quoted:
			i++
			if i >= len(chars) || chars[i] != '"' && chars[i] != '\\' {
				return nil, `only \" and \\ escapes are allowed in quotes`
			}
			current.WriteRune(chars[i])
		case unicode.IsSpace(c) && !quoted:
			if started {
				out = append(out, current.String())
				current.Reset()
				started = false
			}
		case isControl(c):
			return nil, "control characters are not allowed"
		default:
			current.WriteRune(c)
			started = true
		}
	}
	if quoted {
		return nil, "unterminated quote"
	}
	if started {
		out = append(out, current.String())
	}
	return out, ""
}

var resizeBoundaries = []string{"agents-columns", "agents-rows", "agents-usage", "digest-columns", "digest-rows"}

func resizeBoundary(name string) (string, bool) {
	for _, b := range resizeBoundaries {
		if b == name {
			return b, true
		}
	}
	switch name {
	case "overview-columns":
		return "agents-columns", true
	case "overview-usage":
		return "agents-usage", true
	}
	return "", false
}

func resizeAccepts(boundary, direction string) bool {
	if direction == "reset" {
		return true
	}
	if boundary == "agents-columns" || boundary == "digest-columns" {
		return direction == "left" || direction == "right"
	}
	return direction == "up" || direction == "down"
}

var paneNames = []string{"rows", "notes", "detail", "replies"}

func templates(texts ...string) ([]Template, string) {
	var out []Template
	for _, text := range texts {
		t, problem := ParseTemplate(text)
		if problem != "" {
			return nil, problem
		}
		out = append(out, t)
	}
	return out, ""
}

// ParseAction is Action::parse; the error is action.rs's text.
func ParseAction(line string) (*Action, string) {
	line = strings.TrimFunc(line, unicode.IsSpace)
	verbName, rest := line, ""
	if i := strings.IndexFunc(line, unicode.IsSpace); i >= 0 {
		verbName = line[:i]
		rest = strings.TrimFunc(line[i:], unicode.IsSpace)
	}
	action := &Action{Verb: verbName, Text: line}
	switch {
	case plainVerbs[verbName]:
	case retiredVerbs[verbName]:
		action.Retired = true
	default:
		if action.UI = uiAction(verbName); action.UI == nil {
			return nil, "'" + verbName + "' is not an action"
		}
	}
	var problem string
	switch {
	case action.UI != nil && action.UI.action == "ResizePane":
		parts := strings.Fields(rest)
		boundary, ok := "", false
		if len(parts) == 2 {
			boundary, ok = resizeBoundary(parts[0])
		}
		if !ok || !resizeAccepts(boundary, parts[1]) {
			return nil, "resize-pane needs a boundary and its direction (left/right or up/down) or reset"
		}
		action.Args, problem = templates(parts...)
	case verbName == "toggle":
		var panes []string
		for _, name := range strings.Fields(rest) {
			if !containsString(paneNames, name) {
				return nil, "toggle takes literal panes: rows, notes, detail or replies"
			}
			if containsString(panes, name) {
				return nil, "toggle repeats the " + name + " pane"
			}
			panes = append(panes, name)
		}
		if len(panes) == 0 {
			return nil, "toggle needs at least one pane: rows, notes, detail or replies"
		}
		action.Args, problem = templates(panes...)
	case verbName == "copy":
		if rest == "" {
			rest = defaultCopy
		}
		action.Args, problem = templates(rest)
	case verbName == "jump":
		switch rest {
		case "":
		case "lead":
			action.Args, problem = templates("lead")
		default:
			return nil, "jump takes nothing or lead, not '" + rest + "'"
		}
	case verbName == "swap":
		if rest != "left" && rest != "right" && rest != "up" && rest != "down" {
			return nil, "swap takes left, right, up or down"
		}
		action.Args, problem = templates(rest)
	case verbName == "annotate":
		switch rest {
		case "", "lead":
			action.Args, problem = templates("lead")
		case "member":
			action.Args, problem = templates("member")
		default:
			return nil, "annotate takes lead or member, not '" + rest + "'"
		}
	case verbName == "open" || verbName == "run":
		tokens, tokenProblem := actionTokens(rest)
		if tokenProblem != "" {
			return nil, tokenProblem
		}
		if action.Args, problem = templates(tokens...); problem != "" {
			return nil, problem
		}
		if verbName == "open" && len(action.Args) > 1 {
			return nil, "open takes one link, for example open {pr_link}"
		}
		if verbName == "run" {
			if len(action.Args) == 0 {
				return nil, "run needs a program"
			}
			name, literal := action.Args[0].Literal()
			if !literal || !strings.HasPrefix(name, "/") && strings.Contains(name, "/") {
				return nil, "run's program must be a literal name on PATH or an absolute path"
			}
		}
	case rest != "":
		return nil, action.Name() + " takes no arguments"
	}
	if problem != "" {
		return nil, problem
	}
	return action, ""
}

// Name is the verb's action name.
func (a *Action) Name() string {
	if a.UI != nil {
		return a.UI.name
	}
	return a.Verb
}

// Argv fills each argument from a row.
func (a *Action) Argv(row any) ([]string, string) {
	out := make([]string, 0, len(a.Args))
	for _, arg := range a.Args {
		value, problem := arg.Argument(TemplateParameters{Row: row})
		if problem != "" {
			return nil, problem
		}
		out = append(out, value)
	}
	return out, ""
}

var namedEvents = []string{"up", "down", "left", "right", "enter", "backspace", "tab", "backtab", "space", "delete", "home", "end", "pageup", "pagedown", "click", "double-click"}

// validEvent is action.rs valid_event.
func validEvent(event string) bool {
	runes := []rune(event)
	single := len(runes) == 1 && (runes[0] > ' ' && runes[0] <= '~' || runes[0] == '！')
	function := false
	if n, ok := strings.CutPrefix(event, "f"); ok {
		if v, err := strconv.ParseUint(n, 10, 8); err == nil && n != "" && n[0] != '+' {
			function = v >= 1 && v <= 12
		}
	}
	ctrl := false
	if key, ok := strings.CutPrefix(event, "ctrl-"); ok {
		ctrl = len(key) == 1 && key[0] >= 'a' && key[0] <= 'z' && key != "c"
	}
	alt := false
	if key, ok := strings.CutPrefix(event, "alt-"); ok {
		alt = len(key) == 1 && key[0] > ' ' && key[0] <= '~' && !(key[0] >= 'A' && key[0] <= 'Z')
		for _, name := range namedEvents {
			alt = alt || name == key && !strings.Contains(name, "click")
		}
	}
	return containsString(namedEvents, event) || single || function || ctrl || alt
}

// Bindings map events to actions, ordered by event like a BTreeMap.
type Bindings map[string]*Action

type bindingEntry struct {
	event string
	line  *string
}

// parseBindings is action.rs parse_bindings.
func parseBindings(entries []bindingEntry, place string) (Bindings, string) {
	bindings := Bindings{}
	for _, entry := range entries {
		if !validEvent(entry.event) {
			if entry.event == "esc" || entry.event == "escape" {
				return nil, "`" + place + "." + entry.event + "`: Esc is reserved for stepping back; use `q` to quit"
			}
			return nil, "`" + place + "." + entry.event + "` is not a bindable key or mouse event"
		}
		if entry.line == nil {
			return nil, "`" + place + "." + entry.event + "` must be an action string"
		}
		action, problem := ParseAction(*entry.line)
		if problem != "" {
			return nil, "`" + place + "." + entry.event + "`: " + problem
		}
		bindings[entry.event] = action
	}
	return bindings, ""
}

// ArgvWithBoardPane fills arguments with the invoking board's pane.
func (a *Action) ArgvWithBoardPane(row any, boardPane string) ([]string, string) {
	out := make([]string, 0, len(a.Args))
	for _, arg := range a.Args {
		value, problem := arg.Argument(TemplateParameters{Row: row, BoardPane: &boardPane})
		if problem != "" {
			return nil, problem
		}
		out = append(out, value)
	}
	return out, ""
}

// NeedsBoardPane reports a {board_pane} argument.
func (a *Action) NeedsBoardPane() bool {
	for _, arg := range a.Args {
		if arg.UsesField("board_pane") {
			return true
		}
	}
	return false
}
