package ops

import (
	"reflect"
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
	if !uuidLike(member) || strings.ToLower(member) != member || !known {
		return invalidConfig("Choose a member and an existing label.")
	}
	if assigned, ok := expected.Members[member]; ok == (label != nil) && (label == nil || assigned == *label) {
		return nil
	}
	return c.write(func(document *editDocument) *SquadError {
		path := []string{"workspace", "labels", "members", member}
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
