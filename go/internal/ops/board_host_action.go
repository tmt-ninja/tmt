package ops

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The binding editor's held selection and destination (board/settings/
// host_action.rs): every key for the selected occurrence, with an inert
// preview of what each binding does for the opening sample. The z presets
// share it. Saving joins with the input port.

type hostSelection struct {
	row, recipient *Object
	factory        Bindings
	squad          string
	scope          OpsKeyScope
	driver         string
	ops            *Object
}

type hostAction struct {
	quick       bool
	buttons     []*tui.Rect
	footerFocus int // 0 for fields, 1 for Save, 2 for Back
	selection   hostSelection
	boardPane   *string
	destination *BindingLocation
}

// hostActionSelection is the occurrence the editor opens on.
func (a *boardApp) hostActionSelection() hostSelection {
	snapshot := a.snapshot()
	var recipient *Object
	if target := a.messageTarget(); target != nil && snapshot != nil {
		recipient = snapshot.Rows[*target]
	}
	row := a.selectedRow()
	sample := recipient
	if sample == nil {
		sample = row
	}
	factory := Bindings{}
	for event, action := range defaultBindings(a.scope()) {
		factory[event] = action
	}
	for event, action := range a.factoryActions() {
		factory[event] = action
	}
	squad := ""
	if target := a.workspace.Selected; target != nil && snapshot != nil && (target.Kind == TargetSquad || target.HasRoom) {
		for _, each := range snapshot.Roster.Squads {
			if each.RoomID == target.Room {
				squad = each.Name
			}
		}
	}
	return hostSelection{row: row, recipient: recipient, factory: factory, squad: squad, scope: a.scope(), driver: a.driver,
		ops: a.parameterObservations(sample)}
}

func (h *hostAction) sample() *Object {
	if h.selection.recipient != nil {
		return h.selection.recipient
	}
	return h.selection.row
}

func (h *hostAction) parameters() TemplateParameters {
	return TemplateParameters{Row: h.sample(), Ops: h.selection.ops, BoardPane: h.boardPane}
}

func (h *hostAction) locations(config *Config) []BindingLocation {
	locations, err := config.BindingLocations(h.selection.row, h.selection.recipient, h.selection.squad)
	if err != nil {
		panic("validated locations: " + err.Message)
	}
	return locations
}

// settings are the editor's rows: z first, then authored or bound keys.
func (h *hostAction) settings(config *Config) (*BoardSettings, *SquadError) {
	locations := h.locations(config)
	settings, err := config.Settings(nil, false, nil)
	if err != nil {
		return nil, err
	}
	settings.Entries = nil
	keys, err := config.LocationKeys(h.selection.scope, locations)
	if err != nil {
		return nil, err
	}
	events, err := config.BindingEvents(locations)
	if err != nil {
		return nil, err
	}
	type bound struct {
		event    string
		resolved ResolvedBinding
	}
	var bindings []bound
	for _, event := range events {
		resolved, err := config.BindingIn(keys, locations, event, h.selection.factory)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, bound{event, resolved})
	}
	rank := func(b bound) (bool, bool) {
		return b.event != hostActionKey, b.resolved.Action == nil && b.resolved.Authored == nil
	}
	sort.SliceStable(bindings, func(i, j int) bool {
		ai, bi := rank(bindings[i])
		aj, bj := rank(bindings[j])
		if ai != aj {
			return !ai
		}
		if bi != bj {
			return !bi
		}
		return bindings[i].event < bindings[j].event
	})
	for _, item := range bindings {
		source := "workspace default"
		if item.resolved.Owner != nil {
			source = item.resolved.Owner.label(item.event)
		}
		var value any
		if item.resolved.Action != nil {
			value = item.resolved.Action.Text
		}
		settings.push("bind."+item.event, value, source)
		entry := &settings.Entries[len(settings.Entries)-1]
		entry.Editable = true
		action := item.resolved.Authored
		if action == nil {
			action = item.resolved.Action
		}
		if action == nil {
			continue
		}
		availability := ""
		if admitWorkspaceAction(action, entry.Key) != nil {
			availability = "Retired or unavailable authored action: " + action.Text
		} else if preview, problem := h.preview(action.Text); problem != "" {
			availability = "Preview unavailable: " + problem
		} else {
			availability = preview
		}
		entry.Description = availability + " · opening sample: " + h.name()
	}
	return settings, nil
}

