package ops

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// Editing one setting from `config set` or the board's settings page
// (config/edit.rs, config/rebind.rs): a validated disposable draft and the
// existing compare-and-swap writer.

func settingPath(squad *string, key string) ([]string, *SquadError) {
	if !settingKeyInScope(key, squad) {
		return nil, settingRefusal(key, squad)
	}
	if squad != nil && !validSquadName(*squad) {
		return nil, squadNameInvalid(*squad)
	}
	var path []string
	if squad != nil && !strings.HasPrefix(key, "tabs.") {
		path = []string{"squad", *squad}
	}
	return append(path, strings.Split(key, ".")...), nil
}

// settingRefusal tells an unknown key from one that needs another scope.
func settingRefusal(key string, squad *string) *SquadError {
	name := "x"
	switch {
	case squad == nil && settingKeyInScope(key, &name):
		return invalidConfig("`" + key + "` belongs to one squad. Say which one with --squad <name>.")
	case squad != nil && settingKeyInScope(key, nil):
		return invalidConfig("`" + key + "` is one setting for all squads. Leave out --squad.")
	}
	return invalidConfig("There is no setting `" + key + "` to change here. See the settings: tmt ops squad config show")
}

// parseSettingValue is the TOML value text for key's CLI text.
func parseSettingValue(key, text string) (string, *SquadError) {
	switch key {
	case "board.startup_tab":
		tab := map[string]string{"last": "last", "overview": "agents", "agents": "agents", "1": "agents", "activity": "activity", "2": "activity"}[text]
		if tab == "" {
			return "", invalidConfig("`board.startup_tab` must be last, agents or activity (overview opens agents).")
		}
		return tomlString(tab), nil
	case "board.live_window":
		if _, ok := parseLiveWindow(text); !ok {
			return "", invalidConfig(liveWindowError)
		}
		return tomlString(text), nil
	case "board.live_board", "reminders.enabled", "idle_alert.enabled":
		if text != "true" && text != "false" {
			return "", invalidConfig("`" + key + "` must be true or false.")
		}
		return text, nil
	case "board.sizes", "board.panes", "board.hidden_columns", "tabs.order", "tabs.hide", "opener":
	default:
		return tomlString(text), nil
	}
	notArray := invalidConfig("`" + key + "` must be a JSON array.")
	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	decoder.UseNumber()
	var parsed any
	if decoder.Decode(&parsed) != nil || decoder.More() {
		return "", notArray
	}
	if _, err := decoder.Token(); err == nil {
		return "", notArray
	}
	list, ok := parsed.([]any)
	if !ok {
		return "", notArray
	}
	items := make([]any, len(list))
	for i, item := range list {
		switch value := item.(type) {
		case string:
			items[i] = value
		case json.Number:
			n, err := strconv.ParseInt(value.String(), 10, 64)
			if err != nil {
				return "", invalidConfig("`" + key + "` entries must be strings or whole numbers.")
			}
			items[i] = n
		default:
			return "", invalidConfig("`" + key + "` entries must be strings or whole numbers.")
		}
	}
	if key == "opener" {
		// The same argv rules the file is read with.
		if _, err := programItem(items, "opener"); err != nil {
			return "", err
		}
	}
	return tomlArray(items), nil
}

// editDraft parses the original bytes for an edit.
func (c *Config) editDraft() (*editDocument, *SquadError) {
	document, err := parseEditDocument(string(c.original))
	if err != nil {
		return nil, invalidConfig(c.path + ": " + err.Error())
	}
	return document, nil
}

// indexSet is toml_edit's `document[a][b][c] = value`: missing tables
// become inline tables.
func (d *editDocument) indexSet(path []string, raw string) error {
	table := d.root
	for index, name := range path[:len(path)-1] {
		item := table.get(name)
		if item == nil {
			child := &editTable{preamble: ptr("")}
			item = &editItem{value: &editValue{raw: "{}", inline: child}}
			table.insert(&editKey{name: name}, item)
		}
		if table = item.tableLike(); table == nil {
			return errNotTable(path[:index+1])
		}
	}
	table.insert(&editKey{name: path[len(path)-1]}, &editItem{value: &editValue{raw: raw}})
	return nil
}

func pathError(err error, suffix string) *SquadError {
	if failure, ok := err.(editPathError); ok {
		return invalidConfig("`" + strings.Join(failure.path, ".") + "` must be a table to " + suffix + ".")
	}
	return nil
}

