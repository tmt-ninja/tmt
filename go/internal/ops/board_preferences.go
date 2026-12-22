package ops

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Workspace preferences (config/workspace.rs, panels.rs, unread.rs): the
// person's board view choices read from [workspace].

// panelKind describes one dashboard's panels (the Rust Panel trait).
type panelKind struct {
	keys    []string
	target  int
	sideKey string
	ordered bool
	retired []string
}

const (
	OverviewSummary = iota
	OverviewDigest
	OverviewSubscriptions
	OverviewUsage
	OverviewMonitor
	OverviewExchanges
)

const (
	DigestSubscriptions = iota
	DigestChart
	DigestList
)

var (
	overviewPanelKind = &panelKind{keys: []string{"summary", "digest", "subscriptions", "usage", "monitor", "exchanges"}, target: OverviewMonitor, sideKey: "conversation", ordered: true}
	digestPanelKind   = &panelKind{keys: []string{"subscriptions", "chart", "list"}, target: DigestList, sideKey: "details", retired: []string{"status", "usage", "report"}}
)

// Panels is a dashboard's order, hidden panels and side pane.
type Panels struct {
	kind      *panelKind
	order     []int
	hidden    map[int]bool
	sideShown bool
}

func defaultPanels(kind *panelKind) Panels {
	order := make([]int, len(kind.keys))
	for index := range order {
		order[index] = index
	}
	return Panels{kind: kind, order: order, hidden: map[int]bool{}, sideShown: true}
}

func (p Panels) Order() []int         { return p.order }
func (p Panels) Shown(panel int) bool { return !p.hidden[panel] }
func (p Panels) SideShown() bool      { return p.sideShown }

func panelIDs(kind *panelKind, item any, field string) ([]int, string) {
	array, ok := item.([]any)
	if !ok {
		return nil, field + " must be an array of panel IDs"
	}
	if len(array) > len(kind.keys)+len(kind.retired) {
		return nil, field + " has more entries than dashboard panels"
	}
	seen := map[string]bool{}
	var result []int
	for _, value := range array {
		key, ok := value.(string)
		if !ok {
			return nil, field + " must contain panel ID strings"
		}
		if seen[key] {
			return nil, fmt.Sprintf("%s repeats panel '%s'", field, key)
		}
		seen[key] = true
		if slices.Contains(kind.retired, key) {
			continue
		}
		index := slices.Index(kind.keys, key)
		if index < 0 {
			return nil, fmt.Sprintf("unknown %s panel '%s'", field, key)
		}
		result = append(result, index)
	}
	return result, ""
}

func parsePanels(kind *panelKind, item any) (Panels, string) {
	table, ok := TableLike(item)
	if !ok {
		return Panels{}, "must be a table or inline table"
	}
	for _, key := range table.Keys() {
		if key != "order" && key != "hidden" && key != kind.sideKey {
			return Panels{}, fmt.Sprintf("unknown panel field '%s'", key)
		}
	}
	policy := defaultPanels(kind)
	if item := table.Get("order"); item != nil {
		order, err := panelIDs(kind, item, "order")
		if err != "" {
			return Panels{}, err
		}
		if kind.ordered {
			policy.order = order
		}
		// Preserve the relative order the user saved across new panel IDs.
		for index := range kind.keys {
			if !slices.Contains(policy.order, index) {
				policy.order = slices.Insert(policy.order, min(index, len(policy.order)), index)
			}
		}
	}
	if item := table.Get("hidden"); item != nil {
		hidden, err := panelIDs(kind, item, "hidden")
		if err != "" {
			return Panels{}, err
		}
		for _, panel := range hidden {
			policy.hidden[panel] = true
		}
	}
	if item := table.Get(kind.sideKey); item != nil {
		shown, ok := item.(bool)
		if !ok {
			return Panels{}, kind.sideKey + " must be true or false"
		}
		policy.sideShown = shown
	}
	if err := policy.validate(); err != "" {
		return Panels{}, err
	}
	return policy, ""
}

