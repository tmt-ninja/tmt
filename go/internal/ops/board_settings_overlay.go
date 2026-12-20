package ops

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/tuicomponents"
)

// The board Settings overlay's drawing (board/settings.rs): the setting
// rows of one context grouped by their key's prefix, the config picks and
// the overrides of a squad. Editing, previews, saving and the providers
// read join with the input port; this keeps the overlay's held state.

const settingsFile = "squad.settings.xml"

type settingsPick struct {
	id, name, value, hint string
}

// settingsEdit is a value being edited: its key and text with the caret.
type settingsEdit struct {
	name, text string
	cursor     int // byte offset
}

// settingsNotice is the overlay's held result line.
type settingsNotice struct {
	message string
	mark    clistyle.Mark
}

// display abbreviates the config path and budgets the leading word.
func (n *settingsNotice) display(width uint16, path string) string {
	file := "ops.toml"
	if index := strings.LastIndex(path, "/"); index >= 0 && index+1 < len(path) {
		file = path[index+1:]
	}
	message := n.message
	if path != "" {
		message = strings.ReplaceAll(message, path, file)
	}
	split := strings.IndexFunc(message, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' })
	if split < 0 {
		split = len(message)
	}
	first := message[:split]
	budget := int(satSub16(width, uint16(clistyle.DisplayWidth(n.mark.Symbol()))+2))
	if clistyle.DisplayWidth(clistyle.Escape(first)) <= budget {
		return n.mark.Symbol() + " " + message
	}
	return n.mark.Symbol() + " " + tui.FitLine(first, uint16(budget), tui.MiddleFlow(), clistyle.AlignLeft) + message[split:]
}

type settingsOverlay struct {
	host         *hostAction
	bindingScope bool
	notice       *settingsNotice
	editing      *settingsEdit
	prompt       *pickerState
	providers    *providerSection
	settings     *BoardSettings
	config       *Config
	displayPath  string
	picks        []settingsPick
	overrides    map[string]bool
	rebound      map[string]bool
	fromMenu     bool
	revealIdle   bool
	// draft is the validated edit, unwritten; kept holds text Esc kept by
	// key with the value it was typed over; editStart is what the open edit
	// started from; editKept says it came back from kept.
	draft       *Config
	kept        map[string][2]string
	editStart   *string
	editKept    bool
	ui          *pickerState
	template    *tui.SurfaceTemplate[struct{}]
	templateKey string
}

// settingName is a key's group and its name within it.
func settingName(key string) (string, string) {
	if key == "board.startup_tab" {
		return "board", "startup tab"
	}
	if group, name, ok := strings.Cut(key, "."); ok {
		return group, name
	}
	switch key {
	case "layout":
		return "layout", "preset"
	case "rows":
		return "rows", "grid"
	case "state_patterns":
		return "states", "patterns"
	}
	return "programs", key
}

// groupEntries prepares the picker on open and after edits, preserving group order.
func groupEntries(settings *BoardSettings) {
	// Config reports both live values in every scope. Keep the native squad
	// list intact: the Go-only window control belongs in the global picker.
	settings.Entries = slices.DeleteFunc(settings.Entries, func(row BoardSetting) bool {
		return row.Key == "board.live_window" && !row.Editable
	})
	var groups []string
	position := map[string]int{}
	for _, entry := range settings.Entries {
		group, _ := settingName(entry.Key)
		if _, ok := position[group]; !ok {
			position[group] = len(groups)
			groups = append(groups, group)
		}
	}
	sort.SliceStable(settings.Entries, func(i, j int) bool {
		a, _ := settingName(settings.Entries[i].Key)
		b, _ := settingName(settings.Entries[j].Key)
		return position[a] < position[b]
	})
}

// noteWrap is notes::wrap: breaks at spaces, splits a longer word between
// characters, never inside one.
func noteWrap(text string, width int) []string {
	width = max(width, 1)
	var lines []string
	for _, paragraph := range strings.Split(text, "\n") {
		var line strings.Builder
		used := 0
		for _, word := range splitInclusive(paragraph, ' ') {
			body := strings.TrimRight(word, " ")
			spaces := len(word) - len(body)
			cells := clistyle.DisplayWidth(body)
			if used > 0 && used+cells > width {
				lines = append(lines, strings.TrimRight(line.String(), " "))
				line.Reset()
				used = 0
			}
			for _, r := range body {
				c := clistyle.DisplayWidth(string(r))
				if used+c > width {
					lines = append(lines, line.String())
					line.Reset()
					used = 0
				}
				line.WriteRune(r)
				used += c
			}
			for range spaces {
				if used < width {
					line.WriteByte(' ')
					used++
				}
			}
		}
		lines = append(lines, strings.TrimRight(line.String(), " "))
	}
	return lines
}

func splitInclusive(text string, separator rune) []string {
	var parts []string
	start := 0
	for index, r := range text {
		if r == separator {
			parts = append(parts, text[start:index+utf8.RuneLen(r)])
			start = index + utf8.RuneLen(r)
		}
	}
	if start < len(text) {
		parts = append(parts, text[start:])
	}
	return parts
}

// valueLines wraps a value; serialized JSON punctuation is a break only
// outside quoted strings, and more than four lines end in a "+N more".
func valueLines(text string, width int, structured bool) []string {
	var tokens []string
	quoted, escaped, start := false, false, 0
	for index, r := range text {
		if r == '"' && !escaped {
			quoted = !quoted
		}
		boundary := structured && !quoted && (r == ',' || r == ':')
		escaped = quoted && r == '\\' && !escaped
		if boundary {
			tokens = append(tokens, text[start:index+1])
			start = index + 1
		}
	}
	if start < len(text) {
		tokens = append(tokens, text[start:])
	}
	var lines []string
	line := ""
	for _, token := range tokens {
		if line != "" && clistyle.DisplayWidth(line)+clistyle.DisplayWidth(token) > width {
			lines = append(lines, line)
			line = ""
		}
		if clistyle.DisplayWidth(token) <= width {
			line += token
		} else {
			parts := noteWrap(token, width)
			line = parts[len(parts)-1]
			lines = append(lines, parts[:len(parts)-1]...)
		}
	}
	if line != "" || len(lines) == 0 {
		lines = append(lines, line)
	}
	if len(lines) > 4 {
		more := len(lines) - 3
		lines = append(lines[:3], tuicomponents.MoreHint{}.Label(uint64(more), tuicomponents.MoreDirectionTruncated, false))
	}
	return lines
}

func configPicks(settings *BoardSettings) []settingsPick {
	theme := "auto"
	for _, entry := range settings.Entries {
		if entry.Key == "theme.base" {
			theme = settingDisplay(entry.Value)
		}
	}
	return []settingsPick{
		{"actions", "Actions…", "", "Enter open"},
		{"launch-templates", "Launch templates…", "", "Enter edit"},
		{"theme", "Theme", theme, "Enter pick"},
	}
}

func pickKey(id string) string {
	return map[string]string{"theme": "theme.base", "view": "board.view", "window": "board.token_rate.window"}[id]
}

func settingsListRows(settings *BoardSettings, picks []settingsPick, providers *providerSection) []tui.ListRow {
	var rows []tui.ListRow
	grouped := false
	for _, pick := range picks {
		if pick.id != "actions" && !grouped {
			rows = append(rows, tui.ListRow{ID: "group:choose", Disabled: true})
			grouped = true
		}
		rows = append(rows, tui.ListRow{ID: "pick:" + pick.id})
	}
	if providers != nil {
		rows = append(rows, tui.ListRow{ID: providersGroup, Disabled: true})
		if !providers.loading && providers.unavailable == "" {
			for _, provider := range providers.providers {
				rows = append(rows, tui.ListRow{ID: "provider:" + provider.provider})
			}
		}
	}
	previous := ""
	for index, entry := range settings.Entries {
		group, _ := settingName(entry.Key)
		if index == 0 || group != previous {
			rows = append(rows, tui.ListRow{ID: "group:" + group, Disabled: true})
			previous = group
		}
		rows = append(rows, tui.ListRow{ID: entry.Key})
	}
	return rows
}

// openSettings opens the overlay on a context, as Overlay::open.
// home abbreviates the displayed path; the caller supplies it.
func openSettingsOverlay(config *Config, context *string, section *int, window *string, tmux bool, home string) (*settingsOverlay, *SquadError) {
	settings, err := config.Settings(context, tmux, section)
	if err != nil {
		return nil, err
	}
	groupEntries(settings)
	overlay := &settingsOverlay{settings: settings, config: config, displayPath: settings.Path, overrides: map[string]bool{}, rebound: map[string]bool{}}
	if home != "" {
		if rest, ok := strings.CutPrefix(settings.Path, home+"/"); ok {
			overlay.displayPath = "~/" + rest
		}
	}
	overlay.picks = configPicks(settings)
	if window != nil {
		overlay.picks = append(overlay.picks, settingsPick{"window", "Token window", *window, "Enter next"})
	}
	overlay.ui = newPickerState(settingsListRows(settings, overlay.picks, nil))
	if scope := overlay.scope(); scope != nil {
		for _, entry := range settings.Entries {
			path := append([]string{"squad", *scope}, strings.Split(entry.Key, ".")...)
			if config.configItem(path...) != nil {
				overlay.overrides[entry.Key] = true
			}
		}
	}
	for _, entry := range settings.Entries {
		if strings.HasPrefix(entry.Key, "keys.") && entry.Source != "workspace default" {
			overlay.rebound[entry.Key] = true
		}
	}
	return overlay, nil
}

func (o *settingsOverlay) scope() *string {
	if o.settings.Context == nil || aggregateTab(*o.settings.Context) {
		return nil
	}
	return o.settings.Context
}

func (o *settingsOverlay) entry(key string) *BoardSetting {
	for index := range o.settings.Entries {
		if o.settings.Entries[index].Key == key {
			return &o.settings.Entries[index]
		}
	}
	return nil
}

func settingsTemplate(keyWidth, sourceWidth int, role string, hostTitle, squadTitle *string, quick, editing bool) *tui.SurfaceTemplate[struct{}] {
	title := "settings · Enter edit · * read-only"
	if squadTitle != nil {
		title = strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;").Replace(*squadTitle)
	}
	query := `<tmt-text bind="$.query" token="dim" class="truncate-middle"/>`
	reference := `<tmt-text token="dim" class="truncate">Full values: tmt ops sq config show --json (--squad/--tab)</tmt-text>`
	saved := ""
	if hostTitle != nil {
		title, query, saved = *hostTitle, "", `<tmt-text bind="$.saved_path" token="dim" class="truncate-middle"/>`
		reference = `<tmt-text token="dim" wrap="true">Parameters: {row:/pane/id} · {ops:/runningDriver} · {board_pane}; {{ }} for braces</tmt-text>`
	}
	if quick {
		reference, saved = "", ""
	}
	field := ""
	if editing {
		field = `<tmt-text slot="query" bind="$.input" token="text"/>`
	}
	grid := fmt.Sprintf("grid grid-cols-[1_1_%d_1fr_%d] gap-x-1 shrink-0", keyWidth, sourceWidth)
	list := `<tmt-row class="flex-col"><tmt-repeat each="row.lines" as="line"><tmt-row id-bind="line.id" class="` + grid + `"><tmt-text bind="line.cursor"/><tmt-text id="mark" bind="line.mark"/><tmt-text id="name" bind="line.name" token="accent" class="truncate-middle"/><tmt-text id="value" bind="line.value" token="text" wrap="true"/><tmt-text bind="line.source" token="dim" class="truncate-middle"/></tmt-row></tmt-repeat><tmt-repeat each="row.provider_lines" as="line"><tmt-row id-bind="line.id" class="grid grid-cols-[11_1fr_8] gap-x-1 shrink-0"><tmt-text id="name" bind="line.name" token="accent"/><tmt-text id="value" bind="line.value" token="text" wrap="true"/><tmt-text bind="line.source" token="dim"/></tmt-row></tmt-repeat><tmt-repeat each="row.description" as="description"><tmt-row class="` + grid + `"><tmt-text/><tmt-text/><tmt-text/><tmt-text bind="description.text" token="muted" wrap="true" class="col-span-2"/></tmt-row></tmt-repeat><tmt-repeat each="row.heading" as="heading"><tmt-text bind="heading.text" token="dim" class="shrink-0"/></tmt-repeat></tmt-row>`
	markup := `<tmt-view version="1"><tmt-modal id="settings" title="` + title + `" placement="body"><tmt-scroll id="body">` + query + `<tmt-repeat each="$.overrides" as="override"><tmt-text bind="override.text" token="muted" class="truncate"/></tmt-repeat>` + reference + `<tmt-repeat each="$.notes" as="note"><tmt-text bind="note.text" token="waiting" wrap="true"/></tmt-repeat><tmt-list id="choices" bind="$.rows" empty="(no settings)">` + list + `</tmt-list>` + saved + `</tmt-scroll>` + field + `<tmt-text slot="status" bind="$.status" token="` + role + `" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted"/></tmt-modal></tmt-view>`
	scalarRows := func(fields ...string) tui.Schema {
		row := map[string]tui.Schema{}
		for _, field := range fields {
			row[field] = tui.ScalarSchema()
			if field == "id" {
				row[field] = tui.StableIDSchema()
			}
		}
		return tui.CollectionSchema(tui.ObjectSchema(row))
	}
	schema := pickerSchema(nil, []string{"input"})
	schema.Fields["overrides"] = scalarRows("text")
	schema.Fields["saved_path"] = tui.ScalarSchema()
	schema.Fields["rows"] = tui.CollectionSchema(tui.ObjectSchema(map[string]tui.Schema{
		"id": tui.StableIDSchema(), "disabled": tui.BooleanSchema(),
		"lines":          scalarRows("id", "cursor", "mark", "name", "value", "source"),
		"provider_lines": scalarRows("id", "name", "value", "source"),
		"description":    scalarRows("text"),
		"heading":        scalarRows("text"),
	}))
	return compilePicker(settingsFile, markup, schema)
}

func (a *boardApp) renderSettings(buffer *tui.Buffer, body tui.Rect) {
	o := a.settings
	if o == nil {
		return
	}
	quick := o.host != nil && o.host.quick
	entries := o.settings.Entries
	if o.host != nil {
		body = a.driverPanel(buffer.Area, 76)
		body.Height = min(body.Height, 20)
		if quick {
			entries = nil
			body = a.driverPanel(buffer.Area, 60)
			body.Height = min(body.Height, 15)
		}
		defer func() {
			state := o.ui
			if o.editing != nil {
				state = o.prompt
			}
			if state != nil && state.frame != nil {
				r := state.frame.Areas.Outer
				if !r.IsEmpty() {
					border := state.frame.Areas
					border.Position = tui.Rect{} // keep the list's scroll position visible
					a.frameDialogCard(buffer, border, false)
				}
			}
		}()
	}
	if o.editing != nil && o.host != nil {
		a.renderHostPreview(buffer, body)
		return
	}
	width := int(satSub16(body.Width, 4))
	rowWidth := max(width-2, 0)
	const minValue, minSource = 12, 12
	keyWidth := 0
	for _, entry := range entries {
		_, name := settingName(entry.Key)
		extra := 0
		if !entry.Editable {
			extra = 1
		}
		keyWidth = max(keyWidth, clistyle.DisplayWidth(name)+extra)
	}
	for _, pick := range o.picks {
		keyWidth = max(keyWidth, clistyle.DisplayWidth(pick.name))
	}
	keyWidth = min(keyWidth, max(max(rowWidth-(6+minValue+minSource), 0), rowWidth/4))
	sourceWidth := max(min(rowWidth/3, 42, max(rowWidth-(keyWidth+6+minValue), 0)), min(minSource, rowWidth/3))
	valueWidth := max(rowWidth-(keyWidth+sourceWidth+6), 1)
	selected, _ := o.ui.list.Selected()
	var rows []any
	grouped := false
	empty := []any{}
	choose := "choose"
	if o.host != nil {
		choose = hostActionKey + " presets"
	}
	for _, pick := range o.picks {
		if pick.id != "actions" && !grouped {
			rows = append(rows, map[string]any{"id": "group:choose", "disabled": true, "lines": empty, "provider_lines": empty, "description": empty, "heading": []any{map[string]any{"text": choose}}})
			grouped = true
		}
		id := "pick:" + pick.id
		overridden := pickKey(pick.id) != "" && o.overrides[pickKey(pick.id)]
		mark, cursor, source := "", "", pick.hint
		if overridden {
			mark, source = "≠", "this squad · r reset"
		}
		if o.host != nil && pick.value != "" {
			mark = "●"
		}
		if selected == id {
			cursor = "›"
		}
		rows = append(rows, map[string]any{"id": id, "disabled": false, "lines": []any{map[string]any{"id": "line:0", "cursor": cursor, "mark": mark, "name": pick.name, "value": clistyle.Escape(pick.value), "source": source}}, "provider_lines": empty, "description": empty, "heading": empty})
	}
	rows = append(rows, o.providerRows(rowWidth)...)
	previous := ""
	for index, entry := range entries {
		group, short := settingName(entry.Key)
		heading := group
		if o.fromMenu {
			heading = strings.ReplaceAll(group, "_", " ")
			if group == "board" || group == "reminders" || group == "idle_alert" {
				short = strings.ReplaceAll(short, "_", " ")
			}
		}
		if o.host != nil {
			heading = "Bindings"
		}
		if index == 0 || group != previous {
			rows = append(rows, map[string]any{"id": "group:" + group, "disabled": true, "lines": empty, "provider_lines": empty, "description": empty, "heading": []any{map[string]any{"text": heading}}})
			previous = group
		}
		value := settingDisplay(entry.Value)
		structured := false
		switch typed := entry.Value.(type) {
		case nil:
			value = "unset"
			if o.host != nil {
				value = "unassigned"
			}
		case bool:
			if o.fromMenu {
				value = "○ Off"
				if typed {
					value = "✓ On"
				}
			}
		case []any:
			structured = true
			if len(typed) == 0 {
				value = "none"
			}
		case *Object:
			structured = true
			if o.fromMenu && entry.Key == "rows" {
				// The CLI owns the complete grid. A clipped JSON prefix never reaches its titles.
				if columns, ok := typed.Get("columns").([]any); ok {
					value = fmt.Sprintf("%d %s", len(columns), plural(len(columns), "column", "columns"))
				}
			}
		case string:
			if strings.HasPrefix(entry.Key, "keys.") {
				value = shortKeys(typed)
			} else if o.fromMenu && (entry.Key == "idle_alert.after" || entry.Key == "reminders.stale_after") {
				if duration, ok := configDuration(typed, "smh"); ok {
					value = idleThreshold(duration)
				}
			}
		}
		name := short
		if !entry.Editable {
			name += "*"
		}
		if o.fromMenu && clistyle.DisplayWidth(name) > keyWidth {
			if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
				name = name[dot+1:]
			}
		}
		rebound := o.rebound[entry.Key]
		overridden := rebound || o.overrides[entry.Key]
		source := entry.Source
		if o.fromMenu {
			switch {
			case source == "workspace default" || strings.HasPrefix(source, "default:"):
				source = "Default"
			case strings.HasPrefix(source, "preset:"):
				source = strings.TrimPrefix(source, "preset:") + " preset"
			}
		}
		switch {
		case rebound:
			source = entry.Source + " · r reset"
		case overridden && o.host == nil:
			source = "This squad"
		}
		var lines []any
		for lineIndex, text := range valueLines(clistyle.Escape(value), valueWidth, structured) {
			line := map[string]any{"id": "line:" + strconv.Itoa(lineIndex), "cursor": "", "mark": "", "name": "", "value": text, "source": ""}
			if selected == entry.Key {
				line["cursor"] = "›"
			}
			if lineIndex == 0 {
				line["name"], line["source"] = name, source
				if overridden {
					line["mark"] = "≠"
				}
			}
			lines = append(lines, line)
		}
		description := empty
		if entry.Description != "" {
			description = []any{map[string]any{"text": entry.Description}}
		}
		rows = append(rows, map[string]any{"id": entry.Key, "disabled": false, "lines": lines, "provider_lines": empty, "description": description, "heading": empty})
	}
	var squadTitle *string
	if o.fromMenu {
		context := ""
		if o.settings.Context != nil {
			context = *o.settings.Context
		}
		squadTitle = ptr("Squad settings · " + safe(context) + " · * read-only")
	}
	var hostTitle *string
	if o.host != nil {
		hostTitle = ptr(o.host.title("Bindings"))
		if quick {
			hostTitle = ptr(o.host.title("Open agent"))
		}
	}
	role := "dim"
	if o.notice != nil {
		role = noticeRole(o.notice.mark)
	}
	key := fmt.Sprintf("%d|%d|%s|%t|%t", keyWidth, sourceWidth, role, quick, o.editing != nil)
	if squadTitle != nil {
		key += "|squad|" + *squadTitle
	}
	if hostTitle != nil {
		key += "|host|" + *hostTitle
	}
	if o.template == nil || o.templateKey != key {
		o.template, o.templateKey = settingsTemplate(keyWidth, sourceWidth, role, hostTitle, squadTitle, quick, o.editing != nil), key
	}
	context := "board defaults"
	if o.settings.Context != nil {
		context = *o.settings.Context
	}
	query := context + " " + o.settings.Host + " · " + o.displayPath
	footer := o.settingsFooter(width, quick)
	overrides := empty
	if count := len(o.overrides); count > 0 && !quick {
		differ := "settings differ"
		if count == 1 {
			differ = "setting differs"
		}
		text := strconv.Itoa(count) + " " + differ + " from all boards"
		if o.host != nil {
			text = strconv.Itoa(count) + " authored bindings · source at right"
		}
		overrides = []any{map[string]any{"text": text}}
	}
	notes := empty
	for index, text := range o.settings.Notices {
		notes = append(notes, map[string]any{"id": "notice:" + strconv.Itoa(index), "text": text})
	}
	if rows == nil {
		rows = empty
	}
	status := ""
	if entry := o.selectedEntry(); o.fromMenu && entry != nil {
		label := "Read only"
		if entry.Editable {
			label = o.settingDestination(entry.Key)
		}
		status = label + " · " + entry.Key
		if entry.Key == "rows" && !entry.Editable && o.settings.Context != nil {
			status = "Read only · tmt ops squad config show --squad " + safe(*o.settings.Context)
		}
		if o.editing != nil && o.editKept {
			status += " · Draft restored"
		}
	}
	if o.notice != nil {
		status = o.notice.display(uint16(width), o.settings.Path)
	}
	input := ""
	if o.editing != nil {
		input = o.editing.name
	}
	value := map[string]any{"rows": rows, "input": input, "overrides": overrides, "query": query, "notes": notes, "status": status,
		"saved_path": "Saved to " + o.displayPath, "footer": footer}
	o.ui.render(settingsFile, o.template, value, buffer, a.look, body)
	// Opened from the Workspace menu: show the idle alert rows and their hint whole.
	if o.revealIdle {
		if moved, ok := o.ui.revealGroup("group:idle_alert", "idle_alert.enabled", 1); ok {
			o.revealIdle = false
			if moved {
				o.ui.render(settingsFile, o.template, value, buffer, a.look, body)
			}
		}
	}
	if o.ui.frame == nil {
		return
	}
	if edit := o.editing; edit != nil {
		editor := edit.editor()
		paintSearchField(buffer, o.ui.frame.Query, edit.text, &editor, edit.name, a.look, nil)
	}
	for _, hit := range o.ui.frame.Hits {
		if hit.RowID == nil || len(hit.ID) == 0 {
			continue
		}
		id := *hit.RowID
		entry := o.entry(id)
		key := id
		if pick, ok := strings.CutPrefix(id, "pick:"); ok && pickKey(pick) != "" {
			key = pickKey(pick)
		}
		overridden := o.overrides[key] || o.rebound[key]
		var role clistyle.Role
		switch last := hit.ID[len(hit.ID)-1]; {
		case last == "mark" && overridden:
			role = clistyle.RoleWaiting
		case last == "name" && entry != nil && !entry.Editable:
			role = clistyle.RoleMuted
		case last == "value" && overridden:
			role = clistyle.RoleText
		case last == "value" && entry != nil && (entry.Value == nil || isEmptyArray(entry.Value)):
			role = clistyle.RoleDim
		default:
			continue
		}
		buffer.SetStyle(hit.Rect, a.look.rowSpan(selected == id, a.look.role(role), role == clistyle.RoleWaiting))
	}
}