// materializeSimpleSplit writes the resolved layout, direction, panes and
// sizes so one simple-split edit keeps the others.
func (c *Config) materializeSimpleSplit(document *editDocument, name string) *SquadError {
	board, err := c.Board(name)
	if err != nil {
		return err
	}
	layout, err := c.Layout(name)
	if err != nil {
		return err
	}
	if c.configItem("squad", name, "layout") == nil {
		if problem := document.indexSet([]string{"squad", name, "layout"}, tomlString(string(layout))); problem != nil {
			return pathError(problem, "edit this setting")
		}
	}
	resolved, _ := board.Split.Value().(*Object)
	for _, field := range []string{"direction", "panes", "sizes"} {
		if c.configItem("squad", name, "board", field) != nil {
			continue
		}
		text, ok := Str(resolved.Get(field))
		if !ok {
			text = Encode(resolved.Get(field))
		}
		raw, err := parseSettingValue("board."+field, text)
		if err != nil {
			return err
		}
		if problem := document.insertSetting([]string{"squad", name, "board", field}, raw); problem != nil {
			return pathError(problem, "edit this setting")
		}
	}
	return nil
}

func (c *Config) validateSettingDraft(squad *string, global bool) *SquadError {
	// Validate the global layer even if the chosen squad masks it.
	if _, _, err := c.RefreshSetting(""); err != nil {
		return err
	}
	if _, err := c.configProgram("opener"); err != nil {
		return err
	}
	if _, err := c.AskLead(""); err != nil {
		return err
	}
	if _, err := c.Tabs(); err != nil {
		return err
	}
	if _, err := c.Settings(squad, false, nil); err != nil {
		return err
	}
	if squads, ok := TableLike(c.document.Get("squad")); global && ok {
		for _, name := range squads.Keys() {
			if _, err := c.Settings(&name, false, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// PreviewSetting is the validated draft with key set to text.
func (c *Config) PreviewSetting(squad *string, key, text string) (*Config, *SquadError) {
	if action, ok := strings.CutPrefix(key, keysPrefix); ok {
		return c.previewRebind(action, text)
	}
	path, err := settingPath(squad, key)
	if err != nil {
		return nil, err
	}
	if !c.CanEditSetting(key, squad) {
		return nil, invalidConfig("Nested board layouts are read-only; edit the split tree in ops.toml.")
	}
	if key == "board.view" {
		scope := ViewScope{}
		if squad != nil {
			scope.Squad = *squad
		}
		view, ok := parseViewName(text)
		if !ok {
			return nil, invalidConfig("`board.view` must name a factory view.")
		}
		document, err := c.viewDraft(scope, view)
		if err != nil {
			return nil, err
		}
		draft, err := c.draftConfig(document)
		if err != nil {
			return nil, err
		}
		return draft, draft.validateSettingDraft(squad, squad == nil)
	}
	raw, err := parseSettingValue(key, text)
	if err != nil {
		return nil, err
	}
	document, err := c.editDraft()
	if err != nil {
		return nil, err
	}
	if key == "board.direction" || key == "board.sizes" || key == "board.panes" {
		if err := c.materializeSimpleSplit(document, *squad); err != nil {
			return nil, err
		}
	}
	if problem := document.insertSetting(path, raw); problem != nil {
		return nil, pathError(problem, "edit this setting")
	}
	draft, err := c.draftConfig(document)
	if err != nil {
		return nil, err
	}
	return draft, draft.validateSettingDraft(squad, path[0] != "squad")
}

// publish writes draft's bytes and reports whether they changed.
func (c *Config) publish(draft *Config) (bool, *SquadError) {
	changed := string(draft.original) != string(c.original)
	document, err := draft.editDraft()
	if err != nil {
		return false, err
	}
	return changed, c.write(func(edit *editDocument) *SquadError {
		*edit = *document
		return nil
	})
}

// SetSetting writes key for squad (nil: board defaults).
func (c *Config) SetSetting(squad *string, key, text string) (bool, *SquadError) {
	draft, err := c.PreviewSetting(squad, key, text)
	if err != nil {
		return false, err
	}
	return c.publish(draft)
}

// BindingLocation is where a binding is authored: [bind] (zero), a host,
// or a squad section's bind table.
type BindingLocation struct {
	Host    string
	Section *SectionLocation
}

// SectionLocation is one squad section by index.
type SectionLocation struct {
	Squad string
	Index int
}

func (l BindingLocation) equal(other BindingLocation) bool {
	if (l.Section == nil) != (other.Section == nil) {
		return false
	}
	return l.Host == other.Host && (l.Section == nil || *l.Section == *other.Section)
}

// label names the binding as ops.toml spells it.
func (l BindingLocation) label(event string) string {
	switch {
	case l.Section != nil:
		return "squad." + l.Section.Squad + ".section[" + strconv.Itoa(l.Section.Index) + "].bind." + defaultKeyRepr(event)
	case l.Host == "":
		return "bind." + defaultKeyRepr(event)
	}
	return "bind." + l.Host + "." + defaultKeyRepr(event)
}

func (c *Config) bindingAt(location BindingLocation, event string) (*Action, *SquadError) {
	if location.Section != nil {
		sections, err := c.Sections(location.Section.Squad)
		if err != nil || location.Section.Index >= len(sections) {
			return nil, err
		}
		return sections[location.Section.Index].Bind[event], nil
	}
	if location.Host == "" {
		bindings, err := c.ConfiguredBindings()
		if err != nil {
			return nil, err
		}
		return bindings[event], nil
	}
	hosts, err := c.HostBindings()
	if err != nil {
		return nil, err
	}
	return hosts[location.Host][event], nil
}

// ensureTable creates missing plain tables along path, as
// `document[key] = Item::Table(Table::new())` does.
func (d *editDocument) ensureTable(path []string) *editTable {
	table := d.root
	for _, name := range path {
		item := table.get(name)
		if item == nil {
			item = &editItem{table: &editTable{}}
			table.insert(&editKey{name: name}, item)
		}
		if table = item.tableLike(); table == nil {
			return nil
		}
	}
	return table
}

// PreviewBinding sets (text) or removes (nil) event at location.
func (c *Config) PreviewBinding(location BindingLocation, event string, text *string) (*Config, *SquadError) {
	if !validEvent(event) {
		return nil, invalidConfig("This event is reserved or unavailable.")
	}
	var action *Action
	if text != nil {
		parsed, problem := ParseAction(*text)
		if problem != "" {
			return nil, invalidConfig(problem)
		}
		if err := admitWorkspaceAction(parsed, location.label(event)); err != nil {
			return nil, err
		}
		action = parsed
	}
	if action == nil {
		existing, err := c.bindingAt(location, event)
		if err != nil {
			return nil, err
		}
		if existing == nil {
			return c.draftConfigFrom(c.original)
		}
	}
	// Section binding writes join with the board's binding editor input.
	if location.Section != nil || location.Host != "" && !validHost(location.Host) {
		return nil, invalidConfig("Invalid binding location.")
	}
	document, err := c.editDraft()
	if err != nil {
		return nil, err
	}
	path := []string{"bind"}
	if location.Host != "" {
		path = append(path, location.Host)
	}
	table := document.ensureTable(path)
	if table == nil {
		if location.Host != "" {
			return nil, invalidConfig("Invalid host binding table.")
		}
		return nil, invalidConfig("Invalid bind table.")
	}
	if action != nil {
		value := &editValue{raw: tomlString(action.Text)}
		if old := table.get(event); old != nil && old.value != nil {
			value.decor = old.value.decor
		}
		table.insert(&editKey{name: event}, &editItem{value: value})
	} else {
		table.remove(event)
	}
	draft, err := c.draftConfig(document)
	if err != nil {
		return nil, err
	}
	if _, err := draft.ConfiguredBindings(); err != nil {
		return nil, err
	}
	if _, err := draft.HostBindings(); err != nil {
		return nil, err
	}
	if _, err := draft.Tabs(); err != nil {
		return nil, err
	}
	return draft, nil
}

func (c *Config) draftConfigFrom(original []byte) (*Config, *SquadError) {
	draft := *c
	return &draft, nil
}

// previewRebind moves action to key: the new key binds it and the old
// key is removed, or unbound when it was a default.
func (c *Config) previewRebind(action, key string) (*Config, *SquadError) {
	old, err := c.rebindOld(action)
	if err != nil {
		return nil, err
	}
	if !validEvent(key) || strings.Contains(key, "click") {
		return nil, invalidConfig("`" + key + "` is not a key a binding can use.")
	}
	if old == key {
		// Opening the editor previews the current key; it changes nothing.
		return c.draftConfigFrom(c.original)
	}
	scopes, err := c.scopeKeys()
	if err != nil {
		return nil, err
	}
	for i, keys := range scopes {
		if bound, ok := keys.Bindings[key]; ok {
			return nil, invalidConfig("`" + key + "` already runs `" + bound.Text + "` in " + allKeyScopes[i].name() + "; pick another key.")
		}
	}
	global := BindingLocation{}
	draft, err := c.PreviewBinding(global, key, &action)
	if err != nil || old == "" {
		return draft, err
	}
	if existing, err := c.bindingAt(global, old); err != nil {
		return nil, err
	} else if existing != nil {
		if draft, err = draft.PreviewBinding(global, old, nil); err != nil {
			return nil, err
		}
	}
	for _, scope := range allKeyScopes {
		if _, ok := defaultBindings(scope)[old]; ok {
			unbound := "unbound"
			return draft.PreviewBinding(global, old, &unbound)
		}
	}
	return draft, nil
}

// savedNotice tells that a simple-split edit saved the whole split.
func (c *Config) savedNotice(squad *string, key string) (string, *SquadError) {
	if key != "board.direction" && key != "board.sizes" && key != "board.panes" {
		return "", nil
	}
	layout, err := c.Layout(*squad)
	if err != nil {
		return "", err
	}
	return "Saved layout " + string(layout) + " and its split (direction, panes, sizes) to ops.toml. Later preset changes won't override them.", nil
}
