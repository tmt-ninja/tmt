package cli

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// The settings catalog is the one place that says what a setting is called,
// what it does and which values a person is offered. The board and the browser
// draw `config ls --json` and keep no list of their own. settingFields stays
// the owner of paths, defaults and limits.

const themeBaseKey = "theme.base"

type settingChoice struct {
	value any
	label string
}

// settingUnit is what a person types: `per` stored units each.
type settingUnit struct {
	singular, plural string
	per              float64
}

var (
	unitSeconds      = settingUnit{"second", "seconds", 1000}
	unitPlainSeconds = settingUnit{"second", "seconds", 1}
	unitMilliseconds = settingUnit{"millisecond", "milliseconds", 1}
	unitDays         = settingUnit{"day", "days", 1}
	unitMessages     = settingUnit{"message", "messages", 1}
	unitLines        = settingUnit{"line", "lines", 1}
)

// settingText is a setting's words. Choices are all allowed values of a
// switch or a choice, and suggestions for a number.
type settingText struct {
	key, title, summary string
	// applies says when a change takes effect; caution what it cannot undo.
	applies, caution string
	kind             string
	choices          []settingChoice
	unit             settingUnit
	// closed says why no screen may change the setting.
	closed string
	// needs is a switch without which the setting does nothing.
	needs string
}

type settingGroup struct {
	id, title string
	advanced  bool
	settings  []settingText
}

const (
	kindSwitch = "switch"
	kindChoice = "choice"
	kindNumber = "number"
	kindText   = "text"

	fileOnly = "It can only be changed in the settings file."
)

func onOff(on, off any) []settingChoice {
	return []settingChoice{{on, "On"}, {off, "Off"}}
}

func numbers(pairs ...any) []settingChoice {
	var choices []settingChoice
	for i := 0; i < len(pairs); i += 2 {
		choices = append(choices, settingChoice{uint64(pairs[i].(int)), pairs[i+1].(string)})
	}
	return choices
}

