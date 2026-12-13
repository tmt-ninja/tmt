package ops

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// The settings projection `config show` prints and the board's settings
// page edits (config/settings.rs, settings.rs).

const defaultAskLead = "List what waits on me: one line each with who, the decision, your suggestion and what happens if I wait."

const (
	defaultTerminalScrollback = 10_000
	maxTerminalScrollback     = 100_000
)

// BoardSetting is one settings row.
type BoardSetting struct {
	Key         string
	Value       any
	Source      string
	Editable    bool
	Description string
}

// BoardSettings is the whole projection for one context.
type BoardSettings struct {
	Path    string
	Context *string
	Host    string
	Entries []BoardSetting
	Notices []string
}

func (s *BoardSettings) push(key string, value any, source string) {
	s.Entries = append(s.Entries, BoardSetting{Key: key, Value: value, Source: source})
}

func (s *BoardSettings) describe(description string) {
	s.Entries[len(s.Entries)-1].Description = description
}

// Value is the JSON document.
func (s *BoardSettings) Value() *Object {
	entries := []any{}
	for _, entry := range s.Entries {
		entries = append(entries, Obj("key", entry.Key, "value", entry.Value, "source", entry.Source, "editable", entry.Editable))
	}
	notices := []any{}
	for _, notice := range s.Notices {
		notices = append(notices, notice)
	}
	var context any
	if s.Context != nil {
		context = *s.Context
	}
	return Obj("path", s.Path, "context", context, "host", s.Host, "notices", notices, "entries", entries)
}

func stringsValue(list []string) []any {
	out := []any{}
	for _, item := range list {
		out = append(out, item)
	}
	return out
}

func seconds(d time.Duration) string { return strconv.FormatInt(int64(d/time.Second), 10) + "s" }

// configItem is the read item at path.
func (c *Config) configItem(path ...string) any {
	var item any = c.document
	for _, key := range path {
		table, ok := TableLike(item)
		if !ok {
			return nil
		}
		if item = table.Get(key); item == nil {
			return nil
		}
	}
	return item
}

// StartupTab is board.startup_tab and a notice when it is ignored.
func (c *Config) StartupTab() (string, string) {
	item := c.configItem("board", "startup_tab")
	if item == nil {
		return "last", ""
	}
	switch item {
	case "work", "overview", "agents", "1":
		return "agents", ""
	case "last":
		return "last", ""
	case "activity", "2":
		return "activity", ""
	}
	return "last", "Ignored board.startup_tab: use last, agents or activity (overview opens agents)."
}

func (c *Config) obsoleteWorkNotice() string {
	if c.configItem("board", "work") != nil || c.configItem("work") != nil {
		return "Work tab settings are ignored."
	}
	return ""
}

func (c *Config) obsoleteBoardNotice() string {
	replies, checklist := c.configItem("board", "home_replies") != nil, c.configItem("board", "checklist_enter") != nil
	switch {
	case replies && checklist:
		return "board.home_replies and board.checklist_enter are deprecated and ignored; e expands row details and Enter opens links."
	case replies:
		return "board.home_replies is deprecated and ignored; e expands row details."
	case checklist:
		return "board.checklist_enter is deprecated and ignored; Enter opens links."
	}
	return ""
}

// AskLead is the question the ask-lead action sends.
func (c *Config) AskLead(squad string) (string, *SquadError) {
	question := defaultAskLead
	for _, path := range [][]string{{"board", "ask_lead"}, {"squad", squad, "board", "ask_lead"}} {
		item := c.configItem(path...)
		if item == nil {
			continue
		}
		text, ok := item.(string)
		if !ok || strings.TrimSpace(text) == "" || len([]rune(text)) > 4000 || strings.IndexFunc(text, isControl) >= 0 {
			return "", invalidConfig("`" + strings.Join(path, ".") + "` must be a nonempty single-line question of at most 4000 characters.")
		}
		question = text
	}
	return question, nil
}

