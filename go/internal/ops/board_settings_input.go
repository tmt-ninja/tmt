package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Settings overlay's opening, keys, previews and writes (board/
// settings.rs Overlay::key, preview, save, reset and mouse; app.rs
// Overlay::Settings). Writes go through the configuration's CAS writer;
// the board reads again after a write or a close.

type settingsInputKind int

const (
	settingsNone settingsInputKind = iota
	settingsSave
	settingsReset
	settingsPreview
	settingsClose
	settingsChoose
)

type settingsInput struct {
	kind settingsInputKind
	pick string
}

// SetBinding writes event at location, or removes it (Config::set_binding).
func (c *Config) SetBinding(location BindingLocation, event string, text *string) (bool, *SquadError) {
	draft, err := c.PreviewBinding(location, event, text)
	if err != nil {
		return false, err
	}
	return c.publish(draft)
}

// settingsError is SettingNotice::error.
func settingsError(message string) *settingsNotice {
	return &settingsNotice{message: message, mark: clistyle.MarkFailed}
}

func (o *settingsOverlay) selectedEntry() *BoardSetting {
	selected, ok := o.ui.list.Selected()
	if !ok {
		return nil
	}
	return o.entry(selected)
}

func (o *settingsOverlay) selectedKey() string {
	if pick := o.selectedPick(); pick != nil {
		return pickKey(pick.id)
	}
	if entry := o.selectedEntry(); entry != nil {
		return entry.Key
	}
	return ""
}

func (o *settingsOverlay) selectedOverride() bool {
	key := o.selectedKey()
	return key != "" && (o.overrides[key] || o.rebound[key])
}

// selectedToggle is the selected on/off setting this squad may change.
func (o *settingsOverlay) selectedToggle() (string, bool, bool) {
	entry := o.selectedEntry()
	if entry == nil || !entry.Editable {
		return "", false, false
	}
	on, ok := entry.Value.(bool)
	return entry.Key, on, ok
}

func (o *settingsOverlay) providerSelected() bool {
	selected, ok := o.ui.list.Selected()
	return ok && strings.HasPrefix(selected, "provider:")
}

// editScope is the squad an edit writes under; global keys write at the top.
func (o *settingsOverlay) editScope(key string) *string {
	if strings.HasPrefix(key, keysPrefix) || o.config != nil && o.config.CanEditSetting(key, nil) {
		return nil
	}
	return o.scope()
}

// refresh reads the projection again after a write.
func (o *settingsOverlay) refresh() {
	if o.host != nil {
		context := o.settings.Context
		settings, err := o.host.settings(o.config)
		if err != nil {
			o.notice = settingsError(err.Message)
			return
		}
		settings.Context = context
		o.settings, o.overrides = settings, map[string]bool{}
		for _, entry := range settings.Entries {
			if entry.Source != "workspace default" {
				o.overrides[entry.Key] = true
			}
		}
		groupEntries(o.settings)
		o.hostList(o.host.quick)
		return
	}
	settings, err := o.config.Settings(o.settings.Context, o.settings.Host == "tmux", nil)
	if err != nil {
		o.notice = settingsError(err.Message)
		return
	}
	groupEntries(settings)
	o.settings, o.overrides, o.rebound = settings, map[string]bool{}, map[string]bool{}
	if scope := o.scope(); scope != nil {
		for _, entry := range settings.Entries {
			if o.config.HasSettingOverride(*scope, entry.Key) {
				o.overrides[entry.Key] = true
			}
		}
	}
	for _, entry := range settings.Entries {
		if strings.HasPrefix(entry.Key, "keys.") && entry.Source != "workspace default" {
			o.rebound[entry.Key] = true
		}
	}
	for _, pick := range configPicks(settings) {
		for index := range o.picks {
			if o.picks[index].id == pick.id {
				o.picks[index].value = pick.value
			}
		}
	}
	o.ui.reconcile(settingsListRows(o.settings, o.picks, o.providers))
}

// preview validates the open edit into a draft without writing.
func (o *settingsOverlay) preview() {
	o.draft, o.notice = nil, nil
	if o.host != nil {
		o.previewBinding()
		if o.notice == nil || o.notice.mark != clistyle.MarkFailed {
			event := strings.TrimPrefix(o.editing.name, "bind.")
			o.draft, _ = o.config.PreviewBinding(*o.host.destination, event, &o.editing.text)
		}
		return
	}
	draft, err := o.config.PreviewSetting(o.editScope(o.editing.name), o.editing.name, o.editing.text)
	if err != nil {
		o.notice = settingsError(err.Message)
		return
	}
	o.draft = draft
}