// begin sets the destination to the event's winner, else [bind].
func (h *hostAction) begin(config *Config, event string) {
	resolved, err := config.Binding(h.selection.scope, h.locations(config), event, h.selection.factory)
	if err != nil {
		panic("validated bindings: " + err.Message)
	}
	h.destination = &BindingLocation{}
	if resolved.Owner != nil {
		h.destination = resolved.Owner
	}
}

// cycleDestination steps through the locations.
func (h *hostAction) cycleDestination(config *Config, forward bool) {
	locations := h.locations(config)
	count, next := len(locations), 0
	for index := range locations {
		if h.destination != nil && locations[index].equal(*h.destination) {
			next = (index + count - 1) % count
			if forward {
				next = (index + 1) % count
			}
		}
	}
	h.destination = &locations[next]
}

func locationIndex(locations []BindingLocation, location BindingLocation) int {
	for index := range locations {
		if locations[index].equal(location) {
			return index
		}
	}
	return -1
}

func (h *hostAction) destinationNotice(config *Config, event string) string {
	locations := h.locations(config)
	resolved, err := config.Binding(h.selection.scope, locations, event, h.selection.factory)
	if err != nil {
		panic("validated bindings: " + err.Message)
	}
	masked := ""
	if winner := resolved.Owner; winner != nil && locationIndex(locations, *winner) > locationIndex(locations, *h.destination) {
		masked = "; still masked by " + winner.label(event)
	}
	return "Save to " + h.destination.label(event) + masked + " · opening sample"
}

func (h *hostAction) name() string {
	if h.selection.recipient != nil {
		if name, ok := h.selection.recipient.Get("name").(string); ok {
			return sanitize(name)
		}
	}
	return "(no agent selected)"
}

func (h *hostAction) title(label string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;").Replace(label + " · " + h.name())
}

func (h *hostAction) meaning(line string) string {
	name := h.name()
	action, problem := ParseAction(line)
	if problem == "" {
		switch {
		case action.Verb == "jump" && len(action.Args) == 0:
			return "Focus " + name
		case action.Verb == "swap":
			direction, _ := action.Args[0].Literal()
			return "Swap " + name + " into the pane " + map[string]string{"left": "left of", "right": "right of", "up": "above", "down": "below"}[direction] + " the board"
		case action.Verb != "run":
			return workspaceDescription(action)
		}
	}
	return "Run a custom command for " + name
}

// hostPicks are the z presets, the current one marked.
func hostPicks(current string) []settingsPick {
	action, problem := ParseAction(current)
	var picks []settingsPick
	for _, pick := range [][2]string{{"host-focus", "Focus agent"}, {"host-left", "Swap beside board: left"}, {"host-right", "Swap beside board: right"},
		{"host-up", "Swap beside board: up"}, {"host-down", "Swap beside board: down"}, {"host-custom", "Custom command"}} {
		matched := false
		if problem == "" {
			switch {
			case pick[0] == "host-focus" && action.Verb == "jump":
				matched = len(action.Args) == 0
			case pick[0] == "host-custom" && action.Verb == "run":
				matched = true
			case action.Verb == "swap":
				direction, _ := action.Args[0].Literal()
				matched = strings.TrimPrefix(pick[0], "host-") == direction
			}
		}
		value := ""
		if matched {
			value = "(current)"
		}
		picks = append(picks, settingsPick{id: pick[0], name: pick[1], value: value})
	}
	return picks
}

// pick is the line a preset edits.
func (h *hostAction) pick(id, current string) (string, bool) {
	switch id {
	case "host-focus":
		return "jump", true
	case "host-left", "host-right", "host-up", "host-down":
		return "swap " + strings.TrimPrefix(id, "host-"), true
	case "host-custom":
		if action, problem := ParseAction(current); problem == "" && action.Verb == "run" {
			return current, true
		}
		return "run ", true
	}
	return "", false
}

