package ops

import (
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The row ID is also the action. Labels and displayed values may change
// while the picker is open without moving the selection to another action.
type workspaceSetting struct {
	id, label, value, hint string
}

// workspaceSquad is the selected squad, or the selected member's.
func (a *boardApp) workspaceSquad() *OpsSquad {
	selected := a.workspace.Selected
	snapshot := a.snapshot()
	if selected == nil || snapshot == nil || !(selected.Kind == TargetSquad || selected.Kind == TargetMember && selected.HasRoom) {
		return nil
	}
	for index := range snapshot.Roster.Squads {
		if snapshot.Roster.Squads[index].RoomID == selected.Room {
			return &snapshot.Roster.Squads[index]
		}
	}
	return nil
}

var workspaceLayouts = [...]string{LayoutAuto: "Auto", LayoutSide: "Side", LayoutStack: "Stack"}

func (a *boardApp) workspaceSettingEntries() []workspaceSetting {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	pref := snapshot.Preferences
	toggle := func(off bool) string {
		if off {
			return "○ Off"
		}
		return "✓ On"
	}
	entries := []workspaceSetting{
		{"tmt", coreSettingsTitle, "Name, messages, agents", "Your name, messages, agents and the saved workspace"},
		{"layout", "Layout", workspaceLayouts[pref.Layout], "Place Talk beside or below the agent list"},
		{"motion", "Motion", toggle(pref.MotionOff), "Animate the board without changing its layout"},
		{"live", "Live board", toggle(pref.LiveBoardOff), "Show usage, Flow and Reminders"},
		{"range", "Range", a.liveWindowLabel(), "Set the time span for Usage and Activity"},
		{"theme", "Theme", themeBaseName(a.look.Theme), "Preview a theme for all boards or one squad"},
	}
	if a.tab == TabAgents || a.tab == TabActivity {
		dashboard := "Agents"
		if a.tab == TabActivity {
			dashboard = "Activity"
		}
		entries = append(entries, workspaceSetting{"panels", "Panels", dashboard, "Choose which panels appear on this tab"})
	}
	if keys := a.driverKeys; keys != nil {
		value := "Set up"
		if keys.ReturnKey != nil {
			value = singleLine(*keys.ReturnKey)
		}
		entries = append(entries, workspaceSetting{"terminal", "Terminal keys", value, "Set the return key and other host shortcuts"})
	}
	entries = append(entries,
		workspaceSetting{"bindings", "Bindings", hostActionKey + " presets", "Choose how to open an agent or edit a binding"},
		workspaceSetting{"hosts", "Hosts", "", "Check host versions, running state and driver approval"},
		workspaceSetting{"launch", "Launch templates", "", "Edit the command used to start members"},
		workspaceSetting{"actions", "Actions", "", "Open actions for the current selection"},
	)
	if squad := a.workspaceSquad(); squad != nil {
		entries = append(entries, workspaceSetting{"squad:" + squad.RoomID, "Squad settings", safe(squad.Name), "Edit alerts, reminders and board preferences"})
	}
	return entries
}

// Keep the 12-row card stable for smaller menus. Let the surface measure
// longer lists so the last action is visible when the terminal has room.
var workspaceSettingsTemplate = sync.OnceValue(func() *tui.SurfaceTemplate[struct{}] {
	return compileWorkspaceSettings(" h-17")
})
var tallWorkspaceSettingsTemplate = sync.OnceValue(func() *tui.SurfaceTemplate[struct{}] {
	return compileWorkspaceSettings("")
})

func compileWorkspaceSettings(height string) *tui.SurfaceTemplate[struct{}] {
	markup := `<tmt-view version="1"><tmt-modal id="settings" title="Settings" placement="center" class="w-64` + height + `"><tmt-scroll id="body"><tmt-list id="choices" bind="$.rows" empty="Loading workspace…"><tmt-row class="grid grid-cols-[1_19_1fr] gap-x-1"><tmt-text bind="row.cursor"/><tmt-text bind="row.label" token="text" class="truncate"/><tmt-text bind="row.value" token="muted" class="truncate-middle"/></tmt-row></tmt-list></tmt-scroll><tmt-text slot="status" token="dim" bind="$.status" wrap="true"/><tmt-text slot="footer" token="muted" bind="$.footer"/></tmt-modal></tmt-view>`
	return compilePicker(helpFile, markup, pickerSchema([]string{"cursor", "label", "value"}, nil))
}

func (a *boardApp) reconcileWorkspaceSettings() []workspaceSetting {
	ui := a.help.choices
	entries := a.workspaceSettingEntries()
	var list []tui.ListRow
	for _, entry := range entries {
		list = append(list, tui.ListRow{ID: entry.id})
	}
	opening := len(ui.list.Rows()) == 0
	ui.reconcile(list)
	if opening {
		ui.list.Select(a.lastSetting)
	}
	return entries
}

func (a *boardApp) renderWorkspaceSettings(buffer *tui.Buffer, body tui.Rect) {
	ui := a.help.choices
	entries := a.reconcileWorkspaceSettings()
	selected, _ := ui.list.Selected()
	rows := []any{}
	hint := ""
	action := "Enter open"
	for _, entry := range entries {
		cursor := ""
		if selected == entry.id {
			cursor, hint = "›", entry.hint
			if selected == "motion" || selected == "live" {
				action = "Space toggle"
			}
		}
		rows = append(rows, map[string]any{"id": entry.id, "disabled": false, "cursor": cursor, "label": entry.label, "value": entry.value})
	}
	footer := "↑↓ move · " + action + " · Tab help · Esc close"
	if body.Width < 52 {
		footer = "↑↓ · " + action + " · Tab help · Esc"
	}
	template := workspaceSettingsTemplate
	if len(entries) > 12 {
		template = tallWorkspaceSettingsTemplate
	}
	ui.render(helpFile, template(), map[string]any{"rows": rows, "status": hint, "footer": footer, "query": "", "notes": []any{}}, buffer, a.look, body)
	areas := ui.frame.Areas
	areas.Position = tui.Rect{}
	a.frameDialogCard(buffer, areas, false)
}

func (a *boardApp) openWorkspaceLayout() {
	menu := &boardMenu{title: "Layout", selected: int(a.snapshot().Preferences.Layout), choiceHint: "↑↓ · Enter apply · Esc back"}
	for layout, name := range workspaceLayouts {
		label := name + "    " + [...]string{"Fit the terminal", "Talk beside the list", "Talk below the list"}[layout]
		if menu.selected == layout {
			label += "  ✓"
		}
		menu.entries = append(menu.entries, boardMenuEntry{label: label, kind: choiceAction, discover: func(app *boardApp) {
			if snapshot := app.snapshot(); snapshot != nil && snapshot.Preferences.Layout != OpsLayout(layout) {
				next := snapshot.Preferences
				next.Layout = OpsLayout(layout)
				app.workspaceSave(next, "Layout saved.")
			}
		}})
	}
	a.menu = menu
}
