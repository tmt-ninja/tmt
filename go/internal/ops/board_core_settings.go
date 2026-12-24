package ops

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The settings of tmt itself (config.json), as Core's settings catalog lists
// them (contracts/extension-api.md, "Settings catalog"). Names, limits and
// texts all come from that document; the board adds none of its own.

type coreChoice struct {
	value any
	label string
}

type coreSetting struct {
	key, title, summary, applies, caution, kind  string
	choices                                      []coreChoice
	singular, plural                             string
	per, minimum, maximum                        float64
	fallback, value                              any
	fallbackLabel, valueLabel, folderLabel       string
	set, changed, editable                       bool
	inactive, problem, reason, command, filePath string
}

type coreSettingGroup struct {
	id, title string
	advanced  bool
	settings  []coreSetting
}

type coreSettingsCatalog struct {
	path   string
	groups []coreSettingGroup
}

func readCoreSettings(core *Core) (*coreSettingsCatalog, *SquadError) {
	document, err := core.JSON("config", "ls")
	if err != nil {
		if err.Code == "USAGE_ERROR" {
			err = newError(err.Code, "This tmt cannot list its settings yet. Run tmt upgrade, or see them with tmt config show.")
		}
		return nil, err
	}
	groups, ok := Path(document, "groups").([]any)
	if !ok {
		return nil, unavailable("tmt config ls returned no settings.")
	}
	catalog := &coreSettingsCatalog{}
	catalog.path, _ = Str(Path(document, "paths", "global"))
	for _, each := range groups {
		text := func(value any, key string) string { found, _ := Str(Path(value, key)); return found }
		flag := func(value any, key string) bool { found, _ := Bool(Path(value, key)); return found }
		number := func(value any, keys ...string) float64 {
			raw, _ := Path(value, keys...).(Number)
			parsed, _ := strconv.ParseFloat(string(raw), 64)
			return parsed
		}
		group := coreSettingGroup{id: text(each, "id"), title: text(each, "title"), advanced: flag(each, "advanced")}
		rows, _ := Path(each, "settings").([]any)
		for _, row := range rows {
			setting := coreSetting{
				key: text(row, "key"), title: text(row, "title"), summary: text(row, "summary"), applies: text(row, "applies"),
				caution: text(row, "caution"), kind: text(row, "kind"), singular: text(Path(row, "unit"), "singular"), plural: text(Path(row, "unit"), "plural"),
				per: number(row, "unit", "per"), minimum: number(row, "minimum"), maximum: number(row, "maximum"),
				fallback: Path(row, "default"), value: Path(row, "value"), fallbackLabel: text(row, "defaultLabel"), valueLabel: text(row, "valueLabel"),
				folderLabel: text(Path(row, "folder"), "valueLabel"), set: flag(row, "set"), changed: flag(row, "changed"), editable: flag(row, "editable"),
				inactive: text(row, "inactive"), problem: text(row, "problem"), reason: text(row, "reason"), command: text(row, "command"), filePath: text(row, "filePath"),
			}
			choices, _ := Path(row, "choices").([]any)
			for _, choice := range choices {
				setting.choices = append(setting.choices, coreChoice{Path(choice, "value"), text(choice, "label")})
			}
			if setting.key != "" {
				group.settings = append(group.settings, setting)
			}
		}
		catalog.groups = append(catalog.groups, group)
	}
	return catalog, nil
}

func (c *coreSettingsCatalog) setting(key string) *coreSetting {
	if c == nil {
		return nil
	}
	for i := range c.groups {
		for j := range c.groups[i].settings {
			if c.groups[i].settings[j].key == key {
				return &c.groups[i].settings[j]
			}
		}
	}
	return nil
}

// argument is a stored value as `tmt config set` reads it.
func coreArgument(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case Number:
		return string(typed)
	case bool:
		return strconv.FormatBool(typed)
	}
	return ""
}

func (s *coreSetting) typed() bool { return s.kind == "number" || s.kind == "text" }

