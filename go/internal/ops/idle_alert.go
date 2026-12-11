package ops

import "time"

// IdleAlert is [squad.<name>.idle_alert]: the opt-in notice to a lead about
// a member idle too long (config/idle_alert.rs).
type IdleAlert struct {
	Enabled bool
	After   time.Duration
}

// IdleAlert reads a squad's idle alert, off with 30m by default.
func (c *Config) IdleAlert(squad string) (IdleAlert, *SquadError) {
	place := "squad." + squad + ".idle_alert"
	setting := IdleAlert{After: 30 * time.Minute}
	own, err := c.squadTable(squad)
	if err != nil {
		return IdleAlert{}, err
	}
	item := own.Get("idle_alert")
	if item == nil {
		return setting, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return IdleAlert{}, invalidConfig("`" + place + "` must be a table.")
	}
	for _, key := range table.Keys() {
		value := table.Get(key)
		switch key {
		case "enabled":
			if setting.Enabled, ok = value.(bool); !ok {
				return IdleAlert{}, invalidConfig("`" + place + ".enabled` must be true or false.")
			}
		case "after":
			wrong := invalidConfig("`" + place + ".after` must be 5m-24h in whole s/m/h units, such as \"30m\".")
			text, ok := value.(string)
			if !ok || text == "" || !(text[0] >= '0' && text[0] <= '9') {
				return IdleAlert{}, wrong
			}
			after, ok := configDuration(text, "smh")
			if !ok || after < 5*time.Minute || after > 24*time.Hour {
				return IdleAlert{}, wrong
			}
			setting.After = after
		default:
			return IdleAlert{}, invalidConfig("`" + place + "." + key + "` is not an idle alert setting; use enabled and after.")
		}
	}
	return setting, nil
}

// IdleAlertSquads lists squads with idle_alert.enabled = true.
func (c *Config) IdleAlertSquads() []string {
	var names []string
	squads, _ := TableLike(c.document.Get("squad"))
	for _, name := range squads.Keys() {
		squad, _ := TableLike(squads.Get(name))
		alert, _ := TableLike(squad.Get("idle_alert"))
		if enabled, _ := alert.Get("enabled").(bool); enabled {
			names = append(names, name)
		}
	}
	return names
}