func (p Panels) validate() string {
	seen := map[int]bool{}
	for _, panel := range p.order {
		seen[panel] = true
	}
	if len(p.order) != len(p.kind.keys) || len(seen) != len(p.kind.keys) {
		return "order must contain every dashboard panel exactly once"
	}
	if !p.sideShown && !p.Shown(p.kind.target) {
		return fmt.Sprintf("keep %s or %s shown", p.kind.keys[p.kind.target], p.kind.sideKey)
	}
	return ""
}

// PanelSetting is an observed panel policy; an invalid one falls back to
// the defaults and keeps its error.
type PanelSetting struct {
	policy Panels
	err    string
}

func observePanels(kind *panelKind, item any) *PanelSetting {
	policy, err := parsePanels(kind, item)
	if err != "" {
		return &PanelSetting{policy: defaultPanels(kind), err: err}
	}
	return &PanelSetting{policy: policy}
}

func (s *PanelSetting) Effective() Panels { return s.policy }
func (s *PanelSetting) Error() string     { return s.err }

type OpsSort int

const (
	SortName OpsSort = iota
	SortAttention
	SortMembers
)

type OpsLayout int

const (
	LayoutAuto OpsLayout = iota
	LayoutSide
	LayoutStack
)

// TokRange is the TOK column's range.
type TokRange int

const (
	TokFiveMinutes TokRange = iota
	TokTenMinutes
	TokHour
	TokThreeHours
	TokSixHours
	TokDay
	TokWeek
	TokMonth
	TokMinute
	TokThirtyMinutes
)

var tokRangeArguments = []string{"5m", "10m", "1h", "3h", "6h", "1d", "7d", "30d", "60s", "30m"}

func parseTokRange(value string) (TokRange, bool) {
	index := slices.Index(tokRangeArguments[:TokMonth], value)
	return TokRange(index), index >= 0
}

func (r TokRange) Argument() string { return tokRangeArguments[r] }
func (r TokRange) Caption() string  { return "TOK " + r.Argument() }
func (r TokRange) CaptionIn(money bool) string {
	if money {
		return "≈$ " + r.Argument()
	}
	return r.Caption()
}

func (r TokRange) Milliseconds() uint64 {
	return [...]uint64{300_000, 600_000, 3_600_000, 10_800_000, 21_600_000, 86_400_000, 604_800_000, 2_592_000_000, 60_000, 1_800_000}[r]
}

func (r TokRange) Next() TokRange {
	if r >= TokWeek {
		return TokFiveMinutes
	}
	return r + 1
}

// ActivityWindow is the time the twelve Agents activity cells span.
type ActivityWindow int

const (
	ActivityMinute ActivityWindow = iota
	ActivityFiveMinutes
	ActivityTenMinutes
	ActivityThirtyMinutes
	ActivityHour
)

var activityWindowArguments = []string{"1m", "5m", "10m", "30m", "1h"}

func parseActivityWindow(value string) (ActivityWindow, bool) {
	index := slices.Index(activityWindowArguments, value)
	return ActivityWindow(index), index >= 0
}

func (w ActivityWindow) Argument() string { return activityWindowArguments[w] }
func (w ActivityWindow) Next() ActivityWindow {
	if w >= ActivityHour {
		return ActivityMinute
	}
	return w + 1
}

type SavingsUnit int

const (
	SavingsTokens SavingsUnit = iota
	SavingsCost
)

var savingsUnitArguments = []string{"tokens", "cost"}

func parseSavingsUnit(value string) (SavingsUnit, bool) {
	index := slices.Index(savingsUnitArguments, value)
	return SavingsUnit(index), index >= 0
}

func (u SavingsUnit) Argument() string  { return savingsUnitArguments[u] }
func (u SavingsUnit) Next() SavingsUnit { return (u + 1) % 2 }

// BoardLabel is one of the person's board labels; never agent metadata.
type BoardLabel struct{ ID, Glyph, Color, Name string }

type WorkspaceLabels struct {
	Definitions []BoardLabel
	Members     map[string]string
}

func (l WorkspaceLabels) assigned(id string) *BoardLabel {
	if label, ok := l.Members[id]; ok {
		for i := range l.Definitions {
			if l.Definitions[i].ID == label {
				return &l.Definitions[i]
			}
		}
	}
	return nil
}

