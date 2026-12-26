package ops

import (
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Config is ops.toml beside Core's global config (config.rs). It is read
// whole and validated where config.rs validates it; settings are read
// lazily from the document.
type Config struct {
	path     string
	original []byte
	document *TOMLTable
	// globalTheme is `config show`'s resolved theme; themeError why it is unused.
	globalTheme [][2]string
	themeError  string
	// headless: members can run without a terminal here (experimental.headless).
	headless bool
}

const (
	configFileLimit = 1024 * 1024
	maxSections     = 16
)

func invalidConfig(message string) *SquadError { return newError("SQUAD_CONFIG_INVALID", message) }

// configPath is paths::config: ops.toml in the directory of Core's global config.
func configPath(shown any) (string, *SquadError) {
	global, ok := Str(Path(shown, "paths", "global"))
	if ok {
		if directory := filepath.Dir(global); filepath.IsAbs(global) && filepath.IsAbs(directory) && global != directory {
			return filepath.Join(directory, "ops.toml"), nil
		}
	}
	return "", newError("SQUAD_CORE_INVALID", "Core reported no absolute global config directory.")
}

// LoadConfig reads ops.toml at the path Core reports and takes the global theme.
func LoadConfig(core *Core) (*Config, *SquadError) {
	shown, err := core.ConfigShow()
	if err != nil {
		return nil, err
	}
	return configFrom(shown)
}

// configFrom reads ops.toml beside Core's reported global config and takes
// its resolved theme.
func configFrom(shown any) (*Config, *SquadError) {
	path, err := configPath(shown)
	if err != nil {
		return nil, err
	}
	config, err := ReadConfig(path)
	if err != nil {
		return nil, err
	}
	config.applyGlobalTheme(shown)
	config.headless = Path(shown, "resolved", "experimental", "headless") == true
	return config, nil
}

// applyGlobalTheme takes `config show`'s resolved CLI theme and its error.
func (c *Config) applyGlobalTheme(shown any) {
	c.globalTheme, c.themeError = nil, ""
	if theme, ok := Path(shown, "resolved", "theme").(*Object); ok {
		for _, key := range theme.Keys() {
			if value, ok := Str(theme.Get(key)); ok {
				c.globalTheme = append(c.globalTheme, [2]string{key, value})
			}
		}
	}
	if problem, ok := Path(shown, "themeError").(*Object); ok {
		key, ok := Str(problem.Get("key"))
		if !ok {
			key = "theme"
		}
		message, _ := Str(problem.Get("message"))
		c.themeError = key + " " + strings.TrimRight(message, ".")
	}
}

// rustIOError renders an I/O error as Rust's io::Error Display (sys owns the errno text).
func rustIOError(err error) string { return sys.IOErrorText(err) }

func readBounded(path string) ([]byte, bool, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, configFileLimit+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > configFileLimit {
		return nil, false, errors.New("larger than 1 MiB")
	}
	return data, true, nil
}

// ReadConfig reads and validates one ops.toml; a missing file is empty.
func ReadConfig(path string) (*Config, *SquadError) {
	data, _, err := readBounded(path)
	if err != nil {
		return nil, invalidConfig("Could not read " + path + ": " + rustIOError(err))
	}
	if !utf8.Valid(data) {
		return nil, invalidConfig(path + " is not UTF-8.")
	}
	document, err := ParseTOML(string(data))
	if err != nil {
		// toml_edit's error text is not reproduced; the path and cause are.
		return nil, invalidConfig(path + ": " + err.Error())
	}
	config := &Config{path: path, original: data, document: document}
	if _, problem := config.Me(); problem != nil {
		return nil, problem
	}
	if _, problem := config.MeID(); problem != nil {
		return nil, problem
	}
	if problem := config.validateViews(); problem != nil {
		return nil, problem
	}
	if _, problem := config.Tabs(); problem != nil {
		return nil, problem
	}
	if _, problem := config.Links(); problem != nil {
		return nil, problem
	}
	if _, problem := config.AllowanceBudgets(); problem != nil {
		return nil, problem
	}
	return config, nil
}

// Path is the config file's path.
func (c *Config) Path() string { return c.path }

// Me is the top-level `me`.
func (c *Config) Me() (string, *SquadError) {
	item := c.document.Get("me")
	if item == nil {
		return "", nil
	}
	if name, ok := item.(string); ok && strings.TrimSpace(name) != "" {
		return name, nil
	}
	return "", invalidConfig("`me` must be a non-empty identity name.")
}

// MeID is the top-level `me_id`.
func (c *Config) MeID() (string, *SquadError) {
	item := c.document.Get("me_id")
	if item == nil {
		return "", nil
	}
	if id, ok := item.(string); ok && uuidLike(id) {
		return id, nil
	}
	return "", invalidConfig("`me_id` must be the UUID of a saved identity.")
}

// uuidLike is the shape Core gives identity UUIDs.
func uuidLike(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, b := range []byte(value) {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if b != '-' {
				return false
			}
		} else if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
			return false
		}
	}
	return true
}

