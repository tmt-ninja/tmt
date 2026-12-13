package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// `tmt ops squad view` (view.rs) and the board refresh reader.

const defaultRefresh = 5 * time.Second

// readRefresh is "off" (nil) or whole seconds or minutes from 1s to 1h.
func readRefresh(item any, place string) (*time.Duration, *SquadError) {
	wrong := invalidConfig("`" + place + "` must be \"off\" or 1s-60m, such as \"5s\" or \"1m\".")
	text, ok := item.(string)
	if !ok {
		return nil, wrong
	}
	if text == "off" {
		return nil, nil
	}
	duration, ok := configDuration(text, "sm")
	if !ok || duration < time.Second || duration > time.Hour {
		return nil, wrong
	}
	return &duration, nil
}

var globalBoardKeys = []string{"refresh", "theme", "token_rate", "tok", "view", "ask_lead", "home_replies", "checklist_enter", "startup_tab", "live_board", "live_window", "work"}

// RefreshSetting is the squad's refresh, then the global one, then 5s.
func (c *Config) RefreshSetting(squad string) (*time.Duration, string, *SquadError) {
	var global any
	globalPlace := "board.refresh"
	if item := c.document.Get("board"); item != nil {
		table, ok := TableLike(item)
		if !ok {
			return nil, "", invalidConfig("`board` must be a table.")
		}
		for _, key := range table.Keys() {
			if !containsString(globalBoardKeys, key) {
				return nil, "", invalidConfig("`board." + key + "` is not a board setting.")
			}
		}
		global = table.Get("refresh")
	}
	own, err := c.squadTable(squad)
	if err != nil {
		return nil, "", err
	}
	board, _ := TableLike(own.Get("board"))
	item, place := board.Get("refresh"), "squad."+squad+".board.refresh"
	if item == nil {
		item, place = global, globalPlace
	}
	if item == nil {
		refresh := defaultRefresh
		return &refresh, "default:5s", nil
	}
	refresh, err := readRefresh(item, place)
	return refresh, place, err
}

// ViewScope is all boards ("") or one squad.
type ViewScope struct{ Squad string }

func (s ViewScope) label() string {
	if s.Squad == "" {
		return "all boards"
	}
	return "squad " + s.Squad
}

func (s ViewScope) path() []string {
	if s.Squad == "" {
		return []string{"board", "view"}
	}
	return []string{"squad", s.Squad, "board", "view"}
}

func (s ViewScope) value() any {
	if s.Squad == "" {
		return nil
	}
	return s.Squad
}

func parseViewName(name string) (ViewName, bool) {
	for _, view := range allViews {
		if string(view) == name {
			return view, true
		}
	}
	return "", false
}

func (c *Config) refuseCustomView(squad string) *SquadError {
	custom, err := c.CustomBoard(squad)
	if err != nil {
		return err
	}
	if custom {
		return hintedError("SQUAD_VIEW_CUSTOM", "squad "+squad+" has a hand-written board layout", "; ",
			"remove squad."+squad+".board.layout or panes from ops.toml manually before saving a view")
	}
	return nil
}

// SetView saves a factory view for scope.
func (c *Config) SetView(scope ViewScope, view ViewName) (bool, *SquadError) {
	if scope.Squad != "" {
		if err := c.refuseCustomView(scope.Squad); err != nil {
			return false, err
		}
	}
	return c.editView(scope, view)
}

// RemoveView removes only scope's view override.
func (c *Config) RemoveView(scope ViewScope) (bool, *SquadError) { return c.editView(scope, "") }

// viewDraft is the document with scope's view set ("" removes it).
func (c *Config) viewDraft(scope ViewScope, view ViewName) (*editDocument, *SquadError) {
	document, err := parseEditDocument(string(c.original))
	if err != nil {
		return nil, invalidConfig(c.path + ": " + err.Error())
	}
	path := scope.path()
	switch old, same := c.viewText(path); {
	case view == "":
		err = document.removeSetting(path, true)
	case !same || old != string(view):
		// A value already naming the view keeps its exact text.
		err = document.insertSetting(path, tomlString(string(view)))
	}
	if problem, ok := err.(editPathError); ok {
		return nil, invalidConfig("`" + strings.Join(problem.path, ".") + "` must be a table to edit its view.")
	}
	return document, nil
}

// viewText is the configured view string at path.
func (c *Config) viewText(path []string) (string, bool) {
	var item any = c.document
	for _, key := range path {
		table, ok := TableLike(item)
		if !ok {
			return "", false
		}
		item = table.Get(key)
	}
	text, ok := item.(string)
	return text, ok
}

// draftConfig reads an edited document as a Config at the same path.
func (c *Config) draftConfig(document *editDocument) (*Config, *SquadError) {
	text := document.String()
	parsed, err := ParseTOML(text)
	if err != nil {
		return nil, invalidConfig(c.path + ": " + err.Error())
	}
	draft := *c
	draft.document, draft.original = parsed, []byte(text)
	return &draft, nil
}