// save writes the open edit; false leaves the edit open with the reason.
func (o *settingsOverlay) save() bool {
	name, text := o.editing.name, o.editing.text
	if o.host != nil {
		event := strings.TrimPrefix(name, "bind.")
		destination := o.host.destinationNotice(o.config, event)
		if _, err := o.config.SetBinding(*o.host.destination, event, &text); err != nil {
			o.notice = settingsError(err.Message)
			return false
		}
		delete(o.kept, name)
		o.editing, o.draft = nil, nil
		o.refresh()
		o.notice = &settingsNotice{message: "Saved · " + destination, mark: clistyle.MarkDone}
		return true
	}
	scope := o.editScope(name)
	if _, err := o.config.SetSetting(scope, name, text); err != nil {
		o.notice = settingsError(err.Message)
		if err.Code == "SQUAD_CONFIG_CHANGED" {
			o.draft = nil
			o.notice = settingsError("ops.toml changed. Reopen settings before saving.")
		}
		return false
	}
	delete(o.kept, name)
	o.refresh()
	o.editing, o.draft = nil, nil
	notice := &settingsNotice{message: "Saved to ops.toml", mark: clistyle.MarkDone}
	if pinning, err := o.config.savedNotice(scope, name); err == nil && pinning != "" {
		notice = &settingsNotice{message: pinning, mark: clistyle.MarkWarning}
	}
	o.notice = notice
	return true
}

// reset removes the selected override or rebind.
func (o *settingsOverlay) reset() bool {
	if !o.selectedOverride() {
		return false
	}
	key := o.selectedKey()
	done := func(message string) bool {
		o.refresh()
		o.notice = &settingsNotice{message: message, mark: clistyle.MarkDone}
		return true
	}
	if o.host != nil {
		event := strings.TrimPrefix(key, "bind.")
		resolved, err := o.config.Binding(o.host.selection.scope, o.host.locations(o.config), event, o.host.selection.factory)
		if err != nil || resolved.Owner == nil {
			return false
		}
		if _, err := o.config.SetBinding(*resolved.Owner, event, nil); err != nil {
			o.notice = settingsError(err.Message)
			return false
		}
		return done("Override removed; using inherited binding")
	}
	if action, ok := strings.CutPrefix(key, "keys."); ok {
		if _, err := o.config.ResetRebind(action); err != nil {
			o.notice = settingsError(err.Message)
			return false
		}
		return done("Default key restored")
	}
	scope := o.scope()
	if scope == nil {
		return false
	}
	if _, err := o.config.ResetSetting(*scope, key); err != nil {
		o.notice = settingsError(err.Message)
		return false
	}
	return done("Using the all-boards value")
}

// beginEdit opens the edit prompt on name with text.
func (o *settingsOverlay) beginEdit(name, text string) {
	o.editing = &settingsEdit{name: name, text: text, cursor: len(text)}
}

func (edit *settingsEdit) editor() tui.Editor {
	editor := tui.NewEditor(edit.text)
	if edit.cursor < len(edit.text) {
		editor.Place(65535, 0, clistyle.DisplayWidth(edit.text[:edit.cursor]), false)
	}
	return editor
}

// paste only edits the focused, single-line value. Saving still requires Enter.
func (o *settingsOverlay) paste(text string) {
	edit := o.editing
	if edit == nil || hasControl(text, "") || o.host != nil && (o.bindingScope || o.bindingReadonly() || o.host.footerFocus != 0) {
		return
	}
	editor := edit.editor()
	if !editor.Insert(text, inputLimit) {
		o.notice = settingsError("Paste exceeds " + strconv.Itoa(inputLimit) + " bytes. Draft unchanged.")
		return
	}
	edit.text, edit.cursor = editor.String(), editor.Cursor()
	o.preview()
}

// editKey applies one key to the open edit's text.
func (o *settingsOverlay) editKey(key tui.KeyEvent) bool {
	editor := o.editing.editor()
	if !editor.Key(key, 65535, 1<<30) {
		return false
	}
	o.editing.text, o.editing.cursor = editor.String(), editor.Cursor()
	return true
}