func defaultLabels() WorkspaceLabels {
	return WorkspaceLabels{Definitions: []BoardLabel{
		{"working", "●", "working", "In progress"},
		{"review", "◇", "magenta", "In review"},
		{"waiting", "◷", "waiting", "Waiting"},
		{"blocked", "✕", "blocked", "Blocked"},
		{"done", "✓", "cyan", "Done"},
		{"paused", "Ⅱ", "muted", "Paused"},
	}, Members: map[string]string{}}
}

func validLabelName(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			return false
		}
	}
	return true
}

func validateLabel(label BoardLabel) *SquadError {
	if label.ID == "" || len(label.ID) > 64 {
		return invalidConfig("Label IDs use letters, numbers, hyphens or underscores.")
	}
	for _, b := range []byte(label.ID) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_') {
			return invalidConfig("Label IDs use letters, numbers, hyphens or underscores.")
		}
	}
	if !tui.IsSingleCellOrWideGrapheme(label.Glyph) {
		return invalidConfig("Use one nonblank character or emoji, one or two cells wide, without joined characters.")
	}
	if !lookKnown(label.Color) {
		return invalidConfig("Choose a board palette color.")
	}
	if !validLabelName(label.Name) {
		return invalidConfig("Label names must be nonblank text.")
	}
	return nil
}

// canonicalIdentity is a lower-case identity or room UUID.
func canonicalIdentity(value string) bool {
	if !uuidLike(value) {
		return false
	}
	for _, b := range []byte(value) {
		if b >= 'A' && b <= 'Z' {
			return false
		}
	}
	return true
}

func (c *Config) workspaceTable() (*TOMLTable, *SquadError) {
	item := c.document.Get("workspace")
	if item == nil {
		return nil, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`workspace` must be a table.")
	}
	return table, nil
}

func (c *Config) WorkspaceLabels() (WorkspaceLabels, *SquadError) {
	labels := defaultLabels()
	workspace, err := c.workspaceTable()
	if err != nil || workspace == nil || workspace.Get("labels") == nil {
		return labels, err
	}
	table, ok := TableLike(workspace.Get("labels"))
	if !ok {
		return labels, invalidConfig("`workspace.labels` must be a table.")
	}
	if item := table.Get("definitions"); item != nil {
		definitions, ok := item.([]any)
		if !ok {
			return labels, invalidConfig("Label definitions must be an array.")
		}
		if len(definitions) > 32 {
			return labels, invalidConfig("A maximum of 32 labels is allowed.")
		}
		labels.Definitions = nil
		ids := map[string]bool{}
		for _, value := range definitions {
			definition, ok := value.(*TOMLTable)
			if !ok || !definition.Inline {
				return labels, invalidConfig("Each label must be a table.")
			}
			var fields [4]string
			for index, key := range []string{"id", "glyph", "color", "name"} {
				text, ok := definition.Get(key).(string)
				if !ok {
					return labels, invalidConfig(fmt.Sprintf("Label %s must be text.", key))
				}
				fields[index] = text
			}
			label := BoardLabel{fields[0], fields[1], fields[2], fields[3]}
			if err := validateLabel(label); err != nil {
				return labels, err
			}
			if ids[label.ID] {
				return labels, invalidConfig("Each label needs a unique ID.")
			}
			ids[label.ID] = true
			labels.Definitions = append(labels.Definitions, label)
		}
	}
	if item := table.Get("members"); item != nil {
		members, ok := TableLike(item)
		if !ok {
			return labels, invalidConfig("Label members must be a table.")
		}
		for _, id := range members.Keys() {
			label, ok := members.Get(id).(string)
			if !ok {
				return labels, invalidConfig("Member label IDs must be text.")
			}
			// An implicit old label remains available for as long as it is assigned.
			known := slices.ContainsFunc(labels.Definitions, func(definition BoardLabel) bool { return definition.ID == label })
			if !known && table.Get("definitions") == nil {
				switch label {
				case "pr":
					labels.Definitions = append(labels.Definitions, BoardLabel{"pr", "P", "waiting", "PR"})
					known = true
				case "watch":
					labels.Definitions = append(labels.Definitions, BoardLabel{"watch", "★", "working", "watch"})
					known = true
				}
			}
			if !canonicalIdentity(id) || !known {
				return labels, invalidConfig("A member label requires a canonical identity UUID and an existing label ID.")
			}
			labels.Members[id] = label
		}
	}
	return labels, nil
}

