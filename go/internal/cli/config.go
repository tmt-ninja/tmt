package cli

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const configThemeBases = "tmt, tmt-light, terminal, mono"

type configChange struct{ message string }

func (r configChange) Human(w io.Writer) error    { return success(w, r.message) }
func (r configChange) JSON() any                  { return map[string]bool{"ok": true} }
func (r configChange) HumanStream() output.Stream { return output.Stdout }
func (r configChange) ExitStatus() int            { return 0 }

type configShow struct {
	settings resolvedConfig
	paths    map[string]string
	theme    map[string]string
	problem  *clistyle.ThemeError
}

func (r configShow) HumanStream() output.Stream { return output.Stdout }
func (r configShow) ExitStatus() int            { return 0 }

// configShowOrder is native config_command.rs show_json: the members of
// "resolved" in the order native writes them (serde_json preserve_order),
// each with the setting it shows. "sources" lists the editable ones in the
// same order under their own keys.
var configShowOrder = []struct{ path, key string }{
	{"preambleMode", "preambleMode"}, {"preambleEvery", "preambleEvery"}, {"pasteEnterDelayMs", "pasteEnterDelayMs"},
	{"defaults.timeout", "timeout"}, {"defaults.pollInterval", "pollInterval"}, {"defaults.captureLines", "captureLines"},
	{"defaults.preambleEvery", "preambleEvery"}, {"defaults.pasteEnterDelayMs", "pasteEnterDelayMs"},
	{"exchange.retentionDays", "exchange.retentionDays"}, {"experimental.channel", "experimental.channel"},
	{"notes.compactionReminder", "notes.compactionReminder"},
	{"workspace.snapshotEnabled", "workspace.snapshotEnabled"}, {"workspace.snapshotIntervalMs", "workspace.snapshotIntervalMs"},
	{"notifications.replyBatchWindowMs", "notifications.replyBatchWindowMs"}, {"notifications.typingQuietMs", "notifications.typingQuietMs"},
	{"ui.paneBadge", "ui.paneBadge"}, {"user.name", "user.name"},
}

// JSON is native Report::Show json: resolved, sources, paths, themeError, in
// that order, every member in native's order and every number in the form of
// its Rust field (an f64 setting always carries a fraction).
func (r configShow) JSON() any {
	text := func(value any) []byte {
		body, err := json.Marshal(value)
		if err != nil {
			return []byte("null")
		}
		return body
	}
	fields := make(map[string]settingField, len(settingFields))
	for _, field := range settingFields {
		fields[field.key] = field
	}
	var resolved, sources orderedConfigObject
	for _, member := range configShowOrder {
		field, setting := fields[member.key], r.settings[member.key]
		resolved.put(member.path, field.jsonValue(setting.value))
		if field.editable && !strings.HasPrefix(member.path, "defaults.") {
			sources.put(member.key, text(setting.source))
		}
	}
	// Native collects the theme into a map in the order it was read; Go
	// keeps it sorted.
	var theme orderedConfigObject
	for _, key := range slices.Sorted(maps.Keys(r.theme)) {
		theme.put(key, text(r.theme[key]))
	}
	resolved.put("theme", theme.bytes())
	sources.put("theme", text(r.themeSource()))
	var paths, document orderedConfigObject
	paths.put("global", text(r.paths["global"]))
	paths.put("local", text(r.paths["local"]))
	problem := []byte("null")
	if r.problem != nil {
		var object orderedConfigObject
		object.put("key", text(r.problem.Key))
		object.put("message", text(r.problem.Message))
		problem = object.bytes()
	}
	document.put("resolved", resolved.bytes())
	document.put("sources", sources.bytes())
	document.put("paths", paths.bytes())
	document.put("themeError", problem)
	return jsontext.Value(document.bytes())
}

// orderedConfigObject is a JSON object written in insertion order; a dotted
// name opens a nested object under its first part.
type orderedConfigObject struct {
	names  []string
	values map[string][]byte
	nested map[string]*orderedConfigObject
}

func (o *orderedConfigObject) put(name string, value []byte) {
	if o.values == nil {
		o.values, o.nested = map[string][]byte{}, map[string]*orderedConfigObject{}
	}
	container, key := splitSettingPath(name)
	if container == "" {
		if _, seen := o.values[key]; !seen && o.nested[key] == nil {
			o.names = append(o.names, key)
		}
		o.values[key] = value
		return
	}
	child := o.nested[container]
	if child == nil {
		child = &orderedConfigObject{}
		o.nested[container] = child
		o.names = append(o.names, container)
	}
	child.put(key, value)
}