// on reports a switch's state; the first choice is on.
func (s *coreSetting) on() bool {
	return len(s.choices) > 0 && coreArgument(s.value) == coreArgument(s.choices[0].value)
}

// offers are the rows below an open setting: every choice, with the present
// value and the default among them.
func (s *coreSetting) offers() []coreChoice {
	offers := slices.Clone(s.choices)
	add := func(value any, label string) {
		if label != "" && !slices.ContainsFunc(offers, func(c coreChoice) bool { return coreArgument(c.value) == coreArgument(value) }) {
			offers = append([]coreChoice{{value, label}}, offers...)
		}
	}
	add(s.fallback, s.fallbackLabel)
	if s.problem == "" {
		add(s.value, s.valueLabel)
	}
	return offers
}

// fieldText is the present value as a person types it.
func (s *coreSetting) fieldText() string {
	if s.kind == "number" && s.per > 0 {
		if number, err := strconv.ParseFloat(coreArgument(s.value), 64); err == nil {
			return strconv.FormatFloat(number/s.per, 'f', -1, 64)
		}
	}
	return coreArgument(s.value)
}

// amount says a stored number in the unit a person types.
func (s *coreSetting) amount(stored float64) string {
	value := strconv.FormatFloat(stored/s.per, 'f', -1, 64)
	if value == "1" {
		return value + " " + s.singular
	}
	return value + " " + s.plural
}

// limits is the range line of a number, without a limit nobody reaches.
func (s *coreSetting) limits() string {
	if s.maximum >= 1<<31-1 {
		return s.amount(s.minimum) + " or more"
	}
	return strconv.FormatFloat(s.minimum/s.per, 'f', -1, 64) + " to " + s.amount(s.maximum)
}

// parse turns typed text into the stored value, or says what to type.
func (s *coreSetting) parse(text string) (string, string) {
	text = strings.TrimSpace(text)
	if s.kind != "number" {
		if text == "" {
			return "", "Type a name."
		}
		return text, ""
	}
	for _, unit := range []string{s.plural, s.singular} {
		text = strings.TrimSpace(strings.TrimSuffix(text, unit))
	}
	number, err := strconv.ParseFloat(text, 64)
	stored := number * s.per
	switch {
	case err != nil:
		return "", "Type a number, " + s.limits() + "."
	case stored < s.minimum || stored > s.maximum:
		return "", "This is outside the limits. Type " + s.limits() + "."
	case stored != float64(int64(stored)):
		return "", "Type a whole number, " + s.limits() + "."
	}
	return strconv.FormatInt(int64(stored), 10), ""
}

// coreSettings is the open panel. The list stays while a choice list or a
// text field is open below one of its rows.
type coreSettings struct {
	catalog *coreSettingsCatalog
	loading bool
	failure string

	selected string // the focused setting, or advancedRow
	advanced bool   // the Advanced group is unfolded
	open     string // the setting whose choices are listed
	offer    int    // the focused choice; len(offers) is Other…
	field    *tui.Editor
	find     *tui.Editor
	finding  bool

	saving, saved   string
	problem         string // the last refusal, shown where the detail is
	scroll          tui.ScrollState
	rows            []coreRow
	hits            []coreHit
	outer, findArea tui.Rect
	drafts          map[string]string
	fromHelp        bool
}

const advancedRow = "advanced"

type coreRowKind uint8

const (
	coreRowHeading coreRowKind = iota
	coreRowSetting
	coreRowFold
	coreRowOffer
	coreRowOther
	coreRowField
	coreRowGap
)

type coreRow struct {
	kind    coreRowKind
	text    string
	setting *coreSetting
	offer   int
}

// coreHit is a row as drawn. A press in value changes a setting at once.
type coreHit struct {
	area, value tui.Rect
	row         coreRow
}

func (a *boardApp) openCoreSettings() {
	p := &coreSettings{loading: true, fromHelp: a.help != nil}
	if kept := a.coreDrafts; kept != nil {
		p.drafts = kept
	}
	p.selected = a.lastCoreSetting
	a.coreSettings = p
	a.loadCoreSettings()
}