// ReadMarkers are actor/member read watermarks.
type ReadMarkers map[string]map[string]uint64

func (m ReadMarkers) Get(actor, member string) uint64 { return m[actor][member] }

func (m ReadMarkers) advance(actor, member string, at uint64) (bool, *SquadError) {
	if !canonicalIdentity(actor) || !canonicalIdentity(member) || at < 1 || at > maxSafeMS {
		return false, invalidConfig("Read markers require canonical actor/member UUIDs and a positive safe timestamp.")
	}
	if at <= m.Get(actor, member) {
		return false, nil
	}
	if m[actor] == nil {
		m[actor] = map[string]uint64{}
	}
	m[actor][member] = at
	return true, nil
}

func (c *Config) ReadMarkers() (ReadMarkers, *SquadError) {
	result := ReadMarkers{}
	workspace, err := c.workspaceTable()
	if err != nil || workspace == nil || workspace.Get("read_markers") == nil {
		return result, err
	}
	actors, ok := TableLike(workspace.Get("read_markers"))
	if !ok {
		return result, invalidConfig("`workspace.read_markers` must be a table.")
	}
	for _, actor := range actors.Keys() {
		members, ok := TableLike(actors.Get(actor))
		if !ok {
			return result, invalidConfig("Each read-marker actor must contain a member table.")
		}
		if !canonicalIdentity(actor) {
			return result, invalidConfig("Read-marker actor keys must be canonical identity UUIDs.")
		}
		for _, member := range members.Keys() {
			at, ok := members.Get(member).(int64)
			if !ok || at < 0 {
				return result, invalidConfig("Read-marker timestamps must be positive safe integers.")
			}
			if _, err := result.advance(actor, member, uint64(at)); err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

// OpsPreferences are the person's retained workspace view choices.
type OpsPreferences struct {
	Hidden         map[string]bool
	Sort           OpsSort
	Reversed       bool
	Layout         OpsLayout
	TokRange       TokRange
	ActivityWindow ActivityWindow
	LiveBoardOff   bool
	LiveWindow     ActivityWindow
	MotionOff      bool
	SavingsUnit    SavingsUnit
	OverviewPanels *PanelSetting
	DigestPanels   *PanelSetting
	Labels         WorkspaceLabels
}

func defaultPreferences() OpsPreferences {
	return OpsPreferences{Hidden: map[string]bool{}, TokRange: TokHour, ActivityWindow: ActivityHour, LiveWindow: ActivityHour, Labels: defaultLabels()}
}

// Paint only reads the fallback policies. Editors build their own mutable
// order and hidden set with defaultPanels.
var (
	overviewDefaults = defaultPanels(overviewPanelKind)
	digestDefaults   = defaultPanels(digestPanelKind)
)

func (p OpsPreferences) overviewPanels() Panels {
	if p.OverviewPanels == nil {
		return overviewDefaults
	}
	return p.OverviewPanels.Effective()
}

func (p OpsPreferences) digestPanels() Panels {
	if p.DigestPanels == nil {
		return digestDefaults
	}
	return p.DigestPanels.Effective()
}

func (c *Config) WorkspacePreferences() (OpsPreferences, *SquadError) {
	result := defaultPreferences()
	if item := c.configItem("board", "live_board"); item != nil {
		enabled, ok := item.(bool)
		if !ok {
			return result, invalidConfig("`board.live_board` must be true or false.")
		}
		result.LiveBoardOff = !enabled
	}
	if item := c.configItem("board", "live_window"); item != nil {
		label, _ := item.(string)
		window, ok := parseLiveWindow(label)
		if !ok {
			return result, invalidConfig(liveWindowError)
		}
		result.LiveWindow = window
	}
	table, err := c.workspaceTable()
	if err != nil || table == nil {
		return result, err
	}
	choice := func(item any, parse func(string) (int, bool), message string) (int, *SquadError) {
		if text, ok := item.(string); ok {
			if value, ok := parse(text); ok {
				return value, nil
			}
		}
		return 0, invalidConfig(message)
	}
	among := func(values ...string) func(string) (int, bool) {
		return func(text string) (int, bool) {
			index := slices.Index(values, text)
			return index, index >= 0
		}
	}
	flag := func(item any, message string) (bool, *SquadError) {
		value, ok := item.(bool)
		if !ok {
			return false, invalidConfig(message)
		}
		return value, nil
	}
	for _, key := range table.Keys() {
		item := table.Get(key)
		var value int
		switch key {
		case "read_markers":
			_, err = c.ReadMarkers()
		case "overview_panels":
			result.OverviewPanels = observePanels(overviewPanelKind, item)
		case "digest_panels":
			result.DigestPanels = observePanels(digestPanelKind, item)
		case "labels":
			result.Labels, err = c.WorkspaceLabels()
		case "pinned", "agent_pins", "overview_sort", "overview_reverse", "digest_window":
		case "hidden":
			err = readHidden(item, result.Hidden)
		case "sort":
			value, err = choice(item, among("name", "attention", "members"), "`workspace.sort` must be name, attention or members.")
			result.Sort = OpsSort(value)
		case "reverse":
			result.Reversed, err = flag(item, "`workspace.reverse` must be true or false.")
		case "tok_range":
			value, err = choice(item, func(text string) (int, bool) { r, ok := parseTokRange(text); return int(r), ok }, "`workspace.tok_range` must be 1h, 3h, 6h, 1d or 7d.")
			result.TokRange = TokRange(value)
		case "activity_window":
			value, err = choice(item, among(activityWindowArguments...), "`workspace.activity_window` must be 1m, 5m, 10m, 30m or 1h.")
			result.ActivityWindow = ActivityWindow(value)
		case "motion":
			var on bool
			on, err = flag(item, "`workspace.motion` must be true or false.")
			result.MotionOff = !on
		case "savings_unit":
			// A stored percent preference reads as tokens: the unit was removed.
			value, err = choice(item, func(text string) (int, bool) {
				if text == "percent" {
					return int(SavingsTokens), true
				}
				return among(savingsUnitArguments...)(text)
			}, "`workspace.savings_unit` must be tokens or cost.")
			result.SavingsUnit = SavingsUnit(value)
		case "layout":
			value, err = choice(item, among("auto", "side", "stack"), "`workspace.layout` must be auto, side or stack.")
			result.Layout = OpsLayout(value)
		default:
			err = invalidConfig(fmt.Sprintf("`workspace.%s` is not a supported preference.", key))
		}
		if err != nil {
			return result, err
		}
	}
	return result, nil
}

func readHidden(item any, hidden map[string]bool) *SquadError {
	array, ok := item.([]any)
	if !ok {
		return invalidConfig("`workspace.hidden` must be an array of room UUIDs.")
	}
	if len(array) > 1024 {
		return invalidConfig("`workspace.hidden` allows at most 1024 squads.")
	}
	for _, value := range array {
		id, ok := value.(string)
		if !ok || !canonicalIdentity(id) {
			return invalidConfig("`workspace.hidden` requires canonical room UUIDs.")
		}
		if hidden[id] {
			return invalidConfig("`workspace.hidden` contains a repeated room UUID.")
		}
		hidden[id] = true
	}
	return nil
}

// consumeReadMarkers removes the migrated watermarks still at their cutoff.
func (c *Config) consumeReadMarkers(actor string, completed map[string]uint64) *SquadError {
	markers, err := c.ReadMarkers()
	if err != nil {
		return err
	}
	return c.write(func(document *editDocument) *SquadError {
		for _, member := range slices.Sorted(maps.Keys(completed)) {
			if markers.Get(actor, member) != completed[member] {
				continue
			}
			if problem := document.removeSetting([]string{"workspace", "read_markers", actor, member}, false); problem != nil {
				return invalidConfig(problem.Error())
			}
		}
		return nil
	})
}
