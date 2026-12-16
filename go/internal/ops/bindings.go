package ops

import (
	"maps"
	"sort"
	"strings"
)

// Board key bindings: presets, configured [bind] tables and the workspace
// defaults per key scope (action.rs presets, config.rs bindings,
// config/workspace.rs workspace_keys, config/rebind.rs key rows).

func presetAction(line string) *Action {
	action, problem := ParseAction(line)
	if problem != "" {
		panic("preset action " + line + ": " + problem)
	}
	return action
}

func sortedEvents(bindings Bindings) []string {
	events := make([]string, 0, len(bindings))
	for event := range bindings {
		events = append(events, event)
	}
	sort.Strings(events)
	return events
}

func dropUnbound(bindings Bindings) {
	for event, action := range bindings {
		if action.Verb == "unbound" {
			delete(bindings, event)
		}
	}
}

func extendBindings(bindings, more Bindings) {
	for event, action := range more {
		bindings[event] = action
	}
}

// presetBindings is the host preset for a board with these panes.
func presetBindings(tmux bool, panes []Pane) Bindings {
	enter := "menu"
	if tmux {
		enter = "jump"
	}
	entries := [][2]string{
		{"enter", enter}, {"double-click", enter}, {"backspace", "back"}, {"a", "annotate lead"}, {"A", "ask-lead"},
		{"i", "digest"}, {"o", "open"}, {"y", "copy"}, {"n", "notes"}, {"e", "home-message"}, {"tab", "next-pane"},
		{"ctrl-r", "refresh"}, {",", "settings"},
	}
	switch detail, replies := containsPane(panes, PaneDetail), containsPane(panes, PaneReplies); {
	case detail && replies:
		entries = append(entries, [2]string{"d", "toggle detail replies"})
	case detail:
		entries = append(entries, [2]string{"d", "toggle detail"})
	case replies:
		entries = append(entries, [2]string{"d", "toggle replies"})
	}
	bindings := Bindings{}
	for _, entry := range entries {
		bindings[entry[0]] = presetAction(entry[1])
	}
	return bindings
}

// allTabPreset resolves home actions against the selected attention row.
func allTabPreset() Bindings {
	bindings := Bindings{}
	for _, entry := range [][2]string{
		{"tab", "next-pane"}, {"a", "annotate lead"}, {"e", "home-message"}, {"A", "home-write"}, {"i", "digest"},
		{"@", "home-pick"}, {"enter", "tab"}, {"double-click", "tab"}, {"ctrl-r", "refresh"}, {",", "settings"},
	} {
		bindings[entry[0]] = presetAction(entry[1])
	}
	return bindings
}

// effectiveBindings layers a section's bindings and drops the token
// window key when the meter is off.
func effectiveBindings(bindings Bindings, section Bindings, tokenRate bool) Bindings {
	extendBindings(bindings, section)
	dropUnbound(bindings)
	if !tokenRate {
		for event, action := range bindings {
			if action.Verb == "token-window" {
				delete(bindings, event)
			}
		}
	}
	return bindings
}

// validHost is a host template name.
func validHost(name string) bool {
	if len(name) < 1 || len(name) > 32 || !(name[0] >= 'a' && name[0] <= 'z') {
		return false
	}
	for _, b := range []byte(name[1:]) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
			return false
		}
	}
	return true
}

// ConfiguredBindings is [bind] without its host tables.
func (c *Config) ConfiguredBindings() (Bindings, *SquadError) {
	item := c.document.Get("bind")
	if item == nil {
		return Bindings{}, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`bind` must be a table of bindings.")
	}
	var entries []bindingEntry
	for _, event := range table.Keys() {
		value := table.Get(event)
		if _, nested := TableLike(value); nested {
			continue
		}
		entry := bindingEntry{event: event}
		if line, ok := value.(string); ok {
			entry.line = &line
		}
		entries = append(entries, entry)
	}
	bindings, problem := parseBindings(entries, "bind")
	if problem != "" {
		return nil, invalidConfig(problem)
	}
	return bindings, nil
}

