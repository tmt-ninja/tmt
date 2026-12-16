package ops

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The preview owns only the active tab's policy. Reloads can replace the
// underlying snapshot, but never advance the revision that Save checks.
type panelsPicker struct {
	parent        *boardHelp
	expected      OpsPreferences
	draft         Panels
	reset, saving bool
	notice        string
	ui            *pickerState
}

const panelsFile = "ops.panels-picker.xml"
const panelsMarkup = `<tmt-view version="1"><tmt-modal id="panels-picker" title="Panels" placement="center" class="w-72"><tmt-scroll id="choices-body"><tmt-table id="choices" bind="$.rows"><tmt-row class="grid grid-cols-[3_1fr] gap-0"><tmt-cell bind="row.mark" token="text"/><tmt-cell bind="row.label" token="text"/></tmt-row></tmt-table></tmt-scroll><tmt-text slot="query" bind="$.query" token="muted"/><tmt-text slot="status" bind="$.status" token="blocked"/><tmt-text slot="footer" bind="$.footer" token="muted"/></tmt-modal></tmt-view>`

var panelsTemplate = sync.OnceValue(func() *tui.SurfaceTemplate[struct{}] {
	return compilePicker(panelsFile, panelsMarkup, pickerSchema([]string{"mark", "label"}, nil))
})

func (a *boardApp) openPanels() {
	if a.loading || a.inFlight > 0 || len(a.jobs) > 0 {
		a.say("Wait for the pending workspace action before changing panels.")
		return
	}
	s := a.snapshot()
	if s == nil {
		return
	}
	p := &panelsPicker{parent: a.help, expected: s.Preferences, draft: s.Preferences.overviewPanels()}
	if a.tab == TabActivity {
		p.draft = s.Preferences.digestPanels()
	}
	p.ui = newPickerState(p.rows())
	a.help, a.panels = nil, p
}

func (p *panelsPicker) rows() []tui.ListRow {
	var rows []tui.ListRow
	for _, i := range p.draft.order {
		if p.draft.kind == overviewPanelKind && (i == OverviewSummary || i == OverviewExchanges) {
			continue
		}
		rows = append(rows, tui.ListRow{ID: p.draft.kind.keys[i], Disabled: p.saving})
	}
	for _, id := range []string{p.draft.kind.sideKey, "actions-divider", "cancel", "reset", "save"} {
		rows = append(rows, tui.ListRow{ID: id, Disabled: id == "actions-divider" || p.saving && id != "cancel"})
	}
	return rows
}

func (p *panelsPicker) render(b *tui.Buffer, look Look, body tui.Rect) {
	labels := map[string]string{
		"digest":          "Digest (fixed section)",
		"subscriptions":   "Subscription quota",
		"usage":           "Usage (fixed header)",
		"monitor":         "Squads / Agents (fixed body)",
		"chart":           "Usage chart",
		"list":            "Member list",
		"conversation":    "Conversation side pane",
		"details":         "Details side pane",
		"actions-divider": strings.Repeat("─", 68),
		"cancel":          "Cancel",
		"reset":           "Reset to default",
		"save":            "Save",
	}
	if p.draft.kind == overviewPanelKind {
		labels["subscriptions"] = "Quota in Usage (fixed row)"
	}
	var rows []any
	for _, row := range p.ui.list.Rows() {
		mark := ""
		if i := slices.Index(p.draft.kind.keys, row.ID); i >= 0 && p.draft.Shown(i) || row.ID == p.draft.kind.sideKey && p.draft.SideShown() {
			mark = "✓"
		}
		rows = append(rows, map[string]any{"id": row.ID, "disabled": row.Disabled, "mark": mark, "label": labels[row.ID]})
	}
	footer := "↑↓ select · Enter/Space toggle · Esc cancel"
	if p.saving {
		footer = "Saving… · Cancel/Esc close"
	}
	p.ui.render(panelsFile, panelsTemplate(), map[string]any{"rows": rows, "query": "", "status": p.notice, "footer": footer, "notes": []any{}}, b, look, body)
}

// A left press activates even the already-selected row. Ignore stale geometry.
func (p *panelsPicker) press(at tui.Position) string {
	ui := p.ui
	if ui.frame == nil || ui.frame.List == nil {
		return ""
	}
	list := ui.frame.List
	if !list.Viewport.Contains(at) || list.Viewport != ui.list.Scroll.Viewport() || list.Offset != ui.list.Scroll.Offset() || !slices.Equal(list.Rows, ui.list.Rows()) {
		return ""
	}
	for _, hit := range list.Geometry {
		if hit.Visible.Contains(at) {
			ui.list.Select(hit.ID)
			if selected, ok := ui.list.Selected(); ok && selected == hit.ID {
				return selected
			}
			break
		}
	}
	return ""
}