// key is Overlay::key.
func (o *settingsOverlay) key(key tui.KeyEvent) settingsInput {
	none, preview := settingsInput{kind: settingsNone}, settingsInput{kind: settingsPreview}
	if h := o.host; h != nil && h.quick && o.editing != nil {
		if dialogTab(key) {
			// Custom commands have an additional text stop before Scope.
			const command, scope, save, back = -1, 0, 1, 2
			start, current := scope, h.footerFocus
			if !o.bindingReadonly() {
				start = command
				if current == scope && !o.bindingScope {
					current = command
				}
			}
			next := start + nextStop(current-start, back-start+1, backTab(key))
			if next == save && o.draft == nil {
				next = start + nextStop(next-start, back-start+1, backTab(key))
			}
			h.footerFocus, o.bindingScope = max(next, 0), next == scope
			return preview
		}
		if h.footerFocus != 0 {
			switch key.Code.Kind {
			case tui.KeyLeft, tui.KeyRight:
				if o.draft != nil {
					h.footerFocus = 3 - h.footerFocus
				}
				return preview
			case tui.KeyEnter:
				if h.footerFocus == 1 && o.draft != nil {
					return settingsInput{kind: settingsSave}
				}
				key = plainKey(tui.KeyCode{Kind: tui.KeyEsc})
			case tui.KeyEsc:
			default:
				return none
			}
		}
	}
	if o.host != nil && dialogTab(key) {
		switch {
		case o.editing == nil:
			direction := tui.KeyDown
			if backTab(key) {
				direction = tui.KeyUp
			}
			key = plainKey(tui.KeyCode{Kind: direction})
		case !o.bindingReadonly():
			o.bindingScope = !o.bindingScope
			return preview
		}
	}
	if o.host != nil && o.editing != nil {
		readonly := o.bindingReadonly()
		switch code := key.Code.Kind; {
		case code == tui.KeyDown && !readonly:
			o.bindingScope = true
			o.prompt.list.Scroll.Step(tui.TopStep())
			return preview
		case code == tui.KeyUp && !readonly:
			o.bindingScope = false
			o.prompt.list.Scroll.Step(tui.TopStep())
			return preview
		case (code == tui.KeyLeft || code == tui.KeyRight) && (readonly || o.bindingScope):
			o.host.cycleDestination(o.config, code == tui.KeyRight)
			o.preview()
			return preview
		case code == tui.KeyPageUp || code == tui.KeyPageDown || (code == tui.KeyHome || code == tui.KeyEnd) && (readonly || o.bindingScope):
			if o.prompt.list.Scroll.Input(tui.Event{Kind: tui.EventKey, Key: key}) {
				return preview
			}
			return none
		}
		if !readonly && o.bindingScope && key.Code.Kind != tui.KeyEnter && key.Code.Kind != tui.KeyEsc {
			return none
		}
		if readonly {
			switch {
			case key.Code == tui.CharKey('s'):
				return settingsInput{kind: settingsSave}
			case key.Code.Kind == tui.KeyEsc:
				o.editing, o.draft, o.notice = nil, nil, nil
				return preview
			}
			return none
		}
	}
	if o.editing == nil {
		o.notice = nil
	}
	if edit := o.editing; edit != nil {
		switch {
		case key.Code.Kind == tui.KeyEsc:
			// Esc closes the edit and keeps changed text for that key.
			if o.editStart != nil && *o.editStart != edit.text {
				o.kept[edit.name] = [2]string{edit.text, *o.editStart}
			} else {
				delete(o.kept, edit.name)
			}
			o.editing, o.editStart, o.editKept, o.draft = nil, nil, false, nil
			o.notice = nil
			return preview
		case key.Code.Kind == tui.KeyEnter:
			if o.draft != nil {
				return settingsInput{kind: settingsSave}
			}
			return preview
		case key.Code == tui.CharKey('u') && key.Modifiers.Contains(tui.KeyModControl):
			edit.text, edit.cursor = "", 0
		case o.editKey(key):
		default:
			return none
		}
		o.preview()
		return preview
	}
	switch code := key.Code; {
	case code.Kind == tui.KeyEsc || code == tui.CharKey('q') || code == tui.CharKey(','):
		return settingsInput{kind: settingsClose}
	case code == tui.CharKey('r'):
		if o.selectedOverride() {
			return settingsInput{kind: settingsReset}
		}
		return none
	case code.Kind == tui.KeyEnter && o.selectedPick() != nil:
		if o.host != nil {
			o.editBinding()
			if o.editing != nil {
				text := o.editing.text
				o.editStart, o.editKept = &text, false
				o.preview()
				return preview
			}
		}
		return settingsInput{kind: settingsChoose, pick: o.selectedPick().id}
	case code == tui.CharKey(' ') && o.config != nil:
		if name, on, ok := o.selectedToggle(); ok {
			start := strconv.FormatBool(on)
			o.editStart, o.editKept = &start, false
			o.beginEdit(name, strconv.FormatBool(!on))
			o.preview()
			if o.draft != nil {
				return settingsInput{kind: settingsSave}
			}
			return preview
		}
	case (code.Kind == tui.KeyPageUp || code.Kind == tui.KeyPageDown) && o.providerSelected():
		o.ui.list.Scroll.Input(tui.Event{Kind: tui.EventKey, Key: key})
		return none
	case code.Kind == tui.KeyEnter && o.providerSelected():
		return none
	case code.Kind == tui.KeyEnter && o.config != nil:
		entry := o.selectedEntry()
		if entry == nil {
			return preview
		}
		if !entry.Editable {
			o.notice = &settingsNotice{message: "This setting is read-only; edit ops.toml.", mark: clistyle.MarkWarning}
			return none
		}
		text := settingDisplay(entry.Value)
		if o.host != nil {
			text, _ = entry.Value.(string)
			o.editBinding()
		}
		// Kept text only comes back over the value it was typed over.
		kept, had := o.kept[entry.Key]
		delete(o.kept, entry.Key)
		start := text
		o.editStart = &start
		switch {
		case had && kept[1] == text:
			o.editKept = true
			o.beginEdit(entry.Key, kept[0])
		case had:
			o.editKept = false
			o.beginEdit(entry.Key, text)
			o.preview()
			o.notice = &settingsNotice{message: "kept text dropped: value changed", mark: clistyle.MarkWarning}
			return preview
		default:
			o.editKept = false
			o.beginEdit(entry.Key, text)
		}
		o.preview()
		return preview
	}
	o.ui.input(tui.Event{Kind: tui.EventKey, Key: key})
	return none
}