// HostBindings is [bind.<host>] per host.
func (c *Config) HostBindings() (map[string]Bindings, *SquadError) {
	table, ok := TableLike(c.document.Get("bind"))
	hosts := map[string]Bindings{}
	if !ok {
		return hosts, nil
	}
	for _, host := range table.Keys() {
		entry := table.Get(host)
		if _, nested := TableLike(entry); !nested {
			continue
		}
		if !validHost(host) {
			return nil, invalidConfig("`bind." + host + "` is not a host name; a table in `bind` is named for a host such as `tmux`.")
		}
		bindings, err := bindingsTable(entry, "bind."+host)
		if err != nil {
			return nil, err
		}
		hosts[host] = bindings
	}
	return hosts, nil
}

// BoardBindings is the host preset under [bind].
func (c *Config) BoardBindings(tmux bool, panes []Pane) (Bindings, *SquadError) {
	bindings := presetBindings(tmux, panes)
	configured, err := c.ConfiguredBindings()
	if err != nil {
		return nil, err
	}
	extendBindings(bindings, configured)
	dropUnbound(bindings)
	return bindings, nil
}

// BindingsForTab adds a built-in or user tab's bindings.
func (c *Config) BindingsForTab(key string, tmux bool, panes []Pane) (Bindings, *SquadError) {
	settings, err := c.Tabs()
	if err != nil {
		return nil, err
	}
	if key == tabAll {
		bindings := allTabPreset()
		extendBindings(bindings, settings.All)
		dropUnbound(bindings)
		return bindings, nil
	}
	bindings, err := c.BoardBindings(tmux, panes)
	if err != nil {
		return nil, err
	}
	if key == tabLeads {
		extendBindings(bindings, settings.Leads)
	}
	if name, ok := userTabName(key); ok {
		for _, tab := range settings.User {
			if tab.Name == name {
				extendBindings(bindings, tab.Selection.Bind)
			}
		}
	}
	dropUnbound(bindings)
	return bindings, nil
}

// Description is the action as settings and help describe it.
func (a *Action) Description() string {
	target, hasTarget := "", false
	if len(a.Args) > 0 {
		target, hasTarget = a.Args[0].Literal()
	}
	switch {
	case a.UI != nil:
		return a.UI.description
	case a.Retired:
		return "retired action `" + a.Verb + "`"
	}
	switch a.Verb {
	case "unbound":
		return "no action: the key's default binding is removed"
	case "jump":
		if hasTarget && target == "lead" {
			return "go to the squad lead's pane"
		}
		return "go to the member's pane"
	case "swap":
		if !hasTarget {
			target = "selected"
		}
		return "swap the member into the " + target + " pane beside the board"
	case "toggle":
		var panes []string
		for _, arg := range a.Args {
			if name, ok := arg.Literal(); ok {
				panes = append(panes, name)
			}
		}
		names := ""
		if len(panes) == 1 {
			names = panes[0]
		} else if len(panes) > 1 {
			names = strings.Join(panes[:len(panes)-1], ", ") + " and " + panes[len(panes)-1]
		}
		noun := "panes"
		if len(panes) == 1 {
			noun = "pane"
		}
		return "fold or unfold the " + names + " " + noun
	case "annotate":
		if hasTarget && target == "member" {
			return "send the member a note"
		}
		return "write a note to the lead about this row"
	}
	return map[string]string{
		"back": "go back to the previous pane", "open": "open the member's link", "copy": "copy from the selected row",
		"notes": "show the lead's notes", "refresh": "refresh the board now", "token-window": "switch the token time window",
		"pick-tab": "pick or unpick a tab on this board", "theme": "pick a theme", "settings": "show settings, theme, view and token window",
		"view": "pick a pane layout", "run": "run your program for this member", "next-pane": "move to the next pane",
		"menu": "show actions for this row", "tab": "open the selected squad", "talk": "focus the member's message composer",
		"ask-lead": "ask the lead what waits on you", "home-message": "expand or collapse the selected row details",
		"view-reply": "view the selected row’s full reply", "home-write": "write to all HOME leads",
		"home-pick": "pick a HOME lead to write to", "reply": "focus the member's message composer",
		"update-status": "update the member's manual status", "digest": "change the member's digest",
	}[a.Verb]
}

// OpsKeyScope is where a workspace key applies.
type OpsKeyScope int

const (
	ScopeSquad OpsKeyScope = iota
	ScopeMember
	ScopeTerminal
	ScopePool
	ScopeReader
	ScopeOrchestration
)

var allKeyScopes = []OpsKeyScope{ScopeSquad, ScopeMember, ScopeTerminal, ScopePool, ScopeReader, ScopeOrchestration}

