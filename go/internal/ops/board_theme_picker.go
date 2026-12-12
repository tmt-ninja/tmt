package ops

import (
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The theme picker (board/theme_picker.rs): a disposable preview of each
// built-in base for all boards or this squad. The opening configuration is
// the save baseline; Esc restores the board's look.

const (
	themePickerFile   = "squad.theme-picker.xml"
	themePickerMarkup = `<tmt-view version="1"><tmt-modal id="theme-picker" title="theme · all boards" placement="center" class="w-72"><tmt-scroll id="choices-body"><tmt-table id="choices" bind="$.rows"><tmt-row class="grid grid-cols-[10_1_1fr] gap-0"><tmt-cell bind="row.name" token="text"/><tmt-cell bind="row.cursor" token="text"/><tmt-cell bind="row.description" wrap="true" token="text"/></tmt-row></tmt-table><tmt-repeat each="$.notes" as="note"><tmt-text bind="note.text" token="muted" wrap="true"/></tmt-repeat></tmt-scroll><tmt-text id="scope" slot="query" bind="$.query" token="accent"/><tmt-text slot="status" bind="$.status" token="blocked"/><tmt-text slot="footer" bind="$.footer" token="muted"/></tmt-modal></tmt-view>`
)

var themePickerTemplates = sync.OnceValue(func() [2]*tui.SurfaceTemplate[struct{}] {
	schema := func() tui.Schema { return pickerSchema([]string{"name", "cursor", "description"}, nil) }
	return [2]*tui.SurfaceTemplate[struct{}]{
		compilePicker(themePickerFile, themePickerMarkup, schema()),
		compilePicker(themePickerFile, strings.Replace(themePickerMarkup, "theme · all boards", "theme · this squad", 1), schema()),
	}
})

type themePicker struct {
	config *Config
	squad  string // "" without a squad
	scope  ThemeScope
	ui     *pickerState
	notice string
	// opening is the board's look before the preview, restored on cancel.
	opening Look
}

// themeDraft is the configuration with base set at scope, unwritten.
func (c *Config) themeDraft(scope ThemeScope, base string) (*Config, *SquadError) {
	document, err := parseEditDocument(string(c.original))
	if err != nil {
		return nil, invalidConfig(c.path + ": " + err.Error())
	}
	if problem := document.insertSetting(scope.themePath(), tomlString(base)); problem != nil {
		if failure, ok := problem.(editPathError); ok {
			return nil, invalidConfig("`" + strings.Join(failure.path, ".") + "` must be a table to edit its base.")
		}
	}
	return c.draftConfig(document)
}

func themeScopeLabel(scope ThemeScope) string {
	if scope.Squad == "" {
		return "all boards"
	}
	return "squad " + scope.Squad
}

func (p *themePicker) selected() string {
	selected, _ := p.ui.list.Selected()
	return selected
}

// preview is the theme the selection and scope give the board.
func (p *themePicker) preview() (clistyle.Theme, *SquadError) {
	draft, err := p.config.themeDraft(p.scope, p.selected())
	if err != nil {
		return clistyle.Theme{}, err
	}
	theme, _, err := draft.Theme(p.squad)
	return theme, err
}

// masked says a squad's own theme hides an all-boards choice.
func (p *themePicker) masked() string {
	if p.squad == "" || p.scope.Squad != "" {
		return ""
	}
	if source, err := p.config.ThemeSource(p.squad); err != nil || source != "squad" {
		return ""
	}
	theme, _, err := p.config.Theme(p.squad)
	if err != nil {
		return ""
	}
	return "squad " + p.squad + " keeps " + themeBaseName(theme) + " (its own setting) · choose this squad scope to change"
}

// openThemePicker loads the configuration and opens the picker for the
// selected row's squad, if any.
func (a *boardApp) openThemePicker() {
	squad := ""
	if selected := a.workspaceSquad(); selected != nil {
		squad = selected.Name
	}
	a.submit("Loading themes…", func(core *Core) func(a *boardApp) {
		config, err := LoadConfig(core)
		return func(a *boardApp) {
			a.notice = nil
			if err != nil {
				a.notice = &boardNotice{text: err.Message, failed: true}
				return
			}
			picker, err := newThemePicker(config, squad, a.look)
			if err != nil {
				a.notice = &boardNotice{text: err.Message, failed: true}
				return
			}
			a.openPicker(picker)
		}
	})
}

// newThemePicker is Picker::open: the squad's base selected at the
// all-boards scope.
func newThemePicker(config *Config, squad string, opening Look) (*themePicker, *SquadError) {
	theme, _, err := config.Theme(squad)
	if err != nil {
		return nil, err
	}
	var rows []tui.ListRow
	for _, base := range themeBases {
		rows = append(rows, tui.ListRow{ID: base.name})
	}
	picker := &themePicker{config: config, squad: squad, ui: newPickerState(rows), opening: opening}
	picker.ui.list.Select(themeBaseName(theme))
	if _, err := picker.preview(); err != nil {
		return nil, err
	}
	return picker, nil
}

// openPicker shows the picker over a preview of the live board.
func (a *boardApp) openPicker(picker *themePicker) {
	theme, _ := picker.preview()
	a.themePicker, a.help = picker, nil
	a.look.Theme = theme
}

// themePickerEvent is Picker::input and the app's Theme arm.
func (a *boardApp) themePickerEvent(event tui.Event) {
	p := a.themePicker
	if event.Kind == tui.EventKey {
		p.notice = ""
	}
	scope, selected := p.scope, p.selected()
	if event.Kind == tui.EventKey && (event.Key.Code.Kind == tui.KeyLeft || event.Key.Code.Kind == tui.KeyRight) {
		if p.squad != "" {
			if p.scope.Squad == "" {
				p.scope = ThemeScope{Squad: p.squad}
			} else {
				p.scope = ThemeScope{}
			}
		}
	} else {
		input := p.ui.input(event)
		if input != nil && input.Kind == tui.PickerInputEvent {
			switch input.Event.Kind {
			case tui.PickerCancel:
				a.look, a.themePicker = p.opening, nil
				return
			case tui.PickerConfirm:
				a.saveTheme()
				return
			}
		}
	}
	if scope != p.scope || selected != p.selected() {
		if theme, err := p.preview(); err == nil {
			a.look.Theme = theme
		}
	}
}

// saveTheme writes the chosen base at the chosen scope.
func (a *boardApp) saveTheme() {
	p := a.themePicker
	changed, err := p.config.SetThemeBase(p.scope, p.selected())
	if err != nil {
		p.notice = err.Message
		return
	}
	verb := "Kept"
	if changed {
		verb = "Set"
	}
	if theme, err := p.preview(); err == nil {
		a.look.Theme = theme
	}
	a.themePicker = nil
	a.say(verb + " theme " + p.selected() + " for " + themeScopeLabel(p.scope) + " (board only)")
	a.refreshWanted = true
}

func (a *boardApp) renderThemePicker(buffer *tui.Buffer, body tui.Rect) {
	p := a.themePicker
	if p == nil {
		return
	}
	notes := []any{map[string]any{"id": "board-only", "text": "Board only; CLI colors stay unchanged"}}
	if masked := p.masked(); masked != "" {
		notes = append([]any{map[string]any{"id": "masked", "text": masked}}, notes...)
	}
	query := "all boards"
	switch {
	case p.squad != "" && p.scope.Squad == "":
		query = "all boards · ←→ this squad"
	case p.squad != "":
		query = "this squad · ←→ all boards"
	}
	selected := p.selected()
	var rows []any
	for _, base := range themeBases {
		cursor := ""
		if base.name == selected {
			cursor = "›"
		}
		rows = append(rows, map[string]any{"id": base.name, "disabled": false, "name": base.name, "cursor": cursor, "description": base.description})
	}
	template := themePickerTemplates()[0]
	if p.scope.Squad != "" {
		template = themePickerTemplates()[1]
	}
	value := map[string]any{"rows": rows, "query": query, "notes": notes, "status": p.notice, "footer": "Enter save · Esc cancel · ←→ scope"}
	p.ui.render(themePickerFile, template, value, buffer, a.look, body)
}