// TerminalScrollback is [terminal] scrollback and its source.
func (c *Config) TerminalScrollback() (int, string, *SquadError) {
	item := c.document.Get("terminal")
	if item == nil {
		return defaultTerminalScrollback, "default:10000", nil
	}
	table, ok := TableLike(item)
	if !ok {
		return 0, "", invalidConfig("`terminal` must be a table.")
	}
	for _, key := range table.Keys() {
		if key != "scrollback" {
			return 0, "", invalidConfig("`terminal." + key + "` is not a terminal setting.")
		}
	}
	value := table.Get("scrollback")
	if value == nil {
		return defaultTerminalScrollback, "default:10000", nil
	}
	lines, ok := value.(int64)
	if !ok || lines < 0 || lines > maxTerminalScrollback {
		return 0, "", invalidConfig("`terminal.scrollback` must be a whole number of lines from 0 to " + strconv.Itoa(maxTerminalScrollback) + ".")
	}
	return int(lines), "terminal.scrollback", nil
}

// notesSetting is squad.<name>.notes.render.
func (c *Config) notesSetting(squad string) (string, string, *SquadError) {
	place := "squad." + squad + ".notes"
	own, err := c.squadTable(squad)
	if err != nil {
		return "", "", err
	}
	item := own.Get("notes")
	if item == nil {
		return "markdown", "default:markdown", nil
	}
	table, ok := TableLike(item)
	if !ok {
		return "", "", invalidConfig("`" + place + "` must be a table.")
	}
	for _, key := range table.Keys() {
		if key != "render" {
			return "", "", invalidConfig("`" + place + "." + key + "` is not a notes setting.")
		}
	}
	switch table.Get("render") {
	case nil:
		return "markdown", "default:markdown", nil
	case "markdown":
		return "markdown", place + ".render", nil
	case "plain":
		return "plain", place + ".render", nil
	}
	return "", "", invalidConfig("`" + place + ".render` must be markdown or plain.")
}

// valueText is toml_edit's Item display of the value at path.
func (c *Config) valueText(path ...string) (string, bool) {
	document, err := parseEditDocument(string(c.original))
	if err != nil {
		return "", false
	}
	table := document.root
	for _, key := range path[:len(path)-1] {
		if table = table.get(key).tableLike(); table == nil {
			return "", false
		}
	}
	item := table.get(path[len(path)-1])
	if item == nil {
		return "", false
	}
	return itemText(item)
}

func themePath(squad, name, source string) string {
	switch source {
	case "squad":
		return "squad." + squad + ".theme." + name
	case "board":
		return "board.theme." + name
	case "cli":
		return "CLI theme." + name + " (tmt config show)"
	}
	return "default:auto"
}

// themeSetting is one theme key's configured value and its layer.
func (c *Config) themeSetting(squad, name string) (string, bool, string, *SquadError) {
	_, notice, err := c.Theme(squad)
	if err != nil {
		return "", false, "", err
	}
	own, _ := c.squadTheme(squad)
	board, _ := c.boardTheme()
	for _, layer := range []struct {
		source   string
		settings [][2]string
	}{{"squad", own}, {"board", board}, {"cli", c.globalTheme}} {
		if layer.source == "cli" && notice != "" {
			continue
		}
		for _, setting := range layer.settings {
			if setting[0] == name {
				return setting[1], true, layer.source, nil
			}
		}
	}
	return "", false, "default", nil
}