func (s OpsKeyScope) name() string {
	return [...]string{"squad", "member", "terminal", "pool", "reader", "orchestration"}[s]
}

const hostActionKey = "z"

// Default actions and their tables are immutable. WorkspaceKeys copies
// entries before applying host or section overrides.
var workspaceDefaults = func() [ScopeOrchestration + 1]Bindings {
	var tables [ScopeOrchestration + 1]Bindings
	for _, scope := range allKeyScopes {
		tables[scope] = buildDefaultBindings(scope)
	}
	return tables
}()

func defaultBindings(scope OpsKeyScope) Bindings { return workspaceDefaults[scope] }

func buildDefaultBindings(scope OpsKeyScope) Bindings {
	var entries [][2]string
	switch scope {
	case ScopeOrchestration:
		entries = [][2]string{
			{"1", "agents"}, {"2", "activity"}, {"up", "previous"}, {"down", "next"}, {"left", "fold"}, {"right", "expand"},
			{"home", "first"}, {"end", "last"}, {"b", "usage-controls"}, {"d", "digest-previous-window"}, {"$", "savings-unit"},
			{"[", "deck-previous"}, {"]", "deck-next"}, {"i", "digest-details"}, {"o", "digest"}, {"f", "focus-hour"},
			{"F", "end-focus"}, {"a", "allow-once"}, {"c", "owner-view"}, {"delete", "dismiss-suggestion"}, {"r", "release-held"},
			{"w", "why"}, {"tab", "orchestration-section"}, {"backtab", "orchestration-section"}, {"e", "orchestration-edit"},
			{"n", "job-new"}, {"space", "plan-toggle"}, {"enter", "plan-only"}, {"/", "search"}, {"?", "help"}, {"q", "quit"},
			{"ctrl-r", "refresh"}, {",", "settings"}, {"g", "open-web"},
		}
	case ScopeReader:
		entries = [][2]string{
			{"1", "agents"}, {"2", "activity"}, {"]", "digest-details"}, {"K", "keep-message"}, {"up", "scroll-up"}, {"k", "scroll-up"},
			{"down", "scroll-down"}, {"j", "scroll-down"}, {"pageup", "scroll-page-up"}, {"pagedown", "scroll-page-down"},
			{"home", "scroll-top"}, {"end", "scroll-bottom"}, {"tab", "next-pane"}, {"backtab", "next-pane"}, {"?", "help"},
			{"q", "quit"}, {"ctrl-r", "refresh"}, {",", "settings"}, {"enter", "talk"}, {"o", "open"}, {"D", "digest"},
			{"c", "timers"}, {"ctrl-l", "member-checklist"}, {"T", "pane-talk"}, {"M", "pane-measure"}, {"ctrl-g", "member-back"},
			{"ctrl-k", "keep-reply"},
		}
	default:
		entries = [][2]string{
			{"1", "agents"}, {"2", "activity"}, {"up", "previous"}, {"down", "next"}, {"left", "fold"}, {"right", "expand"},
			{"pageup", "page-up"}, {"pagedown", "page-down"}, {"home", "first"}, {"end", "last"}, {"]", "digest-details"},
			{"enter", "inspect"}, {"double-click", "inspect"}, {"/", "search"}, {"?", "help"}, {"q", "quit"}, {"tab", "next-pane"},
			{"backtab", "next-pane"}, {"ctrl-r", "refresh"}, {"ctrl-g", "member-back"}, {",", "settings"}, {"c", "timers"},
			{"T", "pane-talk"}, {"M", "pane-measure"}, {"u", "unread"}, {"l", "member-label"}, {"esc", "clear-scope"},
			{"h", "reveal-hidden"},
		}
	}
	switch scope {
	case ScopeSquad:
		// e renames or edits everywhere; a squad's rename is in its manage menu.
		entries = append(entries, [][2]string{{hostActionKey, "jump"}, {"o", "open"}, {"D", "digest"}, {"e", "manage"},
			{"N", "create-squad"}, {"H", "hide-squad"}, {"S", "show-squad"}, {"x", "delete-squad"}}...)
	case ScopeMember:
		entries = append(entries, [][2]string{{"e", "rename"}, {"enter", "talk"}, {"ctrl-k", "keep-reply"}, {hostActionKey, "jump"},
			{"o", "open"}, {"x", "remove-member"}, {"ctrl-l", "member-checklist"}, {"m", "order-member"}, {"D", "digest"},
			{"t", "terminal-new"}}...)
	case ScopeTerminal:
		entries = append(entries, [][2]string{{"t", "terminal-new"}, {"enter", "terminal-type"}, {"double-click", "terminal-type"},
			{"z", "terminal-full-screen"}, {"e", "terminal-rename"}, {"x", "terminal-close"}}...)
	case ScopePool:
		entries = append(entries, [][2]string{{"e", "manage"}, {"N", "create-squad"}}...)
	}
	if scope == ScopeSquad || scope == ScopeMember || scope == ScopePool {
		entries = append(entries, [][2]string{{"n", "new-member"}, {"s", "discover-agents"}}...)
	}
	if scope != ScopeOrchestration {
		entries = append(entries, [][2]string{{"w", "workspace-snapshots"}, {"g", "open-web"}, {"y", "copy"}}...)
	}
	entries = append(entries, [][2]string{{"!", "run-command"}, {"！", "run-command"}}...)
	bindings := Bindings{}
	for _, entry := range entries {
		bindings[entry[0]] = presetAction(entry[1])
	}
	return bindings
}