func (a *boardApp) panelsEvent(event tui.Event) {
	p := a.panels
	var id string
	switch {
	case event.Kind == tui.EventMouse && left(event.Mouse, tui.MouseDown):
		at := tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}
		if outer := p.ui.outer(); outer != nil && !outer.Contains(at) {
			a.panels, a.help = nil, p.parent
			return
		}
		id = p.press(at)
	case event.Kind == tui.EventKey && event.Key.Code.Kind == tui.KeyEsc:
		a.panels, a.help = nil, p.parent
		return
	case p.saving:
		return
	default:
		if event.Kind == tui.EventKey && event.Key.Modifiers == 0 {
			switch event.Key.Code {
			case tui.CharKey('u'), tui.CharKey('d'):
				p.notice = "Dashboard sections have fixed positions."
				return
			case tui.CharKey(' '):
				event.Key.Code = tui.KeyCode{Kind: tui.KeyEnter}
			}
		}
		input := p.ui.input(event)
		if input == nil || input.Kind != tui.PickerInputEvent {
			return
		}
		switch input.Event.Kind {
		case tui.PickerCancel:
			a.panels, a.help = nil, p.parent
			return
		case tui.PickerConfirm:
			id = input.Event.Value
		default:
			return
		}
	}
	if id == "" || p.saving && id != "cancel" {
		return
	}
	p.notice = ""
	switch id {
	case "cancel":
		a.panels, a.help = nil, p.parent
	case "reset":
		p.draft = defaultPanels(p.draft.kind)
		p.reset = true
	case "save":
		a.savePanels(p)
	default:
		next := p.draft
		if id == next.kind.sideKey {
			next.sideShown = !next.sideShown
		} else {
			i := slices.Index(next.kind.keys, id)
			if i < 0 {
				return
			}
			next.hidden = maps.Clone(next.hidden)
			if next.Shown(i) {
				next.hidden[i] = true
			} else {
				delete(next.hidden, i)
			}
		}
		if problem := next.validate(); problem != "" {
			p.notice = problem
			return
		}
		p.draft, p.reset = next, false
	}
}

func (a *boardApp) savePanels(p *panelsPicker) {
	if a.inFlight > 0 || len(a.jobs) > 0 {
		p.notice = "Wait for the pending workspace action before saving."
		return
	}
	p.saving = true
	p.ui.reconcile(p.rows())
	expected, policy, reset := p.expected, p.draft, p.reset
	a.submit("", func(core *Core) func(*boardApp) {
		config, err := LoadConfig(core)
		if err == nil {
			err = config.savePanels(expected, policy, reset)
		}
		return func(a *boardApp) {
			if a.panels != p {
				return
			}
			if err != nil {
				p.saving = false
				p.notice = err.Message
				p.ui.reconcile(p.rows())
				return
			}
			a.panels = nil
			var saved *PanelSetting
			if !reset {
				saved = &PanelSetting{policy: policy}
			}
			if policy.kind == overviewPanelKind {
				expected.OverviewPanels = saved
			} else {
				expected.DigestPanels = saved
			}
			a.finishedWorkspacePreferences(expected, "Panels saved.")
			if policy.kind == overviewPanelKind {
				if !policy.SideShown() {
					a.focus = 0
				} else if !policy.Shown(OverviewMonitor) {
					a.focus = 1
				}
			}
		}
	})
}

// Write only visibility. Preserve the user's order and other dashboard.
func (c *Config) savePanels(expected OpsPreferences, policy Panels, reset bool) *SquadError {
	if err := c.checkWorkspacePreferences(expected); err != nil {
		return err
	}
	if problem := policy.validate(); problem != "" {
		return invalidConfig(problem)
	}
	key, observed := "overview_panels", expected.OverviewPanels
	if policy.kind == digestPanelKind {
		key, observed = "digest_panels", expected.DigestPanels
	}
	if !reset && observed != nil && observed.Error() != "" {
		return invalidConfig("Reset the invalid panel policy before saving: " + observed.Error())
	}
	return c.write(func(document *editDocument) *SquadError {
		if reset {
			if err := document.removeSetting([]string{"workspace", key}, true); err != nil {
				return pathError(err, "reset panels")
			}
			return nil
		}
		// Legacy Activity files can name retired panels. Visibility edits
		// must not silently erase those names or rewrite the authored order.
		var hidden []any
		prior, _ := c.configItem("workspace", key, "hidden").([]any)
		for _, value := range prior {
			if name, ok := value.(string); ok && slices.Contains(policy.kind.retired, name) {
				hidden = append(hidden, name)
			}
		}
		for _, i := range policy.order {
			if !policy.Shown(i) {
				hidden = append(hidden, policy.kind.keys[i])
			}
		}
		for _, field := range [][2]string{{"hidden", tomlArray(hidden)}, {policy.kind.sideKey, strconv.FormatBool(policy.sideShown)}} {
			if err := document.insertSetting([]string{"workspace", key, field[0]}, field[1]); err != nil {
				return pathError(err, "save panels")
			}
		}
		return nil
	})
}