var settingGroups = []settingGroup{
	{id: "names", title: "Names and colors", settings: []settingText{
		{key: "user.name", title: "Your name", kind: kindText,
			summary: "Agents see your messages under this name.",
			applies: "From your next message.",
			caution: "A new name starts a new identity. Your old one keeps its history."},
		{key: "ui.paneBadge", title: "Agent names on panes", kind: kindSwitch, choices: onOff("on", "off"),
			summary: "Show each agent's name and state on its pane border.",
			applies: "On each pane when its agent next starts, ends or reports."},
		{key: themeBaseKey, title: "Command colors", kind: kindChoice,
			choices: []settingChoice{{"terminal", "Your terminal's colors"}, {"tmt", "TMT dark"}, {"tmt-light", "TMT light"}, {"mono", "No colors"}},
			summary: "Colors of tmt commands in the terminal, and of a board without its own theme.",
			applies: "From the next command."},
	}},
	{id: "messages", title: "Messages", settings: []settingText{
		{key: "notifications.replyBatchWindowMs", title: "Collect replies", kind: kindNumber, unit: unitSeconds,
			choices: numbers(0, "Off", 2000, "2 seconds", 5000, "5 seconds", 10000, "10 seconds", 30000, "30 seconds", 60000, "1 minute"),
			summary: "Wait this long after a reply, then tell the agent about all new replies at once.",
			applies: "For the next reply."},
		{key: "notifications.typingQuietMs", title: "Wait while you type", kind: kindNumber, unit: unitSeconds,
			choices: numbers(0, "Off", 1000, "1 second", 2000, "2 seconds", 5000, "5 seconds", 10000, "10 seconds"),
			summary: "Type nothing into a pane until your own typing there has paused for this long.",
			applies: "For the next message."},
		{key: "exchange.retentionDays", title: "Keep messages", kind: kindNumber, unit: unitDays,
			choices: numbers(7, "7 days", 30, "30 days", 90, "90 days", 180, "180 days", 365, "1 year"),
			summary: "How long you can read a message and its reply.",
			applies: "For new messages. Stored messages keep their date."},
	}},
	{id: "agents", title: "Agents", settings: []settingText{
		{key: "preambleMode", title: "Send agent instructions", kind: kindSwitch, choices: onOff("always", "disabled"),
			summary: "Put the instructions you saved for an agent (its preamble) in front of messages to it.",
			applies: "From the next message."},
		{key: "preambleEvery", title: "Repeat the instructions", kind: kindNumber, unit: unitMessages, needs: "preambleMode",
			choices: numbers(1, "With every message", 3, "Every 3 messages", 5, "Every 5 messages", 10, "Every 10 messages", 0, "Never"),
			summary: "How often the same agent gets its instructions again.",
			applies: "From the next message."},
		{key: "notes.compactionReminder", title: "Remind agents of their notes", kind: kindSwitch, choices: onOff(true, false),
			summary: "When an agent's context was compacted, tell it to read its notes again.",
			applies: "From the next compaction."},
	}},
	{id: "workspace", title: "Workspace and background", settings: []settingText{
		{key: "workspace.snapshotEnabled", title: "Save the workspace", kind: kindSwitch, choices: onOff(true, false),
			summary: "Keep a record of your windows and agents, so that you can restore them.",
			applies: "At once. Saved workspaces stay."},
		{key: "workspace.snapshotIntervalMs", title: "Time between saves", kind: kindNumber, unit: unitSeconds, needs: "workspace.snapshotEnabled",
			choices: numbers(0, "Save every time", 30000, "30 seconds", 60000, "1 minute", 300000, "5 minutes", 900000, "15 minutes"),
			summary: "Commands save the workspace again only after this long.",
			applies: "From the next command."},
		{key: "service.mode", title: "Background clock", kind: kindChoice,
			choices: []settingChoice{{tick.ServiceAuto, "Starts by itself"}, {tick.ServiceManual, "Only when you start it"}},
			summary: "The clock runs timers and delivers collected messages while no board is open.",
			applies: "The next time work needs the clock. A running clock goes on."},
	}},
	{id: "advanced", title: "Advanced", advanced: true, settings: []settingText{
		{key: "pasteEnterDelayMs", title: "Pause before Enter", kind: kindNumber, unit: unitMilliseconds,
			choices: numbers(0, "None", 250, "250 milliseconds", 500, "500 milliseconds", 1000, "1 second", 2000, "2 seconds"),
			summary: "The pause between a message and Enter in a pane. Raise it if messages stay unsent.",
			applies: "From the next message."},
		{key: "experimental.channel", title: "Message channel for Claude", kind: kindSwitch, choices: onOff(true, false),
			summary: "Experimental. Lets you start Claude with --channel, which takes messages without typing.",
			applies: "The next time an agent starts.",
			closed:  "It changes how agents start, so it is set in the terminal."},
		{key: headlessSetting, title: "Agents without a terminal", kind: kindSwitch, choices: onOff(true, false),
			summary: "Experimental. Lets you start Codex with --host headless and talk to it on the board.",
			applies: "The next time an agent starts.",
			closed:  "It changes how agents start, so it is set in the terminal."},
		{key: "timeout", title: "Wait for a reply", kind: kindNumber, unit: unitPlainSeconds,
			summary: "How long tmt talk waits before it returns. The reply still arrives later.",
			applies: "From the next command.", closed: fileOnly},
		{key: "pollInterval", title: "Look for a reply", kind: kindNumber, unit: unitPlainSeconds,
			summary: "How often tmt talk looks for the reply while it waits.",
			applies: "From the next command.", closed: fileOnly},
		{key: "captureLines", title: "Lines read from a pane", kind: kindNumber, unit: unitLines,
			summary: "How many lines tmt check reads.",
			applies: "From the next command.", closed: fileOnly},
	}},
}

// label is a value in words: the choice's own, else the number with its unit.
func (s settingText) label(value any) string {
	number, numeric := settingNumber(value)
	for _, choice := range s.choices {
		if other, ok := settingNumber(choice.value); choice.value == value || numeric && ok && other == number {
			return choice.label
		}
	}
	if !numeric {
		if value == nil {
			return "Not set"
		}
		return fmt.Sprint(value)
	}
	unit := s.unit
	if unit == unitSeconds && number >= 60_000 && math.Mod(number, 60_000) == 0 {
		unit = settingUnit{"minute", "minutes", 60_000}
	}
	amount := strconv.FormatFloat(number/unit.per, 'f', -1, 64)
	switch {
	case unit == unitMessages:
		return "Every " + amount + " messages"
	case amount == "1":
		return "1 " + unit.singular
	}
	return amount + " " + unit.plural
}

func settingNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case uint64:
		return float64(number), true
	}
	return 0, false
}

// settingLimits asks the setting's own check for the edges of its range, so
// that no limit is written twice.
func settingLimits(field settingField) (minimum, maximum any) {
	ok := func(value float64) bool { _, valid := field.check(value); return valid }
	low := uint64(0)
	if !ok(0) {
		low = 1
	}
	high := uint64(1) << 53
	for left := low; left < high; {
		if middle := left + (high-left+1)/2; ok(float64(middle)) {
			left = middle
		} else {
			high = middle - 1
		}
		if left == high {
			break
		}
	}
	return low, high
}

// catalogValue is one setting as the files have it now.
type catalogValue struct {
	// value holds in every folder; folder is this folder's own value.
	value, folder any
	hasFolder     bool
	set           bool
	problem       string
}

type configCatalog struct {
	groups []catalogGroup
	paths  map[string]string
}