// preview is what a line does for the opening sample, or why not.
func (h *hostAction) preview(line string) (string, string) {
	action, problem := ParseAction(line)
	if problem != "" {
		return "", problem
	}
	if actsOnMember(action) && h.selection.recipient == nil {
		return "", "Select a visible named member before running this action."
	}
	row := h.sample()
	if row == nil {
		return "", "Select a row."
	}
	parameters := h.parameters()
	switch action.Verb {
	case "run":
		var argv []string
		for _, arg := range action.Args {
			value, problem := arg.Argument(parameters)
			if problem != "" {
				return "", problem
			}
			argv = append(argv, rustDebugString(value))
		}
		return "argv [" + strings.Join(argv, ", ") + "]", ""
	case "swap":
		id, ok := row.Get("id").(string)
		if !ok {
			return "", "No identity UUID."
		}
		direction, _ := action.Args[0].Literal()
		return "tmt focus " + id + " --into " + direction + " --json", ""
	case "jump":
		if len(action.Args) > 0 {
			return "", "This binding targets the squad lead; Focus agent is a different preset."
		}
		host, _ := Str(Path(row, "pane", "location", "host"))
		if jumpUsesBoard(h.selection.driver, host) {
			return "UI: open " + boardJumpView(row, host) + " (no shell command)", ""
		}
		id, problem := hostFocusID(row, h.selection.driver)
		if problem != "" {
			return "", problem
		}
		return "tmt focus " + id + " --json", ""
	case "copy":
		text, problem := action.Args[0].Fill(parameters)
		if problem != "" {
			return "", problem
		}
		return "Copy " + rustDebugString(text), ""
	case "open":
		var link string
		if len(action.Args) > 0 {
			filled, problem := action.Args[0].Fill(parameters)
			if problem != "" {
				return "", problem
			}
			link = filled
		} else {
			found, ok := defaultLink(row)
			if !ok {
				return "", "This row has no link field."
			}
			link = found
		}
		if _, err := webLink(link); err != nil {
			return "", err.Error()
		}
		return "Open " + rustDebugString(link), ""
	}
	return "UI: " + workspaceDescription(action) + " (no shell command)", ""
}

func boardJumpView(row *Object, host string) string {
	if host == builtInHost || host == tmuxHost && Path(row, "presence") == "active" {
		return "member terminal"
	}
	return "conversation"
}

// hostFocusID is overview::actions::host: the focus target on the driver.
func hostFocusID(row *Object, driver string) (string, string) {
	host, _ := Str(Path(row, "pane", "location", "host"))
	if jumpUsesBoard(driver, host) {
		return "", "opens the " + boardJumpView(row, host)
	}
	switch {
	case host != "" && host == driver:
		if presence, _ := row.Get("presence").(string); presence != "active" {
			return "", "target is offline or stale"
		}
		id, ok := row.Get("id").(string)
		if !ok {
			return "", "target UUID unavailable"
		}
		return id, ""
	case host == "herdr":
		return "", "Herdr focus is unavailable"
	}
	return "", "binding host unavailable"
}

// openHostActionOverlay is Overlay::open_host_action.
func openHostActionOverlay(config *Config, selection hostSelection, boardPane *string) (*settingsOverlay, *SquadError) {
	host := &hostAction{selection: selection, boardPane: boardPane}
	settings, err := host.settings(config)
	if err != nil {
		return nil, err
	}
	overlay := newSettingsOverlay(settings)
	current, _ := settings.Entries[0].Value.(string)
	overlay.picks = hostPicks(current)
	overlay.ui = newPickerState(settingsListRows(settings, overlay.picks, nil))
	for _, entry := range settings.Entries {
		if entry.Source != "workspace default" {
			overlay.overrides[entry.Key] = true
		}
	}
	overlay.config, overlay.host = config, host
	return overlay, nil
}

func (o *settingsOverlay) selectedPick() *settingsPick {
	selected, _ := o.ui.list.Selected()
	for index := range o.picks {
		if "pick:"+o.picks[index].id == selected {
			return &o.picks[index]
		}
	}
	return nil
}

