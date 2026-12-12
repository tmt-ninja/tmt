package ops

import "strconv"

// The member label menus (app/labels.rs): the label picker on an agent,
// the definitions list and one definition's draft. Saving the label or a
// definition joins with the input port and the action lane.

type labelDraft struct {
	expected []BoardLabel
	value    BoardLabel
}

func labelChipOf(label BoardLabel) *menuChip {
	role, _ := lookRole(label.Color)
	return &menuChip{glyph: label.Glyph, role: role}
}

// openMemberLabel opens the label menu on the selected agent.
func (a *boardApp) openMemberLabel() {
	selected := a.workspace.Selected
	snapshot := a.snapshot()
	if selected == nil || selected.Kind != TargetMember || snapshot == nil {
		a.notice = &boardNotice{text: "Select an agent to label."}
		return
	}
	title := "Label"
	if member := snapshot.Roster.Members[selected.Identity]; member != nil {
		title = "Label · " + singleLine(member.Name)
	}
	var entries []boardMenuEntry
	for index, label := range snapshot.Preferences.Labels.Definitions {
		key := ""
		if index < 9 {
			key = strconv.Itoa(index + 1)
		}
		entries = append(entries, boardMenuEntry{chip: labelChipOf(label), key: key, label: label.Name, id: "label:" + label.ID})
	}
	entries = append(entries, boardMenuEntry{key: "0", label: "clear", id: "label:"},
		boardMenuEntry{separator: true, kind: choiceRule},
		boardMenuEntry{key: "e", label: "Edit labels…", id: "edit-labels"})
	a.menu = &boardMenu{title: title, entries: entries}
}

// openLabelEditor lists the definitions, or returns to an open draft.
func (a *boardApp) openLabelEditor() {
	if a.labelDraft != nil {
		a.labelDraftMenu()
		return
	}
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	var entries []boardMenuEntry
	for _, label := range snapshot.Preferences.Labels.Definitions {
		entries = append(entries, boardMenuEntry{chip: labelChipOf(label), label: label.Name, id: "label-definition:" + label.ID})
	}
	entries = append(entries, boardMenuEntry{label: "New label…", id: "label-new"})
	a.menu = &boardMenu{title: "Edit labels", entries: entries}
}

// openLabelDefinition drafts one definition.
func (a *boardApp) openLabelDefinition(id string) {
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	for _, label := range snapshot.Preferences.Labels.Definitions {
		if label.ID == id {
			a.labelDraft = &labelDraft{expected: append([]BoardLabel(nil), snapshot.Preferences.Labels.Definitions...), value: label}
			a.labelDraftMenu()
			return
		}
	}
	a.notice = &boardNotice{text: "Label no longer exists."}
}

func (a *boardApp) labelDraftMenu() {
	draft := a.labelDraft
	entries := []boardMenuEntry{
		{key: "g", label: "Glyph · " + singleLine(draft.value.Glyph), id: "label-field:glyph"},
		{key: "c", label: "Color · " + singleLine(draft.value.Color), id: "label-field:color"},
		{key: "n", label: "Name · " + singleLine(draft.value.Name), id: "label-field:name"},
		{key: "s", label: "Save label", id: "label-save"},
	}
	for index, label := range draft.expected {
		if label.ID != draft.value.ID {
			continue
		}
		if index > 0 {
			entries = append(entries, boardMenuEntry{label: "Move up", id: "label-move:" + strconv.Itoa(index-1)})
		}
		if index+1 < len(draft.expected) {
			entries = append(entries, boardMenuEntry{label: "Move down", id: "label-move:" + strconv.Itoa(index+1)})
		}
		entries = append(entries, boardMenuEntry{key: "d", label: "Delete label…", id: "label-delete"})
	}
	a.menu = &boardMenu{title: "Label editor", entries: entries}
}