type catalogGroup struct {
	settingGroup
	rows []catalogRow
}

type catalogRow struct {
	settingText
	catalogValue
	path               string
	fallback           any
	minimum, maximum   any
	inactive, expected string
}

func (r catalogRow) changed() bool {
	return r.problem != "" || r.label(r.value) != r.label(r.fallback)
}

// command turns a switch over. For any other setting it sets the present
// value again, and the value is the word to change.
func (r catalogRow) command() string {
	if r.closed == fileOnly {
		return ""
	}
	value := r.value
	if value == nil || r.problem != "" {
		value = r.fallback
	}
	if r.kind == kindSwitch {
		for _, choice := range r.choices {
			if r.label(choice.value) != r.label(value) {
				value = choice.value
				break
			}
		}
	}
	text := strings.Trim(string(plainJSON(value)), `"`)
	if _, err := strconv.ParseFloat(text, 64); err != nil && strings.ContainsAny(text, " '\"$`\\*?[]{}()<>|&;!#~") {
		text = "'" + strings.ReplaceAll(fmt.Sprint(value), "'", `'\''`) + "'"
	}
	return flavor.Binary + " config set " + r.key + " " + text + " --global"
}

func readConfigCatalog(files config.Files) (configCatalog, error) {
	global, err := files.Read(config.Global)
	if err != nil {
		return configCatalog{}, err
	}
	// A folder's file that cannot be read hides only the folder's values.
	local, _ := files.Read(config.Local)
	fields := make(map[string]settingField, len(settingFields))
	for _, field := range settingFields {
		fields[field.key] = field
	}
	catalog := configCatalog{paths: map[string]string{"global": files.Path(config.Global), "local": files.Path(config.Local)}}
	rows := map[string]*catalogRow{}
	for _, group := range settingGroups {
		listed := catalogGroup{settingGroup: group, rows: make([]catalogRow, len(group.settings))}
		for i, text := range group.settings {
			row := &listed.rows[i]
			row.settingText = text
			rows[text.key] = row
			if text.key == themeBaseKey {
				row.path, row.fallback, row.expected = themeBaseKey, "terminal", configThemeBases
				row.catalogValue = readThemeBase(global)
				continue
			}
			field := fields[text.key]
			row.path, row.fallback, row.expected = field.path, field.fallback, field.expected
			if text.key == "user.name" {
				row.fallback = loginName()
			}
			if text.kind == kindNumber {
				row.minimum, row.maximum = settingLimits(field)
			}
			row.catalogValue = readCatalogValue(global, local, files, field, row.fallback)
			if on := rows[text.needs]; on != nil && on.label(on.value) == "Off" {
				row.inactive = "Has no effect while “" + on.title + "” is off."
			}
		}
		catalog.groups = append(catalog.groups, listed)
	}
	return catalog, nil
}

func readCatalogValue(global, local *config.Document, files config.Files, field settingField, fallback any) catalogValue {
	one := []settingField{field}
	var read catalogValue
	shared, err := projectSettingFields(global, nil, files, one)
	if err != nil {
		read.value, read.set, read.problem = fallback, true, err.Error()
	} else {
		read.value, read.set = shared[field.key].value, shared[field.key].source != "default"
		if !read.set {
			read.value = fallback
		}
	}
	if !field.local || local == nil {
		return read
	}
	if own, err := projectSettingFields(nil, local, files, one); err == nil && own[field.key].source == "local" {
		read.folder, read.hasFolder = own[field.key].value, true
	}
	return read
}

func readThemeBase(global *config.Document) catalogValue {
	theme, _, problem := readConfigTheme(global)
	base, set := theme["base"]
	read := catalogValue{value: "terminal", set: set}
	switch {
	case problem != nil && (problem.Key == "theme" || problem.Key == themeBaseKey):
		read.set, read.problem = true, "The settings file has an invalid "+problem.Key+": "+problem.Message
	case set:
		read.value = base
	}
	return read
}

func loginName() any {
	if account, err := user.LookupId(strconv.Itoa(os.Getuid())); err == nil {
		return account.Username
	}
	return nil
}

func (configCatalog) HumanStream() output.Stream { return output.Stdout }
func (configCatalog) ExitStatus() int            { return 0 }