func (a *boardApp) loadCoreSettings() {
	a.submit("", func(core *Core) func(*boardApp) {
		catalog, err := readCoreSettings(core)
		return func(a *boardApp) { a.showCoreSettings(catalog, err) }
	})
}

func (a *boardApp) showCoreSettings(catalog *coreSettingsCatalog, err *SquadError) {
	p := a.coreSettings
	if p == nil {
		return
	}
	p.loading = false
	if err != nil {
		p.failure = singleLine(err.Message)
		return
	}
	p.failure, p.catalog = "", catalog
	if p.selected != advancedRow && catalog.setting(p.selected) == nil {
		p.selected = ""
	}
	for _, group := range catalog.groups {
		for _, setting := range group.settings {
			if p.selected == "" {
				p.selected = setting.key
			}
			// The last place may be inside the folded group.
			p.advanced = p.advanced || group.advanced && setting.key == p.selected
		}
	}
}

func (p *coreSettings) query() string {
	if p.find == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(p.find.String()))
}

func (s *coreSetting) matches(group, query string) bool {
	text := strings.ToLower(strings.Join([]string{group, s.title, s.summary, s.key, s.valueLabel}, " "))
	for _, word := range strings.Fields(query) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

// layout lists the panel's rows. A search shows the matches of every group,
// folded or not.
func (p *coreSettings) layout() []coreRow {
	var rows []coreRow
	if p.catalog == nil {
		return nil
	}
	query := p.query()
	for g := range p.catalog.groups {
		group := &p.catalog.groups[g]
		var shown []*coreSetting
		for i := range group.settings {
			if setting := &group.settings[i]; query == "" || setting.matches(group.title, query) {
				shown = append(shown, setting)
			}
		}
		if len(shown) == 0 {
			continue
		}
		if len(rows) > 0 {
			rows = append(rows, coreRow{kind: coreRowGap})
		}
		if group.advanced && query == "" {
			rows = append(rows, coreRow{kind: coreRowFold, text: group.title + " · " + itoa(len(shown)) + " settings"})
			if !p.advanced {
				continue
			}
		} else {
			rows = append(rows, coreRow{kind: coreRowHeading, text: group.title})
		}
		for _, setting := range shown {
			rows = append(rows, coreRow{kind: coreRowSetting, setting: setting})
			if p.open != setting.key {
				continue
			}
			if p.field != nil {
				rows = append(rows, coreRow{kind: coreRowField, setting: setting})
				continue
			}
			offers := setting.offers()
			for i, offer := range offers {
				rows = append(rows, coreRow{kind: coreRowOffer, text: offer.label, setting: setting, offer: i})
			}
			if setting.typed() {
				rows = append(rows, coreRow{kind: coreRowOther, text: "Other…", setting: setting, offer: len(offers)})
			}
		}
	}
	return rows
}

func (r coreRow) stop() string {
	switch r.kind {
	case coreRowFold:
		return advancedRow
	case coreRowSetting:
		return r.setting.key
	}
	return ""
}

// move steps over the rows that take focus and stops at both ends.
func (p *coreSettings) move(step int) {
	if p.open != "" {
		if setting := p.catalog.setting(p.open); setting != nil {
			last := len(setting.offers()) - 1
			if setting.typed() {
				last++
			}
			p.offer = max(0, min(p.offer+step, last))
		}
		return
	}
	var stops []string
	at := -1
	for _, row := range p.layout() {
		if stop := row.stop(); stop != "" {
			if stop == p.selected {
				at = len(stops)
			}
			stops = append(stops, stop)
		}
	}
	if len(stops) == 0 {
		return
	}
	next := max(0, min(at+step, len(stops)-1))
	if at < 0 {
		next = 0
	}
	if stops[next] != p.selected {
		p.selected, p.problem, p.saved = stops[next], "", ""
	}
}

// settle keeps the focus on a row that is shown.
func (p *coreSettings) settle() {
	first := ""
	for _, row := range p.layout() {
		if stop := row.stop(); stop != "" {
			if stop == p.selected {
				return
			}
			if first == "" {
				first = stop
			}
		}
	}
	p.selected = first
}

func (a *boardApp) closeCoreSettings() {
	if p := a.coreSettings; p != nil {
		p.keepDraft()
		a.coreDrafts, a.lastCoreSetting = p.drafts, p.selected
	}
	a.coreSettings = nil
	if len(a.coreDrafts) > 0 {
		a.say("A typed value is not saved. It waits in TMT settings.")
	}
}

// keepDraft remembers typed text that was not saved.
func (p *coreSettings) keepDraft() {
	setting := p.catalog.setting(p.open)
	if p.field == nil || setting == nil {
		return
	}
	text := p.field.String()
	if text == setting.fieldText() || strings.TrimSpace(text) == "" {
		delete(p.drafts, setting.key)
	} else {
		if p.drafts == nil {
			p.drafts = map[string]string{}
		}
		p.drafts[setting.key] = text
	}
}

// unsavedCoreSetting: a typed value waits, in the panel or after it closed.
func (a *boardApp) unsavedCoreSetting() bool {
	if p := a.coreSettings; p != nil {
		if setting := p.catalog.setting(p.open); p.field != nil && setting != nil && p.field.String() != setting.fieldText() {
			return true
		}
		return len(p.drafts) > 0
	}
	return len(a.coreDrafts) > 0
}

func (p *coreSettings) collapse() {
	p.keepDraft()
	p.open, p.field = "", nil
}

// resets says whether one key may bring the default back. A setting with a
// caution, such as the person's own name, asks for the field instead.
func (s *coreSetting) resets() bool {
	return s.editable && s.caution == "" && (s.changed || s.problem != "")
}

// openField starts typing a value in the row below its setting.
func (p *coreSettings) openField(setting *coreSetting) {
	text := setting.fieldText()
	draft, drafted := p.drafts[setting.key]
	if drafted {
		text = draft
	}
	editor := tui.NewEditor(text)
	if setting.kind == "number" && !drafted {
		// Typing replaces the present number; it does not add digits to it.
		editor.Key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeySelectAll}, Edit: &tui.EditResult{}}, ^uint16(0), coreFieldLimit)
	}
	p.open, p.field, p.problem = setting.key, &editor, ""
}

