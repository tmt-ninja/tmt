package ops

import "strings"

// workspaceSetting is one workspace settings row (app/workspace.rs
// workspace_setting_entries); a divider is a rule row. Choosing one joins
// with the input port.
type workspaceSetting struct {
	label   string
	divider bool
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

func (a *boardApp) workspaceSettingEntries() []workspaceSetting {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	current := func(yes bool) string {
		if yes {
			return " (current)"
		}
		return ""
	}
	var entries []workspaceSetting
	for _, layout := range []struct {
		value OpsLayout
		label string
	}{{LayoutAuto, "Auto layout"}, {LayoutSide, "Side layout"}, {LayoutStack, "Stack layout"}} {
		entries = append(entries, workspaceSetting{label: layout.label + current(snapshot.Preferences.Layout == layout.value)})
	}
	motion := "on"
	if snapshot.Preferences.MotionOff {
		motion = "off"
	}
	entries = append(entries, workspaceSetting{label: "Motion: " + motion})
	live := "on"
	if snapshot.Preferences.LiveBoardOff {
		live = "off"
	}
	entries = append(entries, workspaceSetting{label: "Live board: " + live})
	for _, window := range []DigestWindow{DigestDay, DigestWeek, DigestMonth} {
		entries = append(entries, workspaceSetting{label: "Digest window: " + window.label() + current(a.digestWindow == window)})
	}
	for _, tokRange := range []TokRange{TokFiveMinutes, TokTenMinutes, TokHour, TokThreeHours, TokSixHours, TokDay, TokWeek} {
		entries = append(entries, workspaceSetting{label: "TOK range: " + tokRange.Argument() + current(a.tokRange() == tokRange)})
	}
	entries = append(entries, workspaceSetting{label: "Bindings · " + hostActionKey + " presets"}, workspaceSetting{label: "Launch templates…"})
	for _, label := range []string{"Theme", "Token window", "Actions"} {
		entries = append(entries, workspaceSetting{label: label})
	}
	if a.tab == TabAgents || a.tab == TabActivity {
		entries = append(entries, workspaceSetting{label: "Panels"})
	}
	if squad := a.workspaceSquad(); squad != nil {
		// The menu truncates labels, so a long rule fills any width.
		entries = append(entries, workspaceSetting{label: strings.Repeat("─", 48), divider: true},
			workspaceSetting{label: "Squad settings: " + safe(squad.Name)})
	}
	return entries
}
