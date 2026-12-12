package ops

import (
	"slices"
	"strconv"
	"strings"
)

// HasDriverKeySettings: ops.toml has the driver's key table (config.rs).
func (c *Config) HasDriverKeySettings(driver KeyDriver) bool {
	return c.document.Get(driver.Table()) != nil
}

// SetDriverKey writes one terminal key slot, or clears it with key nil,
// and optionally the host's z binding (config.rs set_driver_key).
func (c *Config) SetDriverKey(driver KeyDriver, slot string, key *DriverKey, jump *string) *SquadError {
	if !slices.Contains([]string{"popup", "pane", "back", "lead"}, slot) {
		return invalidConfig("Unknown Ops key.")
	}
	if driver == KeyHosted && slot == "back" && key == nil {
		return invalidConfig("Choose a return key for the hosted terminal.")
	}
	if _, err := c.DriverKeys(driver); err != nil {
		return err
	}
	document, err := c.editDraft()
	if err != nil {
		return err
	}
	section := driver.Table()
	if document.ensureTable([]string{section}) == nil {
		return invalidConfig("`" + section + "` must be a table.")
	}
	set := func(name, raw string) *SquadError {
		if problem := document.insertSetting([]string{section, name}, raw); problem != nil {
			return invalidConfig("`" + section + "` must be a table.")
		}
		return nil
	}
	remove := func(name string) { _ = document.removeSetting([]string{section, name}, false) }
	text := ""
	if key != nil {
		text = key.Key
	}
	if err := set(slot, tomlString(text)); err != nil {
		return err
	}
	if key != nil {
		if err := set(slot+"_prefix", strconv.FormatBool(key.Prefix)); err != nil {
			return err
		}
		if err := set(slot+"_action", tomlString(key.Action.Setting())); err != nil {
			return err
		}
	} else {
		remove(slot + "_prefix")
		remove(slot + "_action")
	}
	if key != nil && key.Action.Kind == KeyCommand {
		words := make([]string, len(key.Action.Command))
		for i, word := range key.Action.Command {
			words[i] = tomlString(word)
		}
		if err := set(slot+"_command", "["+strings.Join(words, ", ")+"]"); err != nil {
			return err
		}
	} else {
		remove(slot + "_command")
	}
	proposed, err := c.draftConfig(document)
	if err != nil {
		return err
	}
	if _, err := proposed.DriverKeys(driver); err != nil {
		return err
	}
	if jump != nil {
		host := section
		if driver == KeyHosted {
			host = "pty"
		}
		if proposed, err = proposed.PreviewBinding(BindingLocation{Host: host}, "z", jump); err != nil {
			return err
		}
	}
	_, err = c.publish(proposed)
	return err
}