func (c *Config) editView(scope ViewScope, view ViewName) (bool, *SquadError) {
	document, err := c.viewDraft(scope, view)
	if err != nil {
		return false, err
	}
	draft, err := c.draftConfig(document)
	if err != nil {
		return false, err
	}
	if _, err := draft.Board(scope.Squad); err != nil {
		return false, err
	}
	if _, _, err := draft.RefreshSetting(scope.Squad); err != nil {
		return false, err
	}
	if scope.Squad == "" {
		if squads, ok := TableLike(draft.document.Get("squad")); ok {
			for _, name := range squads.Keys() {
				if _, err := draft.Board(name); err != nil {
					return false, err
				}
			}
		}
	}
	changed := string(draft.original) != string(c.original)
	return changed, c.write(func(edit *editDocument) *SquadError {
		*edit = *document
		return nil
	})
}

func runViewCommand(config *Config, sub *Matches) (*Object, *SquadError) {
	action, flags := "ls", sub
	if sub.Sub != nil {
		action, flags = sub.Sub.Command.Spec.Name, sub.Sub
	}
	name, ok := flags.Value("squad")
	if !ok {
		name, ok = sub.Value("squad")
	}
	scope := ViewScope{}
	if ok {
		if !validSquadName(name) {
			return nil, squadNameInvalid(name)
		}
		scope.Squad = name
	}
	switch action {
	case "set":
		name, _ := flags.Value("name")
		view, ok := parseViewName(name)
		if !ok {
			return nil, hintedError("SQUAD_VIEW_UNKNOWN", "Unknown view '"+name+"'", "; ", "tmt ops sq view ls lists factory views")
		}
		changed, err := config.SetView(scope, view)
		if err != nil {
			return nil, err
		}
		return Obj("action", "set", "scope", scope.value(), "view", string(view), "changed", changed), nil
	case "rm":
		changed, err := config.RemoveView(scope)
		if err != nil {
			return nil, err
		}
		return Obj("action", "rm", "scope", scope.value(), "changed", changed), nil
	}
	if _, err := config.Board(scope.Squad); err != nil {
		return nil, err
	}
	view, source, err := config.ViewSource(scope.Squad)
	if err != nil {
		return nil, err
	}
	layout, err := config.Layout(scope.Squad)
	if err != nil {
		return nil, err
	}
	var effective any
	if view != "" {
		effective = string(view)
	}
	views := []any{}
	for _, entry := range allViews {
		views = append(views, Obj("name", string(entry), "description", entry.Description(), "current", entry == view))
	}
	return Obj("action", "ls", "scope", scope.value(), "effective", Obj("view", effective, "source", source, "layout", string(layout)), "views", views), nil
}

func viewText(document any, term clistyle.Terminal) string {
	text := func(value any) string { s, _ := Str(value); return s }
	scope := ViewScope{text(Path(document, "scope"))}
	var b strings.Builder
	if Path(document, "action") == "ls" {
		rows := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnDetail, clistyle.ColumnFixed)
		views, _ := Arr(Path(document, "views"))
		for _, view := range views {
			current := Path(view, "current") == true
			mark, source := "", ""
			if current {
				mark, source = "●", text(Path(document, "effective", "source"))
			}
			rows.AddRow(clistyle.Cell{Text: mark}, clistyle.Cell{Text: text(Path(view, "name"))},
				clistyle.Cell{Text: text(Path(view, "description")), Token: clistyle.TokenDim}, clistyle.Cell{Text: source, Token: clistyle.TokenDim})
		}
		note := "workflow: " + text(Path(document, "effective", "layout"))
		if Path(document, "effective", "source") == "custom" {
			note = "custom layout; " + note
		}
		_ = clistyle.WriteList(&b, term, []clistyle.ListSection{{Title: "VIEWS", Count: intPtr(len(allViews)), Rows: rows, Note: note,
			Hint: "tmt ops sq view set <name> [--squad <name>]"}})
		return b.String()
	}
	changed := Path(document, "changed") == true
	var message string
	switch {
	case Path(document, "action") == "set" && changed:
		message = "Set view " + text(Path(document, "view")) + " for " + scope.label()
	case Path(document, "action") == "set":
		message = "Kept view " + text(Path(document, "view")) + " for " + scope.label()
	case changed:
		message = "Removed view override for " + scope.label() + "; inherited arrangement applies"
	default:
		message = "Kept " + scope.label() + " on the inherited arrangement; no override to remove"
	}
	_ = clistyle.WriteSuccess(&b, term, message)
	return b.String()
}

func (a *app) runView(sub *Matches) int {
	outcome, err := func() (Outcome, *SquadError) {
		core, err := discoverCore()
		if err != nil {
			return Outcome{}, err
		}
		config, err := LoadConfig(core)
		if err != nil {
			return Outcome{}, err
		}
		if err := MigrateMe(core, config); err != nil {
			return Outcome{}, err
		}
		document, err := runViewCommand(config, sub)
		if err != nil {
			return Outcome{}, err
		}
		return done(document), nil
	}()
	return a.finishOutcome(outcome, err, func(term clistyle.Terminal) string {
		return viewText(outcome.Document, term)
	}, nil)
}
