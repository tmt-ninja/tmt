package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// `tmt ops squad config show|set` (settings.rs).

func runConfigCommand(config *Config, sub *Matches) (*Object, *SquadError) {
	command, flags := sub.Sub.Command.Spec.Name, sub.Sub
	var squad *string
	if name, ok := flags.Value("squad"); ok {
		if !validSquadName(name) {
			return nil, squadNameInvalid(name)
		}
		squad = &name
	}
	var changed *bool
	key, _ := flags.Value("key")
	if command == "set" {
		value, _ := flags.Value("value")
		set, err := config.SetSetting(squad, key, value)
		if err != nil {
			return nil, err
		}
		changed = &set
	}
	context := squad
	if command == "show" {
		if name, ok := flags.Value("tab"); ok {
			tab, err := tabKey(config, name)
			if err != nil {
				return nil, err
			}
			context = &tab
		}
	}
	settings, err := config.Settings(context, tmuxSocket() != "", nil)
	if err != nil {
		return nil, err
	}
	result := settings.Value()
	if changed != nil {
		result.Set("changed", *changed)
		notice, err := config.savedNotice(squad, key)
		if err != nil {
			return nil, err
		}
		if notice != "" {
			notices, _ := result.Get("notices").([]any)
			result.Set("notices", append(notices, notice))
		}
	}
	return result, nil
}

// settingDisplay is a value as the settings table shows it.
func settingDisplay(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return Encode(value)
}

func settingsText(document any, term clistyle.Terminal) string {
	context, ok := Str(Path(document, "context"))
	if !ok {
		context = "board defaults"
	}
	fields := []clistyle.DetailField{
		{Label: "file", Value: settingDisplay(Path(document, "path"))},
		{Label: "context", Value: context},
		{Label: "host", Value: settingDisplay(Path(document, "host"))},
	}
	entries, _ := Arr(Path(document, "entries"))
	for _, entry := range entries {
		editable := "read-only"
		if Path(entry, "editable") == true {
			editable = "editable"
		}
		fields = append(fields, clistyle.DetailField{Label: settingDisplay(Path(entry, "key")),
			Value: settingDisplay(Path(entry, "value")) + "  [from " + settingDisplay(Path(entry, "source")) + "; " + editable + "]"})
	}
	notices, _ := Arr(Path(document, "notices"))
	for _, notice := range notices {
		fields = append(fields, clistyle.DetailField{Label: "notice", Value: settingDisplay(notice)})
	}
	var b strings.Builder
	_ = clistyle.WriteDetail(&b, term, "SETTINGS", fields)
	return b.String()
}

func (a *app) runConfig(sub *Matches) int {
	outcome, err := func() (Outcome, *SquadError) {
		core, err := discoverCore()
		if err != nil {
			return Outcome{}, err
		}
		config, err := LoadConfig(core)
		if err != nil {
			return Outcome{}, err
		}
		if err := MigrateMe(core, config); err != nil {
			return Outcome{}, err
		}
		document, err := runConfigCommand(config, sub)
		if err != nil {
			return Outcome{}, err
		}
		if key, _ := sub.Sub.Value("key"); sub.Sub.Command.Spec.Name == "set" && strings.HasPrefix(key, "idle_alert.") {
			if notice := idleDutyNotice(core, config.idleDuty()); notice != "" {
				notices, _ := document.Get("notices").([]any)
				document.Set("notices", append(notices, notice))
			}
		}
		return done(document), nil
	}()
	return a.finishOutcome(outcome, err, func(term clistyle.Terminal) string {
		return settingsText(outcome.Document, term)
	}, nil)
}
