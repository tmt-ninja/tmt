package ops

import "strings"

// HasSettingOverride: the squad authors key itself (config/edit.rs).
func (c *Config) HasSettingOverride(squad, key string) bool {
	if aggregateTab(squad) {
		return false
	}
	return c.configItem(append([]string{"squad", squad}, strings.Split(key, ".")...)...) != nil
}

// ResetSetting removes exactly one explicit squad key, and its parent
// table when that leaves it empty, through the CAS writer.
func (c *Config) ResetSetting(squad, key string) (bool, *SquadError) {
	if !c.HasSettingOverride(squad, key) {
		return false, nil
	}
	settings, err := c.Settings(&squad, false, nil)
	if err != nil {
		return false, err
	}
	known := false
	for _, entry := range settings.Entries {
		known = known || entry.Key == key
	}
	if !known {
		return false, invalidConfig("This setting cannot be reset from the board.")
	}
	document, err := c.editDraft()
	if err != nil {
		return false, err
	}
	parts := strings.Split(key, ".")
	if problem := document.removeSetting(append([]string{"squad", squad}, parts...), len(parts) > 1); problem != nil {
		return false, invalidConfig("This setting's parent must be a table.")
	}
	draft, err := c.draftConfig(document)
	if err != nil {
		return false, err
	}
	if err := draft.validateSettingDraft(&squad, false); err != nil {
		return false, err
	}
	if _, err := c.publish(draft); err != nil {
		return false, err
	}
	return true, nil
}

// ResetRebind restores an action's default key: its authored keys go, and
// so does an `unbound` that took a default away (config/rebind.rs).
func (c *Config) ResetRebind(action string) (bool, *SquadError) {
	if _, ok := rebindable()[action]; !ok {
		return false, invalidConfig("`" + action + "` is not an action with a key.")
	}
	defaults := map[string]bool{}
	for _, scope := range allKeyScopes {
		for key, bound := range defaultBindings(scope) {
			if bound.Text == action {
				defaults[key] = true
			}
		}
	}
	configured, err := c.ConfiguredBindings()
	if err != nil {
		return false, err
	}
	draft := c
	for key, bound := range configured {
		if bound.Text == action || bound.Verb == "unbound" && defaults[key] {
			if draft, err = draft.PreviewBinding(BindingLocation{}, key, nil); err != nil {
				return false, err
			}
		}
	}
	document, err := draft.editDraft()
	if err != nil {
		return false, err
	}
	if document.root.get("bind").emptyWithoutComments() {
		document.root.remove("bind")
	}
	if draft, err = c.draftConfig(document); err != nil {
		return false, err
	}
	return c.publish(draft)
}