// mouse is Overlay::mouse.
func (o *settingsOverlay) mouse(event tui.MouseEvent) {
	switch {
	case o.host != nil && o.editing != nil:
		o.prompt.list.Scroll.Input(tui.Event{Kind: tui.EventMouse, Mouse: event})
	case o.editing == nil:
		o.ui.input(tui.Event{Kind: tui.EventMouse, Mouse: event})
	}
}

// openSettingsJob loads the configuration and opens the Settings overlay
// for squad, or the binding editor when host is set.
func (a *boardApp) openSettingsJob(squad *string, host bool) {
	a.loadSettingsJob(squad, host, false)
}

func (a *boardApp) loadSettingsJob(squad *string, host, quick bool) {
	selection := a.hostActionSelection()
	tmux := a.driver == "tmux"
	a.submit("Loading settings…", func(core *Core) func(a *boardApp) {
		var boardPane *string
		if host {
			if caller, err := core.JSON("whoami"); err == nil {
				if pane, ok := Str(Path(caller, "pane")); ok && pane != "" {
					boardPane = &pane
				}
			}
		}
		config, err := LoadConfig(core)
		return func(a *boardApp) {
			a.notice = nil
			if err != nil {
				a.notice = &boardNotice{text: err.Message, failed: true}
				return
			}
			var overlay *settingsOverlay
			var problem *SquadError
			if host {
				overlay, problem = openHostActionOverlay(config, selection, boardPane)
				if quick && overlay != nil {
					overlay.hostList(true)
				}
			} else {
				home, _ := invoke.LookupEnv("HOME")
				overlay, problem = openSettingsOverlay(config, squad, nil, nil, tmux, home)
				if overlay != nil && squad != nil {
					overlay.fromMenu, overlay.revealIdle = true, true
					overlay.ui.list.Select("idle_alert.enabled")
				}
			}
			if problem != nil {
				a.notice = &boardNotice{text: problem.Message, failed: true}
				return
			}
			overlay.kept = map[string][2]string{}
			a.settings = overlay
			a.refreshWanted = true
			if !host && squad == nil {
				a.readProviders()
			}
		}
	})
}