// admitWorkspaceAction refuses actions the workspace no longer runs.
func admitWorkspaceAction(action *Action, path string) *SquadError {
	if action.Retired {
		instead := map[string]string{"overview": "the Overview tab was merged into Agents; use 'agents'", "overview-view": "Agents now shows the squad tree",
			"edit": "use 'rename' instead"}[action.Verb]
		if instead == "" {
			instead = "Agents now shows the squad tree"
		}
		return invalidConfig("`" + path + "`: '" + action.Verb + "' is retired; " + instead + ". The authored binding is preserved for migration.")
	}
	switch action.Verb {
	case "toggle", "tab", "ask-lead", "home-message", "home-write", "home-pick", "pick-tab", "view", "notes":
		if action.UI == nil {
			return invalidConfig("`" + path + "`: '" + action.Text + "' belongs to the retired squad-tab/HOME/notebook layout. Select a squad or named lead/member in the workspace; choose a new binding explicitly.")
		}
	}
	if action.Verb == "jump" && len(action.Args) > 0 {
		if target, ok := action.Args[0].Literal(); ok && target == "lead" {
			return invalidConfig("`" + path + "`: select the named lead row, then bind jump; implicit lead targeting is retired.")
		}
	}
	return nil
}

// WorkspaceKeys is one scope's effective keys and where each comes from.
type WorkspaceKeys struct {
	Bindings Bindings
	Sources  map[string]string
}

// bindingProjection owns the unfiltered table. Settings can replace entries
// in place, so identity of the containing map is insufficient.
type bindingProjection struct {
	tab       OpsTab
	scope     OpsKeyScope
	target    bool
	input     WorkspaceKeys
	effective Bindings
}

func (p *bindingProjection) resolve(keys WorkspaceKeys, tab OpsTab, scope OpsKeyScope, target bool) Bindings {
	if p.effective != nil && p.tab == tab && p.scope == scope && p.target == target &&
		(p.input.Sources == nil) == (keys.Sources == nil) &&
		maps.Equal(p.input.Bindings, keys.Bindings) && maps.Equal(p.input.Sources, keys.Sources) {
		return p.effective
	}
	*p = bindingProjection{
		tab: tab, scope: scope, target: target,
		input:     WorkspaceKeys{Bindings: maps.Clone(keys.Bindings), Sources: maps.Clone(keys.Sources)},
		effective: maps.Clone(keys.Bindings),
	}
	if keys.Sources != nil {
		if p.effective == nil {
			p.effective = Bindings{}
		}
		defaults := defaultBindings(scope)
		for event, action := range factoryActions(tab, target) {
			source, sourced := keys.Sources[event]
			unchanged := keys.Bindings[event] == nil && defaults[event] == nil || sameAction(keys.Bindings[event], defaults[event])
			factory := event == hostActionKey || tab == TabActivity && event == "u" || tab == TabAgents && event == "b"
			if unchanged && (sourced && source == "workspace default" || factory && !sourced) {
				p.effective[event] = action
			}
		}
	}
	return p.effective
}