func (o *orderedConfigObject) bytes() []byte {
	out := []byte{'{'}
	for index, name := range o.names {
		if index != 0 {
			out = append(out, ',')
		}
		label, _ := json.Marshal(name)
		out = append(append(out, label...), ':')
		if child := o.nested[name]; child != nil {
			out = append(out, child.bytes()...)
		} else {
			out = append(out, o.values[name]...)
		}
	}
	return append(out, '}')
}

func (r configShow) themeSource() string {
	if len(r.theme) == 0 {
		return "default"
	}
	return "global"
}

func (r configShow) Human(w io.Writer) error {
	term := outputTerminal(w)
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnDetail)
	row := func(name, value, source, changes, expected string) {
		table.AddRow(clistyle.Cell{Text: name}, clistyle.Cell{Text: value},
			clistyle.Cell{Text: source, Token: clistyle.TokenDim}, clistyle.Cell{Text: changes},
			clistyle.Cell{Text: expected, Token: clistyle.TokenDim})
	}
	for _, field := range settingFields {
		name, changes := field.key, "global file only"
		switch {
		case field.local:
			changes = "local/global CLI"
		case field.editable:
			changes = "global CLI"
		default:
			name = field.path
		}
		setting := r.settings[field.key]
		text := "unset"
		if setting.value != nil {
			text = fmt.Sprint(setting.value)
		}
		row(name, text, setting.source, changes, field.expected)
	}
	base, ok := r.theme["base"]
	if !ok {
		base = "terminal colors"
	}
	row("theme.base", base, r.themeSource(), "global CLI", configThemeBases)
	for _, key := range slices.Sorted(maps.Keys(r.theme)) {
		if key != "base" {
			row("theme."+key, r.theme[key], "global", "global file only", "#rrggbb or a color name")
		}
	}
	if err := clistyle.WriteList(w, term, []clistyle.ListSection{{
		Title: "settings", Rows: table, Hint: "CLI numeric writes use unsigned decimal integers; config rm removes local overrides only",
	}}); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	userHome, _ := invoke.UserHomeDir()
	return clistyle.WriteDetail(w, term, "PATHS", []clistyle.DetailField{
		{Label: "global", Value: clistyle.HomePath(r.paths["global"], userHome)},
		{Label: "local", Value: clistyle.HomePath(r.paths["local"], userHome)},
	})
}

func (r configShow) HumanDiagnostic(w io.Writer) error {
	if r.problem == nil {
		return nil
	}
	file, _ := w.(*os.File)
	term := clistyle.DiagnosticTerminal(file, nil)
	if r.problem.Key == "theme.base" && r.theme["base"] == "auto" {
		return clistyle.WriteError(w, term, "theme.base auto only works for the board, not in config.json", flavor.Binary+" ops sq theme set auto")
	}
	message := strings.TrimSuffix(r.problem.Message, ".")
	return clistyle.WriteError(w, term, r.problem.Key+" "+message+"; commands use the terminal's colors until it is fixed", "")
}

func runConfig(ctx context.Context, root home.Root, inv invocation) output.Report {
	files, err := configFiles(root)
	if err != nil {
		return configFileFailure(err)
	}
	if len(inv.path) == 1 || inv.path[1] == "show" {
		values, global, err := readSettings(files)
		if err != nil {
			return configFileFailure(err)
		}
		if values["user.name"].source == "default" {
			var login any
			if account, err := user.LookupId(strconv.Itoa(os.Getuid())); err == nil {
				login = account.Username
			}
			values["user.name"] = settingValue{value: login, source: "default"}
		}
		theme, problem := readConfigTheme(global)
		return configShow{settings: values, theme: theme, problem: problem,
			paths: map[string]string{"global": files.Path(config.Global), "local": files.Path(config.Local)}}
	}
	switch inv.path[1] {
	case "set":
		return setConfig(ctx, files, inv.operands[0], inv.operands[1], inv.has("global"))
	case "rm":
		return clearConfig(ctx, files, inv.operands)
	default:
		panic("unhandled config subcommand")
	}
}

func configFailure(err error) *output.Failure {
	failure := &output.Failure{Code: "ERROR", Message: err.Error(), Status: 1}
	if errors.Is(err, config.ErrChanged) {
		failure.Suggestion = "Read the current settings with " + flavor.Binary + " config show before retrying"
	}
	return failure
}

func configFileFailure(err error) *output.Failure {
	failure := configFailure(err)
	var invalid *config.DocumentError
	switch {
	case errors.As(err, &invalid):
		failure.Code = "CONFIG_ERROR"
	case !errors.Is(err, config.ErrChanged):
		failure.Code = "INTERNAL_ERROR"
	}
	return failure
}

