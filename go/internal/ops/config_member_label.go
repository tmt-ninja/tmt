package ops

import (
	"reflect"
	"slices"
	"strings"
)

// SaveMemberLabel changes only one assignment after the person chooses or
// clears it (config/workspace.rs save_member_label).
func (c *Config) SaveMemberLabel(expected WorkspaceLabels, member string, label *string) *SquadError {
	current, err := c.WorkspaceLabels()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, expected) {
		return invalidConfig("Labels changed; reload before saving.")
	}
	known := label == nil
	for _, definition := range expected.Definitions {
		known = known || label != nil && definition.ID == *label
	}
	if !canonicalIdentity(member) || !known {
		return invalidConfig("Choose a member and an existing label.")
	}
	if assigned, ok := expected.Members[member]; ok == (label != nil) && (label == nil || assigned == *label) {
		return nil
	}
	return c.write(func(document *editDocument) *SquadError {
		path := []string{"workspace", "labels", "members", member}
		// Pin the palette on first assignment so older boards can read new IDs.
		if label != nil {
			labels := document.ensureTable(path[:2])
			if labels == nil {
				return invalidConfig("Invalid labels table.")
			}
			if labels.get("definitions") == nil {
				array := &editArray{}
				for i, d := range expected.Definitions {
					array.insert(i, labelInline(d))
				}
				labels.insert(&editKey{name: "definitions"}, &editItem{value: &editValue{raw: array.String()}})
			}
		}
		var problem error
		// Missing tables are written as their own headers, as toml_edit does.
		if label != nil && document.ensureTable(path[:3]) == nil {
			return invalidConfig("`workspace.labels.members` must be a table.")
		}
		if label != nil {
			problem = document.insertSetting(path, tomlString(*label))
		} else {
			problem = document.removeSetting(path, false)
		}
		if problem != nil {
			return invalidConfig("`workspace.labels.members` must be a table.")
		}
		return nil
	})
}

// labelEditKind is LabelEdit's variant.
type labelEditKind int

const (
	labelUpsert labelEditKind = iota
	labelMove
	labelDelete
	// labelReset puts the standard labels back; labelClear only takes every
	// label off its agent.
	labelReset
	labelClear
)

// labelEdit is one confirmed definition edit: the label to upsert, or the
// id to move to index or delete.
type labelEdit struct {
	kind  labelEditKind
	label BoardLabel
	id    string
	index int
}

func labelInline(label BoardLabel) *editValue {
	table := &editTable{preamble: ptr("")}
	for _, field := range [][2]string{{"id", label.ID}, {"glyph", label.Glyph}, {"color", label.Color}, {"name", label.Name}} {
		table.insert(&editKey{name: field[0]}, &editItem{value: &editValue{raw: tomlString(field[1])}})
	}
	var b strings.Builder
	table.writeInline(&b)
	return &editValue{raw: b.String()}
}

// SaveLabelEdit applies one definition edit without rewriting other
// settings (config/workspace.rs save_label_edit).
func (c *Config) SaveLabelEdit(expected WorkspaceLabels, edit labelEdit) *SquadError {
	current, err := c.WorkspaceLabels()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, expected) {
		return invalidConfig("Labels changed; reload before saving.")
	}
	position := func(id string) int {
		for index, label := range expected.Definitions {
			if label.ID == id {
				return index
			}
		}
		return -1
	}
	index := -1
	switch edit.kind {
	case labelUpsert:
		if err := validateLabel(edit.label); err != nil {
			return err
		}
		if index = position(edit.label.ID); index < 0 && len(expected.Definitions) >= 32 {
			return invalidConfig("A maximum of 32 labels is allowed.")
		}
		if index >= 0 && expected.Definitions[index] == edit.label {
			return nil
		}
	case labelMove, labelDelete:
		if edit.kind == labelMove && edit.index >= len(expected.Definitions) {
			return invalidConfig("Label order is out of range.")
		}
		if index = position(edit.id); index < 0 {
			return invalidConfig("Label no longer exists.")
		}
		if edit.kind == labelMove && edit.index == index {
			return nil
		}
	}
	standard := defaultLabels().Definitions
	return c.write(func(document *editDocument) *SquadError {
		labels := document.ensureTable([]string{"workspace", "labels"})
		if labels == nil {
			return invalidConfig("`workspace.labels` must be a table.")
		}
		if edit.kind == labelReset || edit.kind == labelClear {
			if edit.kind == labelReset {
				array := &editArray{}
				for _, definition := range standard {
					array.insert(len(array.elements), labelInline(definition))
				}
				if item := labels.get("definitions"); item == nil {
					labels.insert(&editKey{name: "definitions"}, &editItem{value: &editValue{raw: array.String()}})
				} else if item.value == nil {
					return invalidConfig("`workspace.labels.definitions` must be an array.")
				} else {
					item.value.raw, item.value.inline = array.String(), nil
				}
			}
			if members := labels.get("members").tableLike(); members != nil {
				for member, label := range expected.Members {
					if edit.kind == labelClear || !slices.ContainsFunc(standard, func(l BoardLabel) bool { return l.ID == label }) {
						members.remove(member)
					}
				}
			}
			return nil
		}
		item := labels.get("definitions")
		if item == nil {
			array := &editArray{}
			for _, definition := range expected.Definitions {
				array.insert(len(array.elements), labelInline(definition))
			}
			item = &editItem{value: &editValue{raw: array.String()}}
			labels.insert(&editKey{name: "definitions"}, item)
		}
		if item.value == nil {
			return invalidConfig("`workspace.labels.definitions` must be an array.")
		}
		array, problem := parseEditArray(item.value.raw)
		if problem != nil || len(array.elements) != len(expected.Definitions) {
			return invalidConfig("`workspace.labels.definitions` must be an array.")
		}
		switch edit.kind {
		case labelUpsert:
			if index < 0 {
				array.insert(len(array.elements), labelInline(edit.label))
				break
			}
			element := array.elements[index]
			table := (&editItem{value: element}).tableLike()
			if table == nil {
				return invalidConfig("`workspace.labels.definitions` must hold tables.")
			}
			for _, field := range [][2]string{{"glyph", edit.label.Glyph}, {"color", edit.label.Color}, {"name", edit.label.Name}} {
				old := table.get(field[0])
				if old == nil || old.value == nil {
					return invalidConfig("`workspace.labels.definitions` must hold tables.")
				}
				if text, problem := decodeKeyString(old.value.raw); problem != nil || text != field[1] {
					old.value.raw, old.value.inline = tomlString(field[1]), nil
				}
			}
			var b strings.Builder
			table.writeInline(&b)
			element.raw, element.inline = b.String(), nil
		case labelMove:
			array.insert(edit.index, array.remove(index))
		case labelDelete:
			array.remove(index)
		}
		item.value.raw, item.value.inline = array.String(), nil
		if edit.kind == labelDelete {
			if members := labels.get("members").tableLike(); members != nil {
				for member, label := range expected.Members {
					if label == edit.id {
						members.remove(member)
					}
				}
			}
		}
		return nil
	})
}