// The toolbar starts at the z presets. Keep the full settings projection
// for validation and authoring, but don't page through unrelated key slots.
func (o *settingsOverlay) hostList(quick bool) {
	o.host.quick = quick
	current, _ := o.entry("bind." + hostActionKey).Value.(string)
	o.picks = hostPicks(current)
	rows := o.settings
	if quick {
		o.picks = append(o.picks, settingsPick{id: "all-bindings", name: "All bindings…"})
		rows = &BoardSettings{}
	}
	o.ui.reconcile(settingsListRows(rows, o.picks, nil))
}

// editBinding is Enter in the binding editor: a preset or a key's line
// opens its preview at the winning destination.
func (o *settingsOverlay) editBinding() {
	if pick := o.selectedPick(); pick != nil {
		if pick.id == "all-bindings" {
			o.hostList(false)
			o.ui.list.Select("bind." + hostActionKey)
			return
		}
		current := ""
		if entry := o.entry("bind." + hostActionKey); entry != nil {
			current, _ = entry.Value.(string)
		}
		if line, ok := o.host.pick(pick.id, current); ok {
			o.editing = &settingsEdit{name: "bind." + hostActionKey, input: tui.NewEditor(line)}
			o.beginBinding(hostActionKey)
			o.previewBinding()
		}
		return
	}
	selected, _ := o.ui.list.Selected()
	entry := o.entry(selected)
	if entry == nil {
		return
	}
	text, _ := entry.Value.(string)
	o.beginBinding(strings.TrimPrefix(entry.Key, "bind."))
	o.editing = &settingsEdit{name: entry.Key, input: tui.NewEditor(text)}
	o.previewBinding()
}

func (o *settingsOverlay) beginBinding(event string) {
	o.bindingScope = false
	o.host.buttons = nil
	o.host.footerFocus = 0
	o.host.begin(o.config, event)
	// Mouse-up and another key can arrive before the first preview frame.
	// Start with a fresh scroll owner and no stale painted targets.
	o.prompt = newPickerState(nil)
}

func (o *settingsOverlay) bindingReadonly() bool {
	pick := o.selectedPick()
	return pick != nil && pick.id != "host-custom"
}

// previewBinding checks the edited line at the destination.
func (o *settingsOverlay) previewBinding() {
	event := strings.TrimPrefix(o.editing.name, "bind.")
	o.notice = nil
	if _, err := o.config.PreviewBinding(*o.host.destination, event, ptr(o.editing.input.String())); err != nil {
		o.notice = &settingsNotice{message: err.Message, mark: clistyle.MarkFailed}
		return
	}
	preview, problem := o.host.preview(o.editing.input.String())
	mark := clistyle.MarkDone
	if problem != "" {
		mark, preview = clistyle.MarkWarning, "Preview unavailable: "+problem
	}
	o.notice = &settingsNotice{message: o.host.destinationNotice(o.config, event) + " · " + preview, mark: mark}
}