func readConfigTheme(global *config.Document) (map[string]string, *clistyle.ThemeError) {
	theme := make(map[string]string)
	raw := global.Get("theme")
	if raw == nil {
		return theme, nil
	}
	var values config.Document
	if err := json.Unmarshal(raw, &values); err != nil {
		return theme, &clistyle.ThemeError{Key: "theme", Message: "must be an object of settings"}
	}
	keys := values.Keys()
	slices.Sort(keys)
	for _, key := range keys {
		var value *string
		if err := json.Unmarshal(values.Get(key), &value); err != nil || value == nil {
			return map[string]string{}, &clistyle.ThemeError{Key: "theme." + key, Message: "must be a string"}
		}
		theme[key] = *value
	}
	if theme["base"] == "auto" {
		return theme, &clistyle.ThemeError{Key: "theme.base", Message: "auto only works for the board, not in config.json"}
	}
	_, err := clistyle.ParseTheme("theme", theme)
	var problem *clistyle.ThemeError
	if err != nil && !errors.As(err, &problem) {
		return theme, &clistyle.ThemeError{Key: "theme", Message: err.Error()}
	}
	return theme, problem
}

func setConfig(ctx context.Context, files config.Files, key, text string, global bool) output.Report {
	scope, destination := config.Global, "global config"
	if !global {
		scope, destination = config.Local, "local config (repo override)"
	}
	if key == "theme.base" {
		if !global {
			return configFailure(fmt.Errorf("%s can only be set in global config with --global.", key))
		}
		if _, err := clistyle.ParseTheme("theme", map[string]string{"base": text}); err != nil || text == "auto" {
			failure := configFailure(fmt.Errorf("Invalid value for theme.base: %s.", text))
			failure.Suggestion = "Valid bases: " + configThemeBases
			return failure
		}
		return applyConfigSetting(ctx, files, scope, key, text, fmt.Sprintf("Set %s=%s in %s", key, text, destination))
	}

	field, err := editableSetting(key)
	if err != nil {
		return configFailure(err)
	}
	if !global && !field.local {
		return configFailure(fmt.Errorf("%s can only be set in global config with --global.", key))
	}
	value, err := field.fromArgument(text)
	if err != nil {
		return configFailure(err)
	}
	path := field.path
	if !global {
		path = "$config." + key
	}
	return applyConfigSetting(ctx, files, scope, path, value, fmt.Sprintf("Set %s=%s in %s", key, text, destination))
}

func applyConfigSetting(ctx context.Context, files config.Files, scope config.Scope, path string, value any, message string) output.Report {
	container, key := splitSettingPath(path)
	err := files.Update(ctx, scope, func(doc *config.Document) error {
		target, err := settingsContainer(doc, files.Path(scope), container)
		if err != nil {
			return err
		}
		if container == "defaults" && doc.Get(container) == nil {
			for _, field := range settingFields {
				if name, item := splitSettingPath(field.path); name == container {
					raw, err := json.Marshal(field.fallback)
					if err != nil {
						return err
					}
					target.Set(item, raw)
				}
			}
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		target.Set(key, raw)
		if container != "" {
			raw, err := json.Marshal(target)
			if err != nil {
				return err
			}
			doc.Set(container, raw)
		}
		return validateConfigEdit(files, scope, doc)
	})
	if err != nil {
		return configFileFailure(err)
	}
	return configChange{message}
}

var errNoLocalOverride = errors.New("workspace has no setting overrides")

func clearConfig(ctx context.Context, files config.Files, args []string) output.Report {
	message := "Cleared all local config overrides"
	if len(args) > 0 {
		key := args[0]
		if key != "mode" {
			field, err := editableSetting(key)
			if err != nil {
				return configFailure(err)
			}
			if !field.local {
				return configFailure(fmt.Errorf("%s is global-only and has no local override to clear.", key))
			}
		}
		message = "Cleared local override for " + key
	}
	err := files.Update(ctx, config.Local, func(doc *config.Document) error {
		const container = "$config"
		if len(args) == 0 {
			doc.Delete(container)
			return validateConfigEdit(files, config.Local, doc)
		}
		if doc.Get(container) == nil {
			return errNoLocalOverride
		}
		target, err := settingsContainer(doc, files.Path(config.Local), container)
		if err != nil {
			return err
		}
		target.Delete(args[0])
		if target.Len() == 0 {
			doc.Delete(container)
		} else {
			raw, err := json.Marshal(target)
			if err != nil {
				return err
			}
			doc.Set(container, raw)
		}
		return validateConfigEdit(files, config.Local, doc)
	})
	if err != nil && !errors.Is(err, errNoLocalOverride) {
		return configFileFailure(err)
	}
	return configChange{message}
}