// choose is Enter, Space or a press on the focused row.
func (a *boardApp) chooseCoreSetting() {
	p := a.coreSettings
	if p.selected == advancedRow {
		p.advanced = !p.advanced
		return
	}
	setting := p.catalog.setting(p.selected)
	if setting == nil {
		return
	}
	if p.saving != "" {
		return
	}
	p.problem, p.saved = "", ""
	switch {
	case !setting.editable:
		if setting.command != "" {
			a.copyJob(setting.command, copyDestination)
		} else {
			a.copyJob(p.catalog.path, copyDestination)
		}
	case setting.kind == "switch" && setting.problem == "":
		target := setting.choices[0]
		if setting.on() {
			target = setting.choices[len(setting.choices)-1]
		}
		a.saveCoreSetting(setting, coreArgument(target.value))
	case setting.kind == "text" && setting.problem == "":
		p.openField(setting)
	default:
		p.open, p.offer = setting.key, 0
		for i, offer := range setting.offers() {
			if coreArgument(offer.value) == coreArgument(setting.value) {
				p.offer = i
			}
		}
		if _, drafted := p.drafts[setting.key]; drafted {
			p.openField(setting)
		}
	}
}

func (a *boardApp) chooseCoreOffer() {
	p := a.coreSettings
	setting := p.catalog.setting(p.open)
	if setting == nil {
		return
	}
	offers := setting.offers()
	if p.offer >= len(offers) {
		p.openField(setting)
		return
	}
	a.saveCoreSetting(setting, coreArgument(offers[p.offer].value))
}