func (c *Config) squadTable(squad string) (*TOMLTable, *SquadError) {
	section := c.document.Get("squad")
	if section == nil {
		return nil, nil
	}
	table, ok := TableLike(section)
	if !ok {
		return nil, invalidConfig("`squad` must be a table of squads.")
	}
	entry := table.Get(squad)
	if entry == nil {
		return nil, nil
	}
	own, ok := TableLike(entry)
	if !ok {
		return nil, invalidConfig("`squad." + squad + "` must be a table.")
	}
	return own, nil
}

var viewNames = []string{"members", "team", "focus", "notes", "detail", "wide"}

func (c *Config) viewSetting(squad string, scoped bool) (string, *SquadError) {
	item, place := c.document.Get("board"), "board"
	if scoped {
		own, err := c.squadTable(squad)
		if err != nil {
			return "", err
		}
		item, place = own.Get("board"), "squad."+squad+".board"
	}
	if item == nil {
		return "", nil
	}
	table, ok := TableLike(item)
	if !ok {
		return "", invalidConfig("`" + place + "` must be a table.")
	}
	view := table.Get("view")
	if view == nil {
		return "", nil
	}
	if name, ok := view.(string); ok && containsString(viewNames, name) {
		return name, nil
	}
	return "", invalidConfig("`" + place + ".view` must be members, team, focus, notes, detail or wide.")
}