// Settings is the projection for a squad, a tab key or ("") board defaults.
func (c *Config) Settings(context *string, tmux bool, section *int) (*BoardSettings, *SquadError) {
	key := ""
	if context != nil {
		key = *context
	}
	if name, ok := userTabName(key); ok {
		tabs, err := c.Tabs()
		if err != nil {
			return nil, err
		}
		found := false
		for _, tab := range tabs.User {
			found = found || tab.Name == name
		}
		if !found {
			return nil, newError("SQUAD_TAB_NOT_FOUND", "Unknown tab key.")
		}
	}
	host := "plain"
	if tmux {
		host = "tmux"
	}
	out := &BoardSettings{Path: c.path, Context: context, Host: host}
	if err := c.arrangementSettings(key, out); err != nil {
		return nil, err
	}
	askLead, err := c.AskLead(key)
	if err != nil {
		return nil, err
	}
	out.push("board.ask_lead", askLead, c.configSource([]string{"squad", key, "board", "ask_lead"}, c.configSource([]string{"board", "ask_lead"}, "default:ask lead")))
	if notice := c.obsoleteBoardNotice(); notice != "" {
		out.Notices = append(out.Notices, notice)
	}
	if notice := c.obsoleteWorkNotice(); notice != "" {
		out.Notices = append(out.Notices, notice)
	}
	scrollback, source, err := c.TerminalScrollback()
	if err != nil {
		return nil, err
	}
	out.push("terminal.scrollback", Num(int64(scrollback)), source)
	startup, notice := c.StartupTab()
	out.push("board.startup_tab", startup, c.configSource([]string{"board", "startup_tab"}, "default:last"))
	prefs, err := c.WorkspacePreferences()
	if err != nil {
		return nil, err
	}
	out.push("board.live_board", !prefs.LiveBoardOff, c.configSource([]string{"board", "live_board"}, "default:true"))
	if key == "" {
		out.push("board.live_window", prefs.LiveWindow.liveLabel(), c.configSource([]string{"board", "live_window"}, "default:60s"))
	}
	if notice != "" {
		out.Notices = append(out.Notices, notice)
	}
	for _, group := range []func(string, *BoardSettings) *SquadError{c.rowSettings, c.notebookSettings, c.meterSettings, c.themeSettingsGroup, c.policySettings} {
		if err := group(key, out); err != nil {
			return nil, err
		}
	}
	board := simpleBoard(BoardSplit, LeftRight, []Pane{PaneRows}, []uint16{100})
	if !aggregateTab(key) {
		if board, err = c.Board(key); err != nil {
			return nil, err
		}
	}
	bindings, err := c.bindingSettings(key, tmux, board.Panes, section)
	if err != nil {
		return nil, err
	}
	for _, binding := range bindings {
		out.push(binding.key, binding.action.Text, binding.source)
		out.describe(binding.action.Description())
	}
	var scope *string
	if context != nil && !aggregateTab(*context) {
		scope = context
	}
	for i := range out.Entries {
		out.Entries[i].Editable = c.CanEditSetting(out.Entries[i].Key, scope)
	}
	rows, err := c.keyRows()
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out.push(keysPrefix+row.action, row.keys, row.source)
		out.Entries[len(out.Entries)-1].Description = row.description
		out.Entries[len(out.Entries)-1].Editable = row.editable
	}
	return out, nil
}

var aggregateBoardSources = map[string]string{"mode": "aggregate tab", "layout": "aggregate tab", "panes": "aggregate tab", "collapsed": "aggregate tab", "fold_below": "aggregate tab"}