// JSON is contracts/extension-api.md "Settings catalog".
func (c configCatalog) JSON() any {
	raw := func(value any) jsontext.Value { return jsontext.Value(plainJSON(value)) }
	var groups []json.RawMessage
	for _, group := range c.groups {
		var settings []json.RawMessage
		for _, row := range group.rows {
			var out orderedDocument
			out.put("key", row.key).put("title", row.title).put("summary", row.summary).put("applies", row.applies)
			if row.caution != "" {
				out.put("caution", row.caution)
			}
			out.put("kind", row.kind)
			if len(row.choices) > 0 {
				var choices []json.RawMessage
				for _, choice := range row.choices {
					var one orderedDocument
					one.put("value", raw(choice.value)).put("label", choice.label)
					choices = append(choices, one.bytes())
				}
				out.put("choices", choices)
			}
			if row.kind == kindNumber {
				var unit orderedDocument
				unit.put("singular", row.unit.singular).put("plural", row.unit.plural).put("per", raw(row.unit.per))
				out.put("unit", &unit).put("minimum", raw(row.minimum)).put("maximum", raw(row.maximum))
			}
			out.put("default", raw(row.fallback)).put("defaultLabel", row.label(row.fallback))
			out.put("value", raw(row.value)).put("valueLabel", row.label(row.value))
			out.put("set", row.set).put("changed", row.changed())
			if row.hasFolder {
				var folder orderedDocument
				folder.put("value", raw(row.folder)).put("valueLabel", row.label(row.folder))
				out.put("folder", &folder)
			}
			if row.inactive != "" {
				out.put("inactive", row.inactive)
			}
			if row.problem != "" {
				out.put("problem", row.problem)
			}
			out.put("editable", row.closed == "")
			if row.closed != "" {
				out.put("reason", row.closed)
			}
			if command := row.command(); command != "" {
				out.put("command", command)
			} else {
				out.put("filePath", row.path)
			}
			settings = append(settings, out.bytes())
		}
		var out orderedDocument
		out.put("id", group.id).put("title", group.title).put("advanced", group.advanced).put("settings", settings)
		groups = append(groups, out.bytes())
	}
	var paths, document orderedDocument
	paths.put("global", c.paths["global"]).put("local", c.paths["local"])
	document.put("version", 1).put("paths", &paths).put("groups", groups)
	return document.value()
}

func (c configCatalog) Human(w io.Writer) error {
	var sections []clistyle.ListSection
	for _, group := range c.groups {
		table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnDetail)
		for _, row := range group.rows {
			value, detail := row.label(row.value), row.key
			switch {
			case row.problem != "":
				value, detail = "Invalid", row.problem
			case row.hasFolder:
				value = row.label(row.folder)
				detail += " · this folder's own value; elsewhere " + row.label(row.value)
			case row.changed():
				detail += " · default " + row.label(row.fallback)
			}
			table.AddRow(clistyle.Cell{Text: row.title}, clistyle.Cell{Text: value}, clistyle.Cell{Text: detail, Token: clistyle.TokenDim})
		}
		sections = append(sections, clistyle.ListSection{Title: group.title, Rows: table})
	}
	sections[len(sections)-1].Hint = "change one with " + flavor.Binary + " config set KEY VALUE --global; go back to its default with " + flavor.Binary + " config rm KEY --global"
	return clistyle.WriteList(w, outputTerminal(w), sections)
}

var errSettingNotSet = errors.New("the setting has no value of its own")

// resetGlobalSetting removes one key from the global file. It validates only
// what it touches: another invalid key must not block this repair.
func resetGlobalSetting(ctx context.Context, files config.Files, key string) output.Report {
	path := themeBaseKey
	if key != themeBaseKey {
		field, err := editableSetting(key)
		if err != nil {
			return configFailure(err)
		}
		path = field.path
	}
	container, name := splitSettingPath(path)
	var wrong json.RawMessage
	err := files.Update(ctx, config.Global, func(doc *config.Document) error {
		wrong = nil
		target, err := settingsContainer(doc, files.Path(config.Global), container)
		if err != nil {
			// A container that is no object holds no setting to keep. The
			// answer shows it, so nothing goes unseen.
			wrong = slices.Clone(doc.Get(container))
			doc.Delete(container)
			return nil
		}
		if target.Get(name) == nil {
			return errSettingNotSet
		}
		target.Delete(name)
		switch {
		case container == "":
		case target.Len() == 0:
			doc.Delete(container)
		default:
			raw, err := output.Marshal(target)
			if err != nil {
				return err
			}
			doc.Set(container, raw)
		}
		return nil
	})
	switch {
	case errors.Is(err, errSettingNotSet):
		return configChange{key + " already has its default"}
	case err != nil:
		return configFileFailure(err)
	}
	done := configChange{"Set " + key + " back to its default in global config"}
	if wrong != nil {
		return configRepair{done, container, wrong}
	}
	return done
}

// configRepair is a reset that removed the whole wrong value of a group.
type configRepair struct {
	configChange
	group string
	wrong json.RawMessage
}

func (r configRepair) Human(w io.Writer) error {
	return success(w, r.message+". Removed the whole wrong value of "+r.group+": "+plainJSON(r.wrong))
}

func (r configRepair) JSON() any {
	return map[string]any{"ok": true, "removed": map[string]any{r.group: r.wrong}}
}