func (c *Config) validateViews() *SquadError {
	if _, err := c.viewSetting("", false); err != nil {
		return err
	}
	if table, ok := TableLike(c.document.Get("squad")); ok {
		for _, name := range table.Keys() {
			if _, err := c.viewSetting(name, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// Layout is a squad's preset.
type Layout string

const (
	LayoutCrew    Layout = "crew"
	LayoutPrQueue Layout = "pr-queue"
	LayoutMinimal Layout = "minimal"
	LayoutTeam    Layout = "team"
)

// States is the layout's ordered state vocabulary.
func (l Layout) States() []string {
	switch l {
	case LayoutCrew, LayoutTeam:
		return []string{"working", "idle", "blocked", "review", "testing", "hold"}
	case LayoutPrQueue:
		return []string{"preparing", "ready", "sent", "merged"}
	}
	return nil
}

// PendingFirst: crew and team sort rows owing the user a decision first.
func (l Layout) PendingFirst() bool { return l == LayoutCrew || l == LayoutTeam }

func (l Layout) stateColors() [][2]string {
	switch l {
	case LayoutCrew, LayoutTeam:
		return [][2]string{{"working", "working"}, {"idle", "dim"}, {"blocked", "blocked"}, {"review", "review"}, {"testing", "accent"}, {"hold", "dim"}}
	case LayoutPrQueue:
		return [][2]string{{"preparing", "dim"}, {"ready", "working"}, {"sent", "review"}, {"merged", "dim"}}
	}
	return nil
}

// layoutSetting resolves the explicit preset or the compatible default.
func (c *Config) layoutSetting(squad string) (Layout, string, *SquadError) {
	table, err := c.squadTable(squad)
	if err != nil {
		return "", "", err
	}
	if item := table.Get("layout"); item != nil {
		name, _ := item.(string)
		switch Layout(name) {
		case LayoutCrew, LayoutPrQueue, LayoutMinimal, LayoutTeam:
			return Layout(name), "squad." + squad + ".layout", nil
		}
		return "", "", invalidConfig("`squad." + squad + ".layout` must be crew, pr-queue, minimal or team.")
	}
	if board, ok := TableLike(table.Get("board")); ok {
		for _, key := range []string{"direction", "panes", "sizes"} {
			if board.Get(key) != nil {
				return LayoutCrew, "simple-board compatibility default", nil
			}
		}
	}
	return LayoutTeam, "preset:team", nil
}

// Layout is the squad's layout.
func (c *Config) Layout(squad string) (Layout, *SquadError) {
	layout, _, err := c.layoutSetting(squad)
	return layout, err
}

const teamPreset = `
[team.board]
token_rate = { enabled = true }
[team.rows]
columns = [
    { name = "member", width = "22%", min = 12, max = 24 },
    { name = "state", width = "14%", min = 9, max = 10 },
    { name = "task", grow = 1, min = 20 },
    { name = "pr", width = "24%", min = 12, max = 28, priority = 6 },
    { name = "model", from = "session.model", max = 8, priority = 2 },
    { name = "tok_1", from = "usage.w1", format = "tokens", width = 7, min = 5, align = "right", priority = 1 },
    { name = "tok_2", from = "usage.w2", format = "tokens", width = 7, min = 5, align = "right", priority = 8 },
    { name = "tok_3", from = "usage.w3", format = "tokens", width = 7, min = 5, align = "right", priority = 9 },
]
lines = [["member", "state", "task", "pr", "model", "tok_1", "tok_2", "tok_3"], ["", "", { field = "pending", span = 6, token = "waiting" }]]
[team.fields.pr]
preset = "github-pr"
every = "60s"
[team.reminders]
enabled = true
stale_after = "30m"
`

const crewPreset = `
[crew.rows]
columns = [
    { name = "member", width = 14 },
    { name = "state", width = 10 },
    { name = "task", grow = 1, min = 20 },
    { name = "pr_link", title = "PR", width = 12, priority = 6 },
    { name = "model", from = "session.model", max = 8, priority = 2 },
    { name = "tok_1", from = "usage.w1", format = "tokens", width = 7, min = 5, align = "right", priority = 1 },
    { name = "tok_2", from = "usage.w2", format = "tokens", width = 7, min = 5, align = "right", priority = 8 },
    { name = "tok_3", from = "usage.w3", format = "tokens", width = 7, min = 5, align = "right", priority = 9 },
]
lines = [["member", "state", "task", "pr_link", "model", "tok_1", "tok_2", "tok_3"]]
`

func presetTable(text, name string) *TOMLTable {
	document, err := ParseTOML(text)
	if err != nil {
		panic("the " + name + " preset is valid TOML: " + err.Error())
	}
	table, _ := TableLike(document.Get(name))
	return table
}

// presetSettings merges team and crew defaults under the squad's own
// settings: whole row grids are replaced, fields and reminders merge by key.
func (c *Config) presetSettings(squad string) (*TOMLTable, *SquadError) {
	own, err := c.squadTable(squad)
	if err != nil {
		return nil, err
	}
	layout, err := c.Layout(squad)
	if err != nil {
		return nil, err
	}
	var preset *TOMLTable
	switch layout {
	case LayoutTeam:
		preset = presetTable(teamPreset, "team")
	case LayoutCrew:
		preset = presetTable(crewPreset, "crew")
	}
	if preset == nil {
		if own == nil {
			return nil, nil
		}
		return own.Clone(), nil
	}
	settings := preset.Clone()
	settings.Remove("board")
	if own != nil {
		if own.Get("rows") != nil || own.Get("columns") != nil {
			settings.Remove("rows")
		}
		for _, key := range own.Keys() {
			item := own.Get(key)
			if overrides, ok := TableLike(item); ok && (key == "fields" || key == "reminders") {
				defaults, ok := settings.Get(key).(*TOMLTable)
				if !ok || defaults.Inline {
					settings.Insert(key, cloneTOML(item))
					continue
				}
				for _, name := range overrides.Keys() {
					defaults.Insert(name, cloneTOML(overrides.Get(name)))
				}
				continue
			}
			settings.Insert(key, cloneTOML(item))
		}
	}
	return settings, nil
}

// parseU64 is Rust's u64 FromStr: digits with an optional leading +.
func parseU64(text string) (uint64, bool) {
	text = strings.TrimPrefix(text, "+")
	if text == "" || strings.HasPrefix(text, "+") || strings.HasPrefix(text, "-") {
		return 0, false
	}
	n, err := strconv.ParseUint(text, 10, 64)
	return n, err == nil
}

// configDuration converts whole s/m/h durations (config.rs duration).
func configDuration(text string, units string) (time.Duration, bool) {
	for _, unit := range []struct {
		suffix     byte
		multiplier uint64
	}{{'s', 1}, {'m', 60}, {'h', 3600}} {
		if !strings.ContainsRune(units, rune(unit.suffix)) || !strings.HasSuffix(text, string(unit.suffix)) {
			continue
		}
		n, ok := parseU64(text[:len(text)-1])
		if !ok {
			return 0, false
		}
		seconds := n * unit.multiplier
		if unit.multiplier != 0 && seconds/unit.multiplier != n {
			seconds = math.MaxUint64
		}
		if seconds > math.MaxInt64/uint64(time.Second) {
			seconds = math.MaxInt64 / uint64(time.Second)
		}
		return time.Duration(seconds) * time.Second, true
	}
	return 0, false
}

// Reminders is a squad's observation policy.
type Reminders struct {
	Enabled    bool
	StaleAfter time.Duration
}

// Reminders reads [squad.<name>.reminders], off except team.
func (c *Config) Reminders(squad string) (Reminders, *SquadError) {
	place := "squad." + squad + ".reminders"
	reminders := Reminders{StaleAfter: 30 * time.Minute}
	settings, err := c.presetSettings(squad)
	if err != nil {
		return Reminders{}, err
	}
	item := settings.Get("reminders")
	if item == nil {
		return reminders, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return Reminders{}, invalidConfig("`" + place + "` must be a table.")
	}
	for _, key := range table.Keys() {
		value := table.Get(key)
		switch key {
		case "enabled":
			enabled, ok := value.(bool)
			if !ok {
				return Reminders{}, invalidConfig("`" + place + ".enabled` must be true or false.")
			}
			reminders.Enabled = enabled
		case "stale_after":
			wrong := invalidConfig("`" + place + ".stale_after` must be 1m-24h in whole s/m/h units, such as \"30m\".")
			text, ok := value.(string)
			if !ok || text == "" || !(text[0] >= '0' && text[0] <= '9') {
				return Reminders{}, wrong
			}
			d, ok := configDuration(text, "smh")
			if !ok || d < time.Minute || d > 24*time.Hour {
				return Reminders{}, wrong
			}
			reminders.StaleAfter = d
		default:
			return Reminders{}, invalidConfig("`" + place + "." + key + "` is not a reminder setting; use enabled and stale_after.")
		}
	}
	return reminders, nil
}

// SortKey is one section sort field.
type SortKey struct {
	Field      string
	Descending bool
}

// Section is one board section: a title, an optional filter, sort keys
// and its own bindings.
type Section struct {
	Title  string
	Filter *Filter
	Sort   []SortKey
	Bind   Bindings
}

// Includes reports whether the section shows a row.
func (s Section) Includes(row Row) bool { return s.Filter == nil || s.Filter.Matches(row) }

func readSection(table *TOMLTable, place string) (Section, *SquadError) {
	text := func(key string) (string, bool, *SquadError) {
		item := table.Get(key)
		if item == nil {
			return "", false, nil
		}
		value, ok := item.(string)
		if !ok {
			return "", false, invalidConfig("`" + place + "." + key + "` must be a string.")
		}
		return value, true, nil
	}
	for _, key := range table.Keys() {
		if !containsString([]string{"title", "filter", "sort", "bind"}, key) {
			return Section{}, invalidConfig("`" + place + "." + key + "` is not a section setting.")
		}
	}
	title, present, err := text("title")
	if err != nil {
		return Section{}, err
	}
	if !present || strings.TrimSpace(title) == "" || len(title) > 80 || strings.IndexFunc(title, isControl) >= 0 {
		return Section{}, invalidConfig("`" + place + ".title` must be one line of 1-80 bytes.")
	}
	section := Section{Title: title, Bind: Bindings{}}
	filter, present, err := text("filter")
	if err != nil {
		return Section{}, err
	}
	if present {
		parsed, problem := ParseFilter(filter)
		if problem != "" {
			return Section{}, invalidConfig("`" + place + ".filter`: " + problem + ".")
		}
		section.Filter = parsed
	}
	if item := table.Get("sort"); item != nil {
		values, ok := item.([]any)
		if !ok {
			return Section{}, invalidConfig("`" + place + ".sort` must be an array of field names.")
		}
		for _, value := range values {
			key, _ := value.(string)
			field, descending := strings.CutPrefix(key, "-")
			if !validSortField(field) {
				return Section{}, invalidConfig("`" + place + ".sort` entries are field names, optionally prefixed with '-'.")
			}
			section.Sort = append(section.Sort, SortKey{Field: field, Descending: descending})
		}
	}
	if item := table.Get("bind"); item != nil {
		bind, err := bindingsTable(item, place+".bind")
		if err != nil {
			return Section{}, err
		}
		section.Bind = bind
	}
	return section, nil
}

func validSortField(field string) bool {
	if field == "" {
		return false
	}
	for _, b := range []byte(field) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func bindingsTable(item any, place string) (Bindings, *SquadError) {
	table, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`" + place + "` must be a table of bindings.")
	}
	var entries []bindingEntry
	for _, event := range table.Keys() {
		entry := bindingEntry{event: event}
		if line, ok := table.Get(event).(string); ok {
			entry.line = &line
		}
		entries = append(entries, entry)
	}
	bindings, problem := parseBindings(entries, place)
	if problem != "" {
		return nil, invalidConfig(problem)
	}
	return bindings, nil
}

func readSections(item any, place string) ([]Section, *SquadError) {
	if item == nil {
		return nil, nil
	}
	tables, ok := item.(TOMLArrayOfTables)
	if !ok {
		return nil, invalidConfig("`" + place + "` must be [[" + place + "]] tables.")
	}
	if len(tables) > maxSections {
		return nil, invalidConfig("`" + place + "` allows at most " + strconv.Itoa(maxSections) + " sections.")
	}
	sections := make([]Section, 0, len(tables))
	for index, table := range tables {
		section, err := readSection(table, place+"["+strconv.Itoa(index)+"]")
		if err != nil {
			return nil, err
		}
		sections = append(sections, section)
	}
	return sections, nil
}

// Sections are [[squad.<name>.section]] entries in order.
func (c *Config) Sections(squad string) ([]Section, *SquadError) {
	own, err := c.squadTable(squad)
	if err != nil {
		return nil, err
	}
	return readSections(own.Get("section"), "squad."+squad+".section")
}

// TabColors color tabs by attention state.
type TabColors struct{ Waiting, Blocked string }

// UserTab is a configured member view.
type UserTab struct {
	Name      string
	Selection Section
	Sections  []Section
}

// Tabs is the [tabs] arrangement.
type Tabs struct {
	Order, Pin, Hide []string
	Colors           TabColors
	Leads, All       Bindings
	User             []UserTab
}

func defaultTabs() Tabs {
	return Tabs{Order: []string{tabAll, tabLeads}, Pin: []string{tabAll}, Colors: TabColors{"waiting", "blocked"}, Leads: Bindings{}, All: Bindings{}}
}

func readUserTab(name string, item any) (UserTab, *SquadError) {
	place := "tabs." + name
	if !validSquadName(name) {
		return UserTab{}, invalidConfig("`" + place + "` must use a squad-style name.")
	}
	source, ok := item.(*TOMLTable)
	if !ok || source.Inline {
		return UserTab{}, invalidConfig("`" + place + "` must be a [tabs." + name + "] table.")
	}
	table := source.Clone()
	for _, key := range table.Keys() {
		if !containsString([]string{"filter", "sort", "section", "bind"}, key) {
			return UserTab{}, invalidConfig("`" + place + "." + key + "` is not a tab setting; use filter, sort, section or bind.")
		}
	}
	sections, err := readSections(table.Remove("section"), place+".section")
	if err != nil {
		return UserTab{}, err
	}
	table.Insert("title", name)
	selection, err := readSection(table, place)
	if err != nil {
		return UserTab{}, err
	}
	return UserTab{Name: name, Selection: selection, Sections: sections}, nil
}

func tabBindings(item any, place string) (Bindings, *SquadError) {
	table, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`" + place + "` must be a table.")
	}
	bindings := Bindings{}
	for _, key := range table.Keys() {
		if key != "bind" {
			return nil, invalidConfig("`" + place + "." + key + "` is not a tab setting; use bind.")
		}
		var err *SquadError
		if bindings, err = bindingsTable(table.Get(key), place+".bind"); err != nil {
			return nil, err
		}
	}
	return bindings, nil
}

func tabList(item any, place string) ([]string, *SquadError) {
	array, ok := item.([]any)
	wrong := invalidConfig("`" + place + "` must be a list of tab names.")
	if !ok {
		return nil, wrong
	}
	var keys []string
	for _, entry := range array {
		name, ok := entry.(string)
		if !ok {
			return nil, wrong
		}
		var key string
		switch {
		case name == "leads":
			key = tabLeads
		case name == "all":
			key = tabAll
		case strings.HasPrefix(name, "tab:"):
			tab := name[4:]
			if !validSquadName(tab) || reservedTabName(tab) {
				return nil, invalidConfig("`" + place + "` names invalid user tab `" + name + "`.")
			}
			key = userTabKey(tab)
		default:
			squad := strings.TrimPrefix(name, "squad:")
			if !validSquadName(squad) {
				return nil, invalidConfig("`" + place + "` names `" + name + "`, which is not `leads`, `all` or a squad name.")
			}
			key = squad
		}
		if containsString(keys, key) {
			return nil, invalidConfig("`" + place + "` names `" + name + "` twice.")
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func tabColors(item any) (TabColors, *SquadError) {
	colors := TabColors{"waiting", "blocked"}
	table, ok := TableLike(item)
	if !ok {
		return colors, invalidConfig("`tabs.colors` must be a table.")
	}
	for _, key := range table.Keys() {
		if key != "waiting" && key != "blocked" {
			return colors, invalidConfig("`tabs.colors." + key + "` is not a tab state; use waiting or blocked.")
		}
		color, ok := table.Get(key).(string)
		if !ok || !lookKnown(color) {
			return colors, invalidConfig("`tabs.colors." + key + "` must be " + lookNames() + ".")
		}
		if key == "waiting" {
			colors.Waiting = color
		} else {
			colors.Blocked = color
		}
	}
	return colors, nil
}

// Tabs reads [tabs].
func (c *Config) Tabs() (Tabs, *SquadError) {
	tabs := defaultTabs()
	item := c.document.Get("tabs")
	if item == nil {
		return tabs, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return Tabs{}, invalidConfig("`tabs` must be a table.")
	}
	if table.Get("order") != nil || table.Get("pin") != nil {
		tabs.Order, tabs.Pin = nil, nil
	}
	var err *SquadError
	for _, key := range table.Keys() {
		value := table.Get(key)
		switch key {
		case "order":
			tabs.Order, err = tabList(value, "tabs.order")
		case "hide":
			tabs.Hide, err = tabList(value, "tabs.hide")
		case "pin":
			tabs.Pin, err = tabList(value, "tabs.pin")
		case "colors":
			tabs.Colors, err = tabColors(value)
		case "leads":
			tabs.Leads, err = tabBindings(value, "tabs.leads")
		case "all":
			tabs.All, err = tabBindings(value, "tabs.all")
		default:
			var user UserTab
			if user, err = readUserTab(key, value); err == nil {
				tabs.User = append(tabs.User, user)
			}
		}
		if err != nil {
			return Tabs{}, err
		}
	}
	if len(tabs.User) > maxSections {
		return Tabs{}, invalidConfig("`tabs` allows at most " + strconv.Itoa(maxSections) + " user tabs.")
	}
	for _, list := range []struct {
		place string
		keys  []string
	}{{"order", tabs.Order}, {"hide", tabs.Hide}, {"pin", tabs.Pin}} {
		for _, key := range list.keys {
			if name, ok := userTabName(key); ok {
				defined := false
				for _, tab := range tabs.User {
					defined = defined || tab.Name == name
				}
				if !defined {
					return Tabs{}, invalidConfig("`tabs." + list.place + "` references undefined `tabs." + name + "`.")
				}
			}
		}
	}
	return tabs, nil
}

// Links reads the custom-scheme link handlers.
func (c *Config) Links() (map[string]*Action, *SquadError) {
	handlers := map[string]*Action{}
	item := c.document.Get("links")
	if item == nil {
		return handlers, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`links` must be a table.")
	}
	if table.Len() > 32 {
		return nil, invalidConfig("`links` allows at most 32 handlers.")
	}
	sample := Obj("fields", Obj("path", "example"))
	for _, name := range table.Keys() {
		if !linkScheme(name) || containsString([]string{"http", "https", "file", "tmt"}, name) {
			return nil, invalidConfig("`links." + name + "` is not a custom scheme.")
		}
		line, ok := table.Get(name).(string)
		if !ok {
			return nil, invalidConfig("`links." + name + "` must be a run binding.")
		}
		action, problem := ParseAction(line)
		if problem != "" {
			return nil, invalidConfig(problem)
		}
		if action.Verb != "run" {
			return nil, invalidConfig("`links." + name + "` must use run.")
		}
		if _, problem := action.Argv(sample); problem != "" {
			return nil, invalidConfig(problem)
		}
		handlers[name] = action
	}
	return handlers, nil
}

// AllowanceBudget is one user-owned provider budget.
type AllowanceBudget struct {
	Name           string
	Provider       string
	LimitUSDMicros uint64
	Period         string
}

// AllowanceBudgets reads [[board.allowance.budgets]].
func (c *Config) AllowanceBudgets() ([]AllowanceBudget, *SquadError) {
	const place = "board.allowance.budgets"
	board, _ := TableLike(c.document.Get("board"))
	item := board.Get("allowance")
	if item == nil {
		return nil, nil
	}
	allowance, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`board.allowance` must be a table.")
	}
	budgets := allowance.Get("budgets")
	if budgets == nil {
		return nil, nil
	}
	tables, ok := budgets.(TOMLArrayOfTables)
	if !ok {
		return nil, invalidConfig("`" + place + "` must be [[" + place + "]] tables.")
	}
	var out []AllowanceBudget
	for index, budget := range tables {
		problem := func(key, message string) *SquadError {
			return invalidConfig("`" + place + "[" + strconv.Itoa(index) + "]." + key + "` " + message + ".")
		}
		for _, key := range budget.Keys() {
			if !containsString([]string{"name", "provider", "limit", "period"}, key) {
				return nil, problem(key, "is not a budget setting")
			}
		}
		name, _ := budget.Get("name").(string)
		name = strings.TrimSpace(name)
		if name == "" || strings.IndexFunc(name, isControl) >= 0 {
			return nil, problem("name", "must be nonempty display text")
		}
		provider, _ := budget.Get("provider").(string)
		if !containsString([]string{"anthropic", "openai", "google"}, provider) {
			return nil, problem("provider", "must be anthropic, openai or google")
		}
		var dollars float64
		switch limit := budget.Get("limit").(type) {
		case float64:
			dollars = limit
		case int64:
			dollars = float64(limit)
		default:
			return nil, problem("limit", "must be a positive USD amount")
		}
		micros := math.Round(dollars * 1_000_000)
		if !(micros >= 1 && micros <= 9_007_199_254_740_991) {
			return nil, problem("limit", "must be a positive USD amount")
		}
		period, _ := budget.Get("period").(string)
		if period != "week" && period != "month" {
			return nil, problem("period", "must be week or month")
		}
		out = append(out, AllowanceBudget{Name: name, Provider: provider, LimitUSDMicros: uint64(micros), Period: period})
	}
	return out, nil
}