func (a *boardApp) submitCoreField() {
	p := a.coreSettings
	setting := p.catalog.setting(p.open)
	if setting == nil {
		return
	}
	if setting.kind == "text" && strings.TrimSpace(p.field.String()) == "" {
		a.saveCoreSetting(setting, coreArgument(setting.fallback))
		return
	}
	value, problem := setting.parse(p.field.String())
	if problem != "" {
		p.problem = problem
		return
	}
	a.saveCoreSetting(setting, value)
}

// saveCoreSetting writes through `tmt config` in the global file. The default
// is written by removing the key, so that a later default applies too. A
// value changed elsewhere since it was shown is not overwritten.
func (a *boardApp) saveCoreSetting(setting *coreSetting, value string) {
	p := a.coreSettings
	if value == coreArgument(setting.value) && setting.problem == "" {
		delete(p.drafts, setting.key)
		p.open, p.field, p.problem, p.saved = "", nil, "", ""
		return
	}
	key, title, shown, wasProblem := setting.key, setting.title, coreArgument(setting.value), setting.problem
	argv := []string{"config", "set", key, value, "--global"}
	if value == coreArgument(setting.fallback) {
		argv = []string{"config", "rm", key, "--global"}
	}
	p.saving, p.problem, p.saved = key, "", ""
	a.submit("", func(core *Core) func(*boardApp) {
		catalog, err := readCoreSettings(core)
		moved := false
		if err == nil {
			now := catalog.setting(key)
			moved = now == nil || coreArgument(now.value) != shown || now.problem != wasProblem
			if !moved {
				if _, err = core.JSON(argv...); err == nil {
					catalog, err = readCoreSettings(core)
				}
			}
		}
		return func(a *boardApp) {
			// The commands' colors are also those of a board without a theme.
			a.refreshWanted = a.refreshWanted || err == nil && !moved && key == "theme.base"
			p := a.coreSettings
			if p == nil {
				switch {
				case err != nil:
					a.notice = &boardNotice{text: title + " was not saved: " + singleLine(err.Message), failed: true}
				case moved:
					a.notice = &boardNotice{text: title + " was changed elsewhere and was not saved.", failed: true}
				default:
					a.say(title + " saved.")
				}
				return
			}
			p.saving = ""
			if catalog != nil {
				p.catalog = catalog
			}
			switch {
			case err != nil:
				p.problem = "Not saved. " + singleLine(err.Message)
			case moved:
				p.open, p.field = "", nil
				p.problem = "Not saved. It was changed elsewhere; this is the value now."
			default:
				delete(p.drafts, key)
				if p.open == key {
					p.open, p.field = "", nil
				}
				p.saved = key
			}
		}
	})
}

func (a *boardApp) coreSettingsEvent(event tui.Event) {
	p := a.coreSettings
	switch event.Kind {
	case tui.EventPaste:
		p.typeText(pastedLine(event.Paste))
	case tui.EventMouse:
		a.coreSettingsMouse(event.Mouse)
	case tui.EventKey:
		a.coreSettingsKey(event.Key)
	}
}

const (
	coreFieldLimit = 256
	coreEveryRow   = 1 << 16 // a step past any end
)

func (p *coreSettings) typeText(text string) {
	switch {
	case p.saving != "":
	case p.field != nil:
		p.field.Insert(text, coreFieldLimit)
		p.problem = ""
	case p.finding:
		p.find.Insert(text, coreFieldLimit)
		p.settle()
	}
}

