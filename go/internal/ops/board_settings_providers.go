package ops

import (
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// The Settings overlay's read-only Providers section (board/settings.rs).
// Reading providers show joins with the input port; this draws the held
// result. Environment values never cross into the model, only names and
// sources.

const providersGroup = "group:providers"

type settingsProvider struct {
	provider      string
	command       []string
	commandSource string
	env           map[string]string // name → source
}

// providerSection is nil when closed; loading or unavailable otherwise
// carry a status, else providers.
type providerSection struct {
	loading     bool
	unavailable string
	providers   []settingsProvider
}

func providerSource(field any) (string, bool) {
	object, ok := field.(*Object)
	if !ok {
		return "", false
	}
	source, _ := object.Get("source").(string)
	return source, source == "detected" || source == "file"
}

// decodeProviders is Providers::decode: sorted, unique, values dropped.
func decodeProviders(document any) ([]settingsProvider, bool) {
	root, ok := document.(*Object)
	if !ok {
		return nil, false
	}
	rows, ok := root.Get("providers").([]any)
	if !ok {
		return nil, false
	}
	var providers []settingsProvider
	for _, item := range rows {
		row, ok := item.(*Object)
		if !ok {
			return nil, false
		}
		command, _ := row.Get("command").(*Object)
		if command == nil {
			return nil, false
		}
		values, ok := command.Get("value").([]any)
		if !ok {
			return nil, false
		}
		var argv []string
		for _, value := range values {
			text, ok := value.(string)
			if !ok {
				return nil, false
			}
			argv = append(argv, text)
		}
		envs, ok := row.Get("env").(*Object)
		if !ok {
			return nil, false
		}
		env := map[string]string{}
		for _, name := range envs.Keys() {
			source, ok := providerSource(envs.Get(name))
			if !ok {
				return nil, false
			}
			env[name] = source
		}
		name, ok := row.Get("provider").(string)
		source, sourced := providerSource(command)
		if !ok || !sourced {
			return nil, false
		}
		providers = append(providers, settingsProvider{provider: name, command: argv, commandSource: source, env: env})
	}
	sort.SliceStable(providers, func(i, j int) bool { return providers[i].provider < providers[j].provider })
	for index := 1; index < len(providers); index++ {
		if providers[index].provider == providers[index-1].provider {
			return nil, false
		}
	}
	return providers, true
}

func hiddenFormat(r rune) bool {
	switch {
	case r == 0xad, r == 0x34f, r == 0x61c, r == 0x180e, r == 0xfeff:
		return true
	case r >= 0x200b && r <= 0x200f, r >= 0x2028 && r <= 0x202e, r >= 0x2060 && r <= 0x206f, r >= 0xfff9 && r <= 0xfffb:
		return true
	}
	return false
}

// visibleUnits is terminal_send::visible: the line as typed, with every
// control or hidden format character and an edge space as a stand-in.
func visibleUnits(line string) []sendUnit {
	lead := len(line) - len(strings.TrimLeft(line, " "))
	trail := 0
	if strings.Trim(line, " ") != "" {
		trail = len(line) - len(strings.TrimRight(line, " "))
	}
	runes := []rune(line)
	units := make([]sendUnit, 0, len(runes))
	for index, r := range runes {
		switch {
		case r == ' ' && (index < lead || index >= len(runes)-trail):
			units = append(units, sendUnit{"␠", true})
		case r == '\r' || r == '\n':
			units = append(units, sendUnit{"⏎", true})
		case r == '\t':
			units = append(units, sendUnit{"⇥", true})
		case r < 0x20 || r == 0x7f:
			units = append(units, sendUnit{fmt.Sprintf("\\x%02x", r), true})
		case r >= 0x80 && r <= 0x9f || hiddenFormat(r):
			units = append(units, sendUnit{fmt.Sprintf("\\u{%x}", r), true})
		default:
			units = append(units, sendUnit{string(r), false})
		}
	}
	return units
}

// hardWrap cuts units into rows of at most width cells, never inside one.
func hardWrap(units []sendUnit, width int) [][]sendUnit {
	rows := [][]sendUnit{nil}
	used := 0
	for _, unit := range units {
		cells := clistyle.DisplayWidth(unit.text)
		if used+cells > max(width, 1) && used > 0 {
			rows = append(rows, nil)
			used = 0
		}
		rows[len(rows)-1] = append(rows[len(rows)-1], unit)
		used += cells
	}
	return rows
}

func unitsText(units []sendUnit) string {
	text := ""
	for _, unit := range units {
		text += unit.text
	}
	return text
}

func (p settingsProvider) row(width int) map[string]any {
	type entry struct{ value, source string }
	var entries []entry
	for index, line := range hardWrap(visibleUnits(ShellLine(p.command)), width) {
		source := ""
		if index == 0 {
			source = p.commandSource
		}
		entries = append(entries, entry{unitsText(line), source})
	}
	for _, name := range sortedKeys(p.env) {
		for index, line := range noteWrap(singleLine(name)+" · hidden", width) {
			source := ""
			if index == 0 {
				source = p.env[name]
			}
			entries = append(entries, entry{line, source})
		}
	}
	lines := []any{}
	for index, item := range entries {
		name := ""
		if index == 0 {
			name = singleLine(p.provider)
		}
		lines = append(lines, map[string]any{"id": "line:" + strconv.Itoa(index), "name": name, "value": item.value, "source": item.source})
	}
	return map[string]any{"id": "provider:" + p.provider, "disabled": false, "lines": []any{}, "provider_lines": lines, "description": []any{}, "heading": []any{}}
}

// providerRows are the section's heading and provider rows.
func (o *settingsOverlay) providerRows(rowWidth int) []any {
	section := o.providers
	if section == nil {
		return nil
	}
	file := path.Join(path.Dir(o.displayPath), "providers.toml")
	texts := []string{"Providers", "Edit " + singleLine(file)}
	switch {
	case section.loading:
		texts = append(texts, "Reading providers…")
	case section.unavailable != "":
		texts = append(texts, section.unavailable)
	case len(section.providers) == 0:
		texts = append(texts, "No providers reported.")
	}
	var heading []any
	for _, text := range texts {
		for _, line := range noteWrap(text, rowWidth) {
			heading = append(heading, map[string]any{"text": line})
		}
	}
	rows := []any{map[string]any{"id": providersGroup, "disabled": true, "lines": []any{}, "provider_lines": []any{}, "description": []any{}, "heading": heading}}
	if !section.loading && section.unavailable == "" {
		for _, provider := range section.providers {
			rows = append(rows, provider.row(max(rowWidth-21, 0)))
		}
	}
	return rows
}