// renderHostPreview is the docked binding preview.
func (a *boardApp) renderHostPreview(buffer *tui.Buffer, body tui.Rect) {
	o := a.settings
	h := o.host
	readonly := o.bindingReadonly()
	label := "Custom command"
	if readonly {
		label = "Preview"
	}
	title := h.title(label)
	event := strings.TrimPrefix(o.editing.name, "bind.")
	text := o.editing.input.String()
	meaning := h.meaning(text)
	cursor := " "
	if h.footerFocus == 0 && (readonly || o.bindingScope) {
		cursor = "›"
	}
	scope := cursor + " Scope · " + h.destinationNotice(o.config, event)
	query := text
	if h.footerFocus == 0 && !o.bindingScope {
		query = text[:o.editing.input.Cursor()] + "▏" + text[o.editing.input.Cursor():]
	}
	command, problem := h.preview(text)
	if problem != "" {
		command = "Preview unavailable: " + problem
	}
	var parameters []string
	if h.sample() != nil && !(h.quick && readonly) {
		parameters = parameterInventory(h.parameters())
	}
	failed := ""
	if o.notice != nil && o.notice.mark == clistyle.MarkFailed {
		failed = o.notice.display(satSub16(body.Width, 4), o.settings.Path)
	}
	width := satSub16(body.Width, 4)
	height := 0
	for _, line := range append([]string{scope, meaning, command}, parameters...) {
		height += len(tui.TextLines(line, width, tui.WrapFlow()))
	}
	if failed != "" {
		height += len(tui.TextLines(failed, width, tui.WrapFlow()))
	}
	if readonly {
		height += 5
	} else {
		height += 6
	}
	height = min(height, 65535)
	body.Height = min(body.Height, uint16(height))
	querySlot, statusSlot := "", ""
	if !readonly {
		querySlot = `<tmt-text slot="query" bind="$.query" token="text" class="truncate-middle"/>`
	}
	if failed != "" {
		statusSlot = `<tmt-text slot="status" bind="$.status" token="blocked" wrap="true"/>`
	}
	heading := ""
	if len(parameters) != 0 {
		heading = `<tmt-text token="muted" wrap="true">Parameters · opening sample</tmt-text>`
	}
	markup := fmt.Sprintf(`<tmt-view version="1"><tmt-modal id="settings-edit" title="%s" placement="body" class="w-%d h-%d"><tmt-scroll id="body"><tmt-text bind="$.scope" token="text" wrap="true"/><tmt-text bind="$.meaning" token="text" wrap="true"/><tmt-text bind="$.command" token="dim" wrap="true"/>%s<tmt-repeat each="$.parameters" as="parameter"><tmt-text bind="parameter.text" token="dim" wrap="true"/></tmt-repeat></tmt-scroll>%s%s<tmt-text slot="footer" bind="$.footer" token="muted"/></tmt-modal></tmt-view>`,
		title, body.Width, height, heading, querySlot, statusSlot)
	key := fmt.Sprintf("host|%s|%d|%d|%v|%v|%v", title, body.Width, height, failed != "", readonly, heading != "")
	if o.prompt == nil {
		o.prompt = newPickerState(nil)
	}
	if o.templateKey != key {
		schema := pickerSchema(nil, nil)
		for _, name := range []string{"scope", "meaning", "command"} {
			schema.Fields[name] = tui.ScalarSchema()
		}
		schema.Fields["parameters"] = tui.CollectionSchema(tui.ObjectSchema(map[string]tui.Schema{"text": tui.ScalarSchema()}))
		o.template, o.templateKey = compilePicker(settingsFile, markup, schema), key
	}
	footer := "Enter save · ↓ scope · Esc keep · Ctrl-U clear"
	switch {
	case readonly:
		footer = "s save · ←→ scope · PgUp/PgDn scroll · Esc close"
	case o.bindingScope:
		footer = "←→ scope · Enter save · ↑ command · Esc keep"
	}
	h.buttons = nil
	if h.quick {
		footer = ""
	}
	items := []any{}
	for _, text := range parameters {
		items = append(items, map[string]any{"text": text})
	}
	o.prompt.renderModal(settingsFile, o.template, map[string]any{"rows": []any{}, "query": query, "scope": scope, "meaning": meaning,
		"command": command, "parameters": items, "status": failed, "footer": footer, "notes": []any{}}, buffer, a.look, body)
	if h.quick && o.prompt.frame != nil {
		row := o.prompt.frame.Areas.Footer
		label := "s Save"
		if !readonly {
			label = "⏎ Save"
		}
		buttons := []tui.Button{
			tui.PrimaryButton(label).WithEnabled(o.draft != nil),
			tui.SecondaryButton("Esc Back"),
			tui.SecondaryButton("← Scope"),
			tui.SecondaryButton("Scope →"),
		}
		if row.Width < 40 {
			buttons[2] = tui.SecondaryButton("←")
			buttons[3] = tui.SecondaryButton("→")
		}
		h.buttons = (tui.ButtonRow{Theme: a.look.Theme, Depth: a.look.Depth, Active: true, Hovered: &a.pointerCue}).Paint(buffer, row, buttons)
		if h.footerFocus > 0 {
			a.focusButton(buffer, tui.DialogHits{Buttons: h.buttons}, h.footerFocus-1, clistyle.RoleAccent)
		}
	}
}