func (c *Config) arrangementSettings(key string, out *BoardSettings) *SquadError {
	aggregate := aggregateTab(key)
	board, sources := simpleBoard(BoardSplit, LeftRight, []Pane{PaneRows}, []uint16{100}), aggregateBoardSources
	if !aggregate {
		var err *SquadError
		if board, sources, err = c.BoardSetting(key); err != nil {
			return err
		}
		layout, source, err := c.layoutSetting(key)
		if err != nil {
			return err
		}
		out.push("layout", string(layout), source)
		view, _, err := c.ViewSource(key)
		if err != nil {
			return err
		}
		var value any
		if view != "" {
			value = string(view)
		}
		out.push("board.view", value, sources["view"])
	}
	mode := "split"
	if board.Mode == BoardTabs {
		mode = "tabs"
	}
	var fold any
	if board.FoldBelow != nil {
		fold = Obj("width", Num(int64(board.FoldBelow.Width)), "panes", paneTitlesOf(board.FoldBelow.Panes))
	}
	out.push("board.mode", mode, sources["mode"])
	out.push("board.layout", board.Split.Value(), sources["layout"])
	out.push("board.panes", paneTitlesOf(board.Panes), sources["panes"])
	out.push("board.collapsed", paneTitlesOf(board.Collapsed), sources["collapsed"])
	out.push("board.fold_below", fold, sources["fold_below"])
	if !aggregate && board.Split.Pane == nil && simpleChildren(board.Split) {
		out.push("board.direction", board.Split.Direction.name(), sources["direction"])
		sizes := []any{}
		for _, child := range board.Split.Children {
			sizes = append(sizes, Num(int64(child.Size.Value)))
		}
		out.push("board.sizes", sizes, sources["sizes"])
	}
	refresh, source, err := c.RefreshSetting(key)
	if err != nil {
		return err
	}
	value := "off"
	if refresh != nil {
		value = seconds(*refresh)
	}
	out.push("board.refresh", value, source)
	return nil
}

// simpleChildren is a one-level split of panes sized in percentages.
func simpleChildren(split Split) bool {
	for _, child := range split.Children {
		if child.Size.Grow || child.Split.Pane == nil {
			return false
		}
	}
	return true
}

func (c *Config) rowSettings(key string, out *BoardSettings) *SquadError {
	if aggregateTab(key) {
		rows := tabRows(key)
		out.push("rows", rows.Value(), "aggregate tab")
		return nil
	}
	rows, err := c.Rows(key)
	if err != nil {
		return err
	}
	layout, err := c.Layout(key)
	if err != nil {
		return err
	}
	preset := "preset:" + string(layout)
	out.push("board.hidden_columns", stringsValue(rows.HiddenColumns), c.configSource([]string{"squad", key, "board", "hidden_columns"}, "default:[]"))
	out.push("rows", rows.Value(), c.configSource([]string{"squad", key, "rows"}, c.configSource([]string{"squad", key, "columns"}, preset)))
	return nil
}