// WorkspaceKeys layers [bind], the host's table and a section's bindings
// over the scope's defaults. Migration notices belong to the board.
func (c *Config) WorkspaceKeys(scope OpsKeyScope, host string, section Bindings) (WorkspaceKeys, *SquadError) {
	effective, sources := Bindings{}, map[string]string{}
	for key, action := range defaultBindings(scope) {
		effective[key], sources[key] = action, "workspace default"
	}
	configured, err := c.ConfiguredBindings()
	if err != nil {
		return WorkspaceKeys{}, err
	}
	hosts, err := c.HostBindings()
	if err != nil {
		return WorkspaceKeys{}, err
	}
	extendBindings(configured, hosts[host])
	extendBindings(configured, section)
	for _, key := range sortedEvents(configured) {
		action := configured[key]
		if action.Verb == "unbound" {
			delete(effective, key)
			delete(sources, key)
			continue
		}
		if admitWorkspaceAction(action, "bind."+key) != nil {
			if action.Retired {
				delete(effective, key)
				delete(sources, key)
			}
			continue
		}
		source := "bind." + key
		if _, ok := section[key]; ok {
			source = "selected squad section.bind"
		} else if _, ok := hosts[host][key]; ok && host != "" {
			source = "bind." + host + "." + key
		}
		effective[key], sources[key] = action, source
	}
	return WorkspaceKeys{effective, sources}, nil
}

type keyRow struct {
	action, keys, source, description string
	editable                          bool
}

const keysPrefix = "keys."

func (c *Config) scopeKeys() ([]WorkspaceKeys, *SquadError) {
	var scopes []WorkspaceKeys
	for _, scope := range allKeyScopes {
		keys, err := c.WorkspaceKeys(scope, "", nil)
		if err != nil {
			return nil, err
		}
		scopes = append(scopes, keys)
	}
	return scopes, nil
}

// rebindable is every action a workspace default binds, by its text.
func rebindable() map[string]*Action {
	actions := map[string]*Action{}
	for _, scope := range allKeyScopes {
		for _, action := range defaultBindings(scope) {
			actions[action.Text] = action
		}
	}
	return actions
}

func keyHolders(scopes []WorkspaceKeys, action string) map[string]string {
	held := map[string]string{}
	for _, keys := range scopes {
		for _, key := range sortedEvents(keys.Bindings) {
			if keys.Bindings[key].Text == action {
				if _, ok := held[key]; !ok {
					held[key] = keys.Sources[key]
				}
			}
		}
	}
	return held
}

func singleHolder(scopes []WorkspaceKeys, action string, held map[string]string) (string, *SquadError) {
	if len(held) > 1 {
		return "", invalidConfig("`" + action + "` has several keys; edit them in ops.toml.")
	}
	for old := range held {
		for _, keys := range scopes {
			if bound, ok := keys.Bindings[old]; ok && bound.Text != action {
				return "", invalidConfig("`" + old + "` runs different actions in different places; edit it in ops.toml.")
			}
		}
		return old, nil
	}
	return "", nil
}

func (c *Config) keyRows() ([]keyRow, *SquadError) {
	scopes, err := c.scopeKeys()
	if err != nil {
		return nil, err
	}
	actions := rebindable()
	names := make([]string, 0, len(actions))
	for name := range actions {
		names = append(names, name)
	}
	sort.Strings(names)
	var rows []keyRow
	for _, name := range names {
		held := keyHolders(scopes, name)
		_, problem := singleHolder(scopes, name, held)
		keys := make([]string, 0, len(held))
		distinct := map[string]bool{}
		for key, source := range held {
			keys = append(keys, key)
			distinct[source] = true
		}
		sort.Strings(keys)
		source := "several"
		switch {
		case len(held) == 0:
			source = "unbound"
		case len(distinct) == 1:
			for one := range distinct {
				source = one
			}
		}
		text := "(none)"
		if len(keys) > 0 {
			text = strings.Join(keys, ", ")
		}
		rows = append(rows, keyRow{name, text, source, actions[name].Description(), problem == nil})
	}
	return rows, nil
}

// rebindOld is the one key that runs action, refusing ambiguous keys.
func (c *Config) rebindOld(action string) (string, *SquadError) {
	if _, ok := rebindable()[action]; !ok {
		return "", invalidConfig("`" + action + "` is not an action with a key.")
	}
	scopes, err := c.scopeKeys()
	if err != nil {
		return "", err
	}
	return singleHolder(scopes, action, keyHolders(scopes, action))
}