func (a *boardApp) coreSettingsKey(key tui.KeyEvent) {
	p := a.coreSettings
	kind := key.Code.Kind
	plain := key.Modifiers&^tui.KeyModShift == 0
	if p.catalog == nil {
		switch {
		case kind == tui.KeyEsc || key.Code == tui.CharKey('q'):
			a.closeCoreSettings()
		case key.Code == tui.CharKey('r') && plain && !p.loading:
			p.loading, p.failure = true, ""
			a.loadCoreSettings()
		}
		return
	}
	if p.field != nil {
		switch {
		case kind == tui.KeyEsc:
			p.collapse()
		case p.saving != "":
		case kind == tui.KeyEnter:
			a.submitCoreField()
		default:
			before := p.field.String()
			p.field.Key(key, ^uint16(0), coreFieldLimit)
			if before != p.field.String() {
				p.problem = ""
			}
		}
		return
	}
	if p.finding && kind != tui.KeyUp && kind != tui.KeyDown && kind != tui.KeyEnter {
		if kind == tui.KeyEsc {
			p.find, p.finding = nil, false
		} else {
			p.find.Key(key, ^uint16(0), coreFieldLimit)
		}
		p.settle()
		return
	}
	switch {
	case kind == tui.KeyEsc && p.open != "":
		p.collapse()
	case kind == tui.KeyEsc && p.find != nil:
		p.find = nil
		p.settle()
	case kind == tui.KeyEsc || key.Code == tui.CharKey('q') && plain:
		a.closeCoreSettings()
	case kind == tui.KeyDown || key.Code == tui.CharKey('j') && plain:
		p.finding = false
		p.move(1)
	case kind == tui.KeyUp || key.Code == tui.CharKey('k') && plain:
		p.finding = false
		p.move(-1)
	case kind == tui.KeyHome:
		p.move(-coreEveryRow)
	case kind == tui.KeyEnd:
		p.move(coreEveryRow)
	case kind == tui.KeyPageDown:
		p.move(8)
	case kind == tui.KeyPageUp:
		p.move(-8)
	case kind == tui.KeyEnter || key.Code == tui.CharKey(' ') && plain:
		if p.finding {
			// The first Enter leaves the search on its result.
			p.finding = false
			return
		}
		if p.open != "" {
			if p.saving == "" {
				a.chooseCoreOffer()
			}
			return
		}
		a.chooseCoreSetting()
	case (kind == tui.KeyDelete || kind == tui.KeyBackspace) && p.open == "" && p.saving == "":
		setting := p.catalog.setting(p.selected)
		if _, drafted := p.drafts[p.selected]; drafted {
			delete(p.drafts, p.selected)
		} else if setting != nil && setting.resets() {
			a.saveCoreSetting(setting, coreArgument(setting.fallback))
		}
	case key.Code == tui.CharKey('/') && plain && p.open == "":
		if p.find == nil {
			editor := tui.NewEditor("")
			p.find = &editor
		}
		p.finding = true
	}
}

func (a *boardApp) coreSettingsMouse(event tui.MouseEvent) {
	p := a.coreSettings
	at := tui.Position{X: event.Column, Y: event.Row}
	if event.Kind == tui.MouseScrollDown || event.Kind == tui.MouseScrollUp {
		step := 1
		if event.Kind == tui.MouseScrollUp {
			step = -1
		}
		p.move(step)
		return
	}
	if !left(event, tui.MouseDown) {
		return
	}
	if !p.outer.IsEmpty() && !p.outer.Contains(at) {
		a.closeCoreSettings()
		return
	}
	if p.catalog == nil {
		return
	}
	if p.findArea.Contains(at) {
		p.collapse()
		if p.find == nil {
			editor := tui.NewEditor("")
			p.find = &editor
		}
		p.finding = true
		return
	}
	for _, hit := range p.hits {
		if !hit.area.Contains(at) {
			continue
		}
		p.finding = false
		switch hit.row.kind {
		case coreRowField:
			p.field.Place(hit.area.Width, 0, int(event.Column-hit.area.X), false)
		case coreRowOffer, coreRowOther:
			if p.saving == "" {
				p.offer = hit.row.offer
				a.chooseCoreOffer()
			}
		default:
			stop := hit.row.stop()
			if stop == "" {
				return
			}
			// A press on another setting's name selects it, to read about it.
			acts := p.selected == stop || stop == advancedRow || hit.value.Contains(at)
			wasOpen := p.open == stop
			p.collapse()
			p.selected = stop
			if acts && !wasOpen {
				a.chooseCoreSetting()
			}
		}
		return
	}
}