func isEmptyArray(value any) bool {
	array, ok := value.([]any)
	return ok && len(array) == 0
}

func (o *settingsOverlay) settingDestination(name string) string {
	if squad := o.editScope(name); squad != nil {
		return "Squad " + safe(*squad)
	}
	return "All boards"
}

func (o *settingsOverlay) settingsFooter(width int, quick bool) string {
	if quick {
		return "↑↓ choose · Enter preview · Esc close"
	}
	reset := o.selectedOverride()
	if o.host != nil {
		if reset {
			return "↑↓ choose · Enter edit · / find · r reset · Esc close"
		}
		return "↑↓ choose · Enter edit · / find · Esc close"
	}
	if o.editing != nil {
		var hints []keyHint
		if o.draft != nil {
			hints = append(hints, keyHint{"Enter", "save"})
		}
		hints = append(hints, keyHint{"Ctrl-U", "clear"})
		return hintText(fitHints(hints, []keyHint{{"Esc", "keep draft"}}, width))
	}
	if !o.fromMenu && o.providerSelected() {
		return "↑↓ select · PgUp/PgDn page · Esc close"
	}
	var hints []keyHint
	if entry := o.selectedEntry(); entry != nil && entry.Editable {
		if _, ok := entry.Value.(bool); ok {
			hints = append(hints, keyHint{"Space", "toggle"})
		}
		hints = append(hints, keyHint{"Enter", "edit"})
	} else if o.selectedPick() != nil {
		hints = append(hints, keyHint{"Enter", "open"})
	}
	if reset {
		hints = append(hints, keyHint{"r", "reset"})
	}
	if o.fromMenu {
		hints = append(hints, keyHint{"/", "find"})
	}
	hints = append(hints, keyHint{"↑↓", "move"}, keyHint{"PgUp/PgDn", "page"})
	return hintText(fitHints(hints, []keyHint{{"Esc", "close"}}, width))
}

// newSettingsOverlay is Overlay::new: the projection alone, no picks.
func newSettingsOverlay(settings *BoardSettings) *settingsOverlay {
	groupEntries(settings)
	return &settingsOverlay{settings: settings, displayPath: settings.Path, overrides: map[string]bool{}, rebound: map[string]bool{},
		ui: newPickerState(settingsListRows(settings, nil, nil))}
}

// finishProviders holds a providers read; a closed or settled section
// ignores it.
func (o *settingsOverlay) finishProviders(providers []settingsProvider, unavailable string) bool {
	if o.providers == nil || !o.providers.loading {
		return false
	}
	o.providers = &providerSection{providers: providers, unavailable: unavailable}
	o.ui.reconcile(settingsListRows(o.settings, o.picks, o.providers))
	return true
}

func noticeRole(mark clistyle.Mark) string {
	switch mark {
	case clistyle.MarkFailed:
		return clistyle.RoleBlocked.String()
	case clistyle.MarkWarning:
		return clistyle.RoleWaiting.String()
	case clistyle.MarkDone:
		return clistyle.RoleWorking.String()
	}
	return clistyle.RoleDim.String()
}
