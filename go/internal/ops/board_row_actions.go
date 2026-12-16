package ops

import (
	"maps"
	"slices"
	"sort"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A click and a later Enter can straddle a workspace refresh. Retain the
// painted occurrence (including its room), never just a row number.
type rowAction struct {
	target  OpsTarget
	binding string
	action  *Action
	draft   *workspaceDraft
}

func (a *boardApp) openRowActionsAt(at tui.Position) {
	if a.tab != TabAgents || a.loading || a.modalOpen() || a.searching || a.input != nil {
		return
	}
	for _, hit := range a.hits {
		if hit.kind != hitRow || hit.target == (OpsTarget{}) || !hit.area.Contains(at) {
			continue
		}
		rows := a.rows()
		if hit.row < 0 || hit.row >= len(rows) || rows[hit.row].Target != hit.target {
			return
		}
		a.focus = 0
		a.lastClick = nil
		a.notice = nil
		a.workspaceSelect(hit.row)
		a.openRowActions()
		return
	}
}

// Only list actions with a handler in this slice. The binding table owns
// the shortcuts and actionOrder owns their grouping.
func (a *boardApp) rowActionLabel(action *Action, target OpsTarget) string {
	if action == nil || action.Retired || actsOnMember(action) && target.Kind != TargetMember && !a.rowAllows(action) {
		return ""
	}
	if ui := action.UI; ui != nil {
		switch ui.action {
		case "MonitorDetails":
			return "Observed values (Measure)"
		case "MemberLabel":
			return "Label agent"
		case "RenameMember":
			return "Rename agent"
		case "RemoveMember":
			return "Close and delete"
		case "MoveMembership":
			return "Move to squad"
		case "MemberSession":
			return "Member session"
		case "MemberNotes":
			return "Member checklist"
		case "MarkRead":
			return "Mark read"
		case "QuotaDetails":
			return "Quota details"
		case "Timers":
			return "Timers"
		case "AllTimers":
			return "All timers"
		case "Agents", "Activity", "Previous", "Next", "First", "Last", "Search", "Expand", "Fold", "Help", "RunCommand", "TerminalNew", "NewMember", "Rename", "SwitchTool", "IdleAlert", "WorkspaceSnapshots", "Unread", "KeepReply", "PaneTalk", "PaneMeasure", "DeleteSquad", "OrderMember":
			return ui.label
		}
		return ""
	}
	switch action.Verb {
	case "update-status", "annotate", "view-reply":
		if !a.rowAllows(action) {
			return ""
		}
		if action.Verb == "update-status" {
			return "Update status"
		}
		if action.Verb == "view-reply" {
			return "View reply"
		}
		if literal, _ := firstLiteral(action); literal == "member" {
			return "Note to member"
		}
		return "Note to lead"
	case "digest":
		if target.Kind == TargetMember && target.HasRoom && a.digestChoice(target.Identity) != nil {
			return "Digest"
		}
	case "jump", "swap", "open", "copy", "back", "refresh", "settings", "theme", "talk", "reply":
		if a.rowAllows(action) {
			return action.Text
		}
	}
	return ""
}

func (a *boardApp) openRowActions() {
	if a.modalOpen() {
		return
	}
	a.showRowActions()
}

// Settings can open the same menu above its own panel.
func (a *boardApp) showRowActions() {
	if a.tab == TabActivity && !a.loading && a.input == nil && !a.searching {
		a.menu = &boardMenu{title: "Actions", entries: []boardMenuEntry{
			{id: "range", label: "Range…"},
			{id: "estimate-basis", label: "Estimate basis…"},
			{id: "activity-checklist", label: "Checklist"},
		}}
		return
	}
	if a.tab != TabAgents || a.loading || a.input != nil || a.searching {
		return
	}
	var target OpsTarget
	title := "Actions"
	if a.workspace.Selected != nil {
		if !a.selectionVisible() {
			a.say("Select a visible row first.")
			return
		}
		target = *a.workspace.Selected
		if name, ok := Str(Path(a.selectedRow(), "name")); ok && name != "" {
			title = singleLine(name)
		}
	}
	menu := &boardMenu{title: title}
	add := func(key string, action *Action) {
		label := a.rowActionLabel(action, target)
		if label == "" {
			return
		}
		binding := key
		switch key {
		case "up", "down", "j", "k", "enter":
			// The menu owns these keys for navigation and confirmation.
			key = ""
			for _, entry := range menu.entries {
				if sameAction(entry.rowAction.action, action) {
					return
				}
			}
		}
		menu.entries = append(menu.entries, boardMenuEntry{key: key, label: label, rowAction: &rowAction{target: target, binding: binding, action: action}})
	}
	bindings := a.bindings()
	for _, key := range slices.Sorted(maps.Keys(bindings)) {
		switch key {
		case "click", "double-click", "esc", "q":
			continue
		default:
			add(key, bindings[key])
		}
	}
	extra := func(name string) {
		action := mustParseAction(name)
		for _, item := range menu.entries {
			if item.rowAction.action != nil && item.rowAction.action.Name() == action.Name() {
				return
			}
		}
		add("", action)
	}
	if a.messageTarget() != nil {
		extra("update-status")
	}
	if target.Kind == TargetMember {
		for _, name := range []string{"monitor-details", "member-session", "member-label", "rename-member", "remove-member", "move-membership"} {
			extra(name)
		}
		if a.unreadTarget(target).total > 0 {
			extra("mark-read")
		}
	}
	sort.SliceStable(menu.entries, func(i, j int) bool {
		return actionOrder(menu.entries[i].rowAction.action) < actionOrder(menu.entries[j].rowAction.action)
	})
	if d := a.form; d != nil && !d.shown {
		label := d.kind.label() + " result"
		if d.stage == stagePending {
			label = "Pending " + d.kind.label()
		}
		menu.entries = append(menu.entries, boardMenuEntry{label: label, rowAction: &rowAction{target: target, draft: d}})
	}
	if a.snapshot() != nil {
		extra("quota-details")
	}
	menu.entries = append(menu.entries, boardMenuEntry{label: "Checklist", rowAction: &rowAction{target: target}})
	a.menu = menu
}

func (a *boardApp) chooseRowAction(entry boardMenuEntry) {
	item := entry.rowAction
	var target OpsTarget
	if a.workspace.Selected != nil {
		target = *a.workspace.Selected
	}
	if a.tab != TabAgents || a.loading || target != item.target || a.workspace.Selected != nil && !a.selectionVisible() {
		a.say("The row changed. Open Actions again.")
		return
	}
	if item.draft != nil {
		if a.form == item.draft {
			a.workspaceBegin(item.draft.kind)
		} else {
			a.say("The form changed. Open Actions again.")
		}
		return
	}
	if item.action == nil {
		a.openChecklist()
		return
	}
	if item.binding != "" && !sameAction(a.bindings()[item.binding], item.action) || a.rowActionLabel(item.action, target) == "" {
		a.say("This action changed. Open Actions again.")
		return
	}
	a.perform(item.action)
}