func (c *Config) notebookSettings(key string, out *BoardSettings) *SquadError {
	if aggregateTab(key) {
		out.push("notes.render", "markdown", "aggregate tab")
		return nil
	}
	render, source, err := c.notesSetting(key)
	if err != nil {
		return err
	}
	out.push("notes.render", render, source)
	layout, err := c.Layout(key)
	if err != nil {
		return err
	}
	states, err := c.States(key)
	if err != nil {
		return err
	}
	names := map[string]bool{}
	for _, name := range layout.States() {
		names[name] = true
	}
	own, _ := c.squadTable(key)
	if table, ok := TableLike(own.Get("states")); ok {
		for _, name := range table.Keys() {
			names[name] = true
		}
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	for _, name := range sorted {
		var value any
		state := name
		if color, ok := states.Color(&state); ok {
			value = color
		}
		out.push("states."+name+".color", value, c.configSource([]string{"squad", key, "states", name, "color"}, "preset:"+string(layout)))
	}
	if text, ok := c.valueText("squad", key, "state_patterns"); ok {
		out.push("state_patterns", text, "squad."+key+".state_patterns")
	}
	reminders, err := c.Reminders(key)
	if err != nil {
		return err
	}
	out.push("reminders.enabled", reminders.Enabled, c.configSource([]string{"squad", key, "reminders", "enabled"}, "preset:"+string(layout)))
	out.push("reminders.stale_after", seconds(reminders.StaleAfter), c.configSource([]string{"squad", key, "reminders", "stale_after"}, "default:30m"))
	idle, err := c.IdleAlert(key)
	if err != nil {
		return err
	}
	out.push("idle_alert.enabled", idle.Enabled, c.configSource([]string{"squad", key, "idle_alert", "enabled"}, "default:off"))
	// Presentation only: the first idle row carries the hint for both.
	out.describe("Tells the lead once when a member stays idle longer than after. Not sent while a member waits on you or rests (hold).")
	out.push("idle_alert.after", seconds(idle.After), c.configSource([]string{"squad", key, "idle_alert", "after"}, "default:30m"))
	providers, err := c.Providers(key)
	if err != nil {
		return err
	}
	for _, provider := range providers {
		out.push("fields."+provider.Name, provider.Settings(), c.configSource([]string{"squad", key, "fields", provider.Name}, "preset:"+string(layout)))
	}
	return nil
}

func (c *Config) meterSettings(key string, out *BoardSettings) *SquadError {
	if aggregateTab(key) {
		out.push("board.token_rate.enabled", false, "aggregate tab")
		return nil
	}
	rate, err := c.TokenRate(key)
	if err != nil {
		return err
	}
	layout, err := c.Layout(key)
	if err != nil {
		return err
	}
	for _, setting := range []struct {
		name  string
		value any
	}{{"enabled", rate.Enabled}, {"every", seconds(rate.Every)}, {"window", rate.Window.Label()}, {"reduced_motion", rate.ReducedMotion}} {
		source := c.configSource([]string{"squad", key, "board", "token_rate", setting.name},
			c.configSource([]string{"board", "token_rate", setting.name}, "preset:"+string(layout)))
		out.push("board.token_rate."+setting.name, setting.value, source)
	}
	return nil
}

func (c *Config) themeSettingsGroup(key string, out *BoardSettings) *SquadError {
	squad := key
	if aggregateTab(key) {
		squad = ""
	}
	theme, notice, err := c.Theme(squad)
	if err != nil {
		return err
	}
	if notice != "" {
		out.Notices = append(out.Notices, notice)
	}
	source, err := c.ThemeSource(squad)
	if err != nil {
		return err
	}
	base := themeBaseName(theme)
	baseSource := themePath(squad, "base", source)
	out.push("theme.base", base, baseSource)
	if theme.Base == clistyle.ThemeAuto {
		out.Notices = append(out.Notices, "auto matches the terminal when the board opens")
	}
	for role := clistyle.RoleText; role <= clistyle.RoleConversation; role++ {
		name := role.String()
		value, ok, layer, err := c.themeSetting(squad, name)
		if err != nil {
			return err
		}
		if ok {
			out.push("theme."+name, value, themePath(squad, name, layer))
		} else {
			out.push("theme."+name, "base:"+base, baseSource)
		}
	}
	return nil
}

func (c *Config) policySettings(key string, out *BoardSettings) *SquadError {
	policy, err := c.Tabs()
	if err != nil {
		return err
	}
	for _, setting := range []struct {
		name  string
		value any
	}{{"order", stringsValue(policy.Order)}, {"pin", stringsValue(policy.Pin)}, {"hide", stringsValue(policy.Hide)},
		{"colors.waiting", policy.Colors.Waiting}, {"colors.blocked", policy.Colors.Blocked}} {
		out.push("tabs."+setting.name, setting.value, c.configSource(append([]string{"tabs"}, strings.Split(setting.name, ".")...), "tab defaults"))
	}
	if key != tabAll {
		for _, name := range []string{"opener", "clipboard"} {
			argv, err := c.configProgram(name)
			if err != nil {
				return err
			}
			var value any
			if argv != nil {
				value = stringsValue(argv)
			}
			out.push(name, value, c.configSource([]string{name}, "system default"))
		}
	}
	return nil
}

type bindingSetting struct {
	key    string
	action *Action
	source string
}

func (c *Config) bindingSettings(key string, tmux bool, panes []Pane, section *int) ([]bindingSetting, *SquadError) {
	aggregate := aggregateTab(key)
	policy, err := c.Tabs()
	if err != nil {
		return nil, err
	}
	tab, isTab := "", true
	switch {
	case key == tabAll:
		tab = "all"
	case key == tabLeads:
		tab = "leads"
	default:
		tab, isTab = userTabName(key)
	}
	var sections []Section
	userName, isUser := userTabName(key)
	found := false
	for _, user := range policy.User {
		if isUser && user.Name == userName {
			sections, found = user.Sections, true
		}
	}
	if !found && !aggregate {
		if sections, err = c.Sections(key); err != nil {
			return nil, err
		}
	}
	tabBindings, err := c.BindingsForTab(key, tmux, panes)
	if err != nil {
		return nil, err
	}
	var sectionBind Bindings
	if section != nil && *section < len(sections) {
		sectionBind = sections[*section].Bind
	}
	rate := false
	if !aggregate {
		token, err := c.TokenRate(key)
		if err != nil {
			return nil, err
		}
		rate = token.Enabled
	}
	bindings := effectiveBindings(tabBindings, sectionBind, rate)
	owner := "squad." + key
	if isTab {
		owner = "tabs." + tab
	}
	fallback := "host preset:plain"
	switch {
	case key == tabAll:
		fallback = "all-tab preset"
	case tmux:
		fallback = "host preset:tmux"
	}
	var values []bindingSetting
	for _, event := range sortedEvents(bindings) {
		global := fallback
		if key != tabAll {
			global = c.configSource([]string{"bind", event}, fallback)
		}
		source := global
		if _, ok := sectionBind[event]; ok {
			source = owner + ".section[" + strconv.Itoa(*section) + "].bind." + event
		} else if isTab {
			source = c.configSource([]string{"tabs", tab, "bind", event}, global)
		}
		values = append(values, bindingSetting{"bind." + event, bindings[event], source})
	}
	for index, section := range sections {
		for _, event := range sortedEvents(section.Bind) {
			place := owner + ".section[" + strconv.Itoa(index) + "].bind." + event
			values = append(values, bindingSetting{"section[" + strconv.Itoa(index) + "].bind." + event, section.Bind[event], place})
		}
	}
	return values, nil
}

// settingKeyInScope is which keys a scope can edit.
func settingKeyInScope(key string, squad *string) bool {
	if key == "board.startup_tab" || key == "board.live_board" || key == "board.live_window" || key == "opener" {
		return squad == nil
	}
	switch key {
	case "board.refresh", "board.ask_lead", "board.view", "board.token_rate.window", "tabs.order", "tabs.hide":
		return true
	}
	if squad == nil || aggregateTab(*squad) {
		return false
	}
	switch key {
	case "layout", "board.direction", "board.sizes", "board.panes", "board.hidden_columns", "notes.render",
		"reminders.enabled", "reminders.stale_after", "idle_alert.enabled", "idle_alert.after":
		return true
	}
	name, ok := strings.CutPrefix(key, "states.")
	if !ok {
		return false
	}
	name, ok = strings.CutSuffix(name, ".color")
	return ok && configFieldName(name)
}

// CanEditSetting is whether the settings page may edit key in scope.
func (c *Config) CanEditSetting(key string, squad *string) bool {
	if action, ok := strings.CutPrefix(key, keysPrefix); ok {
		_, err := c.rebindOld(action)
		return err == nil
	}
	if !settingKeyInScope(key, squad) {
		return false
	}
	if key == "board.view" {
		if squad == nil {
			return true
		}
		custom, err := c.CustomBoard(*squad)
		return !aggregateTab(*squad) && err == nil && !custom
	}
	if key != "board.direction" && key != "board.sizes" && key != "board.panes" {
		return true
	}
	if squad == nil || c.configItem("squad", *squad, "board", "layout") != nil {
		return false
	}
	board, err := c.Board(*squad)
	return err == nil && board.Mode == BoardSplit && board.Split.Pane == nil && simpleChildren(board.Split)
}
