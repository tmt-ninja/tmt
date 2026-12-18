package ops

import (
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The member label menus (app/labels.rs): the label picker on an agent,
// the definitions list and one definition's draft. Saving the label or a
// definition joins with the input port and the action lane.

type labelDraft struct {
	expected WorkspaceLabels
	// original is the saved definition; nil for a new label.
	original *BoardLabel
	value    BoardLabel
	field    string
	// pending is a save on the lane.
	pending bool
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
		title = "Status label · " + singleLine(member.Name)
	}
	selectedIndex := 0
	current := snapshot.Preferences.Labels.Members[selected.Identity]
	var entries []boardMenuEntry
	for index, label := range snapshot.Preferences.Labels.Definitions {
		key := ""
		if index < 9 {
			key = strconv.Itoa(index + 1)
		}
		name := label.Name
		if current == label.ID {
			selectedIndex = index
			name += "  ✓"
		}
		entries = append(entries, boardMenuEntry{chip: labelChipOf(label), key: key, label: name, id: "label:" + label.ID})
	}
	entries = append(entries, boardMenuEntry{key: "0", label: "clear", id: "label:"},
		boardMenuEntry{separator: true, kind: choiceRule},
		boardMenuEntry{key: "e", label: "Edit labels…", id: "edit-labels"})
	a.menu = &boardMenu{title: title, entries: entries, selected: selectedIndex, labelTarget: ptr(*selected)}
}

// openLabelEditor lists the definitions, or returns to an open draft.
func (a *boardApp) openLabelEditor() {
	if a.labelDraft != nil && a.labelDraft.pending {
		a.say("A label save is already in progress.")
		return
	}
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
			original := label
			a.labelDraft = &labelDraft{expected: snapshot.Preferences.Labels, original: &original, value: label}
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
	for index, label := range draft.expected.Definitions {
		if label.ID != draft.value.ID {
			continue
		}
		if index > 0 {
			entries = append(entries, boardMenuEntry{label: "Move up", id: "label-move:" + strconv.Itoa(index-1)})
		}
		if index+1 < len(draft.expected.Definitions) {
			entries = append(entries, boardMenuEntry{label: "Move down", id: "label-move:" + strconv.Itoa(index+1)})
		}
		entries = append(entries, boardMenuEntry{key: "d", label: "Delete label…", id: "label-delete"})
	}
	a.menu = &boardMenu{title: "Label editor", entries: entries}
}

// newLabelDefinition drafts a label under the first free label-N id.
func (a *boardApp) newLabelDefinition() {
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	labels := snapshot.Preferences.Labels
	if len(labels.Definitions) >= 32 {
		a.say("A maximum of 32 labels is allowed.")
		return
	}
	// At most 31 definitions exist here, so one of these 32 IDs is free.
	id := ""
	for number := 1; id == ""; number++ {
		id = "label-" + strconv.Itoa(number)
		for _, label := range labels.Definitions {
			if label.ID == id {
				id = ""
				break
			}
		}
	}
	a.labelDraft = &labelDraft{expected: labels, value: BoardLabel{ID: id, Glyph: "?", Color: "muted"}}
	a.labelDraftMenu()
}

// editLabelField picks a color, or asks for a glyph or name.
func (a *boardApp) editLabelField(field string) {
	if field != "color" {
		draft := a.labelDraft
		value := draft.value.Name
		if field == "glyph" {
			value = draft.value.Glyph
		}
		draft.field = field
		a.menu = nil
		a.input = &boardInput{prompt: "Label " + field, text: tui.NewEditor(value), compose: composeWorkspace}
		return
	}
	var entries []boardMenuEntry
	for _, color := range []string{"waiting", "unread", "muted", "blocked", "working"} {
		entries = append(entries, boardMenuEntry{label: color, id: "label-color:" + color})
	}
	a.menu = &boardMenu{title: "Label color", entries: entries}
}

const (
	invalidGlyph     = "Use one nonblank character or emoji, one or two cells wide, without joined characters."
	invalidLabelName = "Label names must be nonblank text."
)

func (a *boardApp) labelFieldKey(key tui.KeyEvent) {
	draft := a.labelDraft
	if key.Code.Kind != tui.KeyEnter && key.Code.Kind != tui.KeyEsc {
		width := uint16(80)
		if a.inputViewport != nil {
			width = a.inputViewport.Width
		}
		a.input.text.Key(key, width, inputLimit)
		return
	}
	// Escape retains unfinished text. Only Enter validates the field.
	value := a.input.text.String()
	if draft.field == "glyph" {
		if key.Code.Kind == tui.KeyEnter && !tui.IsSingleCellOrWideGrapheme(value) {
			a.say(invalidGlyph)
			return
		}
		draft.value.Glyph = value
	} else {
		if key.Code.Kind == tui.KeyEnter && !validLabelName(value) {
			a.say(invalidLabelName)
			return
		}
		draft.value.Name = value
	}
	draft.field, a.input = "", nil
	a.labelDraftMenu()
}

func (a *boardApp) saveLabelDefinition() {
	draft := a.labelDraft
	switch {
	case !tui.IsSingleCellOrWideGrapheme(draft.value.Glyph):
		a.say(invalidGlyph)
	case !validLabelName(draft.value.Name):
		a.say(invalidLabelName)
	default:
		a.applyLabelEdit(labelEdit{kind: labelUpsert, label: draft.value})
	}
}

func (a *boardApp) moveLabelDefinition(index int) {
	draft := a.labelDraft
	if draft.original == nil || *draft.original != draft.value {
		a.say("Save the label before changing its order.")
		return
	}
	a.applyLabelEdit(labelEdit{kind: labelMove, id: draft.value.ID, index: index})
}

func (a *boardApp) deleteLabelDefinition() {
	id := a.labelDraft.value.ID
	a.confirmWith("Delete label?", []string{"Remove " + singleLine(a.labelDraft.value.Name) + " and clear its member assignments?"}, "Delete", true,
		func(a *boardApp) { a.applyLabelEdit(labelEdit{kind: labelDelete, id: id}) })
}

// applyLabelEdit saves one definition edit on the lane.
func (a *boardApp) applyLabelEdit(edit labelEdit) {
	draft := a.labelDraft
	if draft == nil {
		return
	}
	if draft.pending {
		a.say("A label save is already in progress.")
		return
	}
	draft.pending, a.menu = true, nil
	expected := draft.expected
	a.submit("Saving labels…", func(core *Core) func(a *boardApp) {
		config, err := LoadConfig(core)
		if err == nil {
			err = config.SaveLabelEdit(expected, edit)
		}
		var preferences OpsPreferences
		if err == nil {
			preferences, err = config.WorkspacePreferences()
		}
		return func(a *boardApp) {
			if a.labelDraft != nil {
				a.labelDraft.pending = false
			}
			if err != nil {
				a.notice = &boardNotice{text: err.Message, failed: true}
				return
			}
			a.labelDraft = nil
			a.finishedWorkspacePreferences(preferences, "Labels saved.")
		}
	})
}