// readProviders reads `tmt providers show` for the overlay's read-only
// Providers section (settings.rs read_providers).
func (a *boardApp) readProviders() {
	a.settings.providers = &providerSection{loading: true}
	a.settings.ui.reconcile(settingsListRows(a.settings.settings, a.settings.picks, a.settings.providers))
	a.submit("", func(core *Core) func(a *boardApp) {
		document, err := core.JSON("providers", "show")
		var providers []settingsProvider
		unavailable := ""
		switch {
		case err != nil && err.Code == "PROVIDER_CONFIG_INVALID":
			unavailable = "Could not read provider settings. Check providers.toml."
		case err != nil:
			unavailable = "Provider settings are unavailable."
		default:
			var ok bool
			if providers, ok = decodeProviders(document); !ok {
				unavailable = "Could not read provider settings."
			}
		}
		return func(a *boardApp) {
			if a.settings != nil {
				a.settings.finishProviders(providers, unavailable)
			}
		}
	})
}

// Find jumps to a projected row without opening the editor or running a binding.
// Search names and descriptions, never program values or provider data.
func (a *boardApp) findSetting(o *settingsOverlay) {
	menu := &boardMenu{title: "Find setting"}
	if o.host != nil {
		menu.title = "Find binding"
	}
	search := map[string]string{}
	selected, _ := o.ui.list.Selected()
	words := strings.NewReplacer("_", " ", ".", " ", "-", " ")
	add := func(id, label, description string) {
		if id == selected {
			menu.selected = len(menu.entries)
		}
		search[id] = label + " " + words.Replace(label) + " " + description
		menu.entries = append(menu.entries, boardMenuEntry{id: id, label: label, kind: choiceAction, discover: func(app *boardApp) {
			if app.settings == o {
				o.ui.list.Select(id)
				o.ui.frame = nil
				o.revealIdle = false
			}
		}})
	}
	for _, p := range o.picks {
		add("pick:"+p.id, p.name, "")
	}
	for _, entry := range o.settings.Entries {
		description := entry.Description
		if strings.HasPrefix(entry.Key, "bind.") {
			description = ""
		}
		add(entry.Key, entry.Key, description)
	}
	menu.allowFilter(nil)
	menu.find.search = search
	a.menu = menu
}

// settingsEvent routes a key or press to the open overlay.
func (a *boardApp) settingsEvent(event tui.Event) {
	o := a.settings
	if event.Kind == tui.EventMouse {
		if h := o.host; h != nil && h.quick && o.editing != nil && left(event.Mouse, tui.MouseDown) {
			for i, rect := range h.buttons {
				if rect == nil || !rect.Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}) {
					continue
				}
				switch i {
				case 0:
					if o.draft != nil && o.save() {
						a.refreshWanted = true
					}
				case 1:
					o.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
				default:
					o.bindingScope, h.footerFocus = true, 0
					h.cycleDestination(o.config, i == 3)
					o.preview()
				}
				h.buttons = nil
				return
			}
		}
		if o.editing == nil && left(event.Mouse, tui.MouseDown) {
			at := tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}
			if id := o.ui.press(at); id != "" && (o.host == nil || strings.HasPrefix(id, "pick:")) {
				a.settingsEvent(tui.Event{Kind: tui.EventKey, Key: plainKey(tui.KeyCode{Kind: tui.KeyEnter})})
			}
			return
		}
		o.mouse(event.Mouse)
		return
	}
	if event.Kind != tui.EventKey {
		return
	}
	if (o.fromMenu || o.host != nil && !o.host.quick) && o.editing == nil && event.Key.Code == tui.CharKey('/') && event.Key.Modifiers == 0 {
		o.notice = nil
		a.findSetting(o)
		return
	}
	input := o.key(event.Key)
	switch input.kind {
	case settingsSave:
		if o.save() {
			a.refreshWanted = true
		}
	case settingsReset:
		if o.reset() {
			a.refreshWanted = true
		}
	case settingsClose:
		a.settings, a.refreshWanted = nil, true
	case settingsChoose:
		a.settings = nil
		switch input.pick {
		case "actions":
			a.showRowActions()
		case "launch-templates":
			if a.openMemberForm(destinationSettings) {
				a.loadMemberForm()
			}
		case "theme":
			a.openThemePicker()
		case "view":
			a.say("Factory views are retired; choose workspace Auto, Side or Stack.")
		default:
			a.say("This choice is not available in this build yet.")
		}
	}
}
