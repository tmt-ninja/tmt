package ops

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
)

var errInvalidViewState = errors.New("view state outside its bounded document")

func removeIfPresent(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// The per-user cold-start view hint (board/view_state.rs): the last
// complete view's tab, controls, scrolls, expanded squads and selection,
// read when the board opens and offered to the lane at most every 2s.
// Pane ratios use the existing view.json scale of ten thousandths.

const (
	viewStateVersion  = 1
	viewStateMaxBytes = 64 * 1024
	viewStateMaxRooms = 1024
	viewStateEvery    = 2 * time.Second
	searchMaxBytes    = 4096
)

type viewControls struct {
	ratios       map[string]uint16
	ratioOrder   []string
	query        string
	quotaWindow  quotaWindow
	digestWindow DigestWindow
	chartRange   uint32
	chartEach    chartEachSetting
	order        boardOrder
	usageRows    []string
}

type paneOffset struct {
	pane   Pane
	offset int
}

type viewState struct {
	shell        OpsTab
	controls     *viewControls
	scrolls      []paneOffset
	expanded     []string // sorted
	poolExpanded bool
	selected     *OpsTarget
}

// viewLayerPath is Layer::path: the default layer is view.json.
func viewLayerPath(directory, layer string) string {
	if layer == "" || layer == "default" {
		return filepath.Join(directory, "view.json")
	}
	return filepath.Join(directory, "views", layer+".json")
}

func usageRowName(name string) string {
	var out []rune
	for _, r := range singleLine(name) {
		if len(out) == 24 {
			break
		}
		out = append(out, r)
	}
	return string(out)
}

func (c *viewControls) json() *Object {
	ratios := Obj()
	for _, name := range c.ratioOrder {
		ratios.Set(name, uint64(c.ratios[name]))
	}
	var each any
	if c.chartEach != 0 {
		each = uint64(c.chartEach)
	}
	rows := make([]any, len(c.usageRows))
	for i, row := range c.usageRows {
		rows[i] = row
	}
	controls := Obj("paneRatios", ratios, "query", c.query, "quotaWindow", c.quotaWindow.key())
	// Preserve legacy documents on round trip. New hints only own the bar interval.
	chart := Obj()
	if c.chartRange != 0 {
		controls.Set("digestWindow", c.digestWindow.label())
		chart.Set("rangeMinutes", uint64(c.chartRange))
	}
	controls.Set("chart", chart.Set("eachMinutes", each))
	return controls.Set("sort", [...]string{"name", "attention", "members"}[c.order.agents]).Set("reversed", c.order.reversed).Set("usageRows", rows)

}

func decodeViewControls(value any) *viewControls {
	query, ok := Str(Path(value, "query"))
	if !ok || len(query) > searchMaxBytes || strings.IndexFunc(query, isControl) >= 0 {
		return nil
	}
	c := &viewControls{ratios: map[string]uint16{}, query: query, quotaWindow: quotaWeekly, digestWindow: DigestDay}
	if object, isObject := value.(*Object); isObject && object.Has("paneRatios") {
		ratios, ok := object.Get("paneRatios").(*Object)
		if !ok {
			return nil
		}
		for _, name := range ratios.Keys() {
			id, known := resizeBoundary(name)
			if !known {
				continue
			}
			ratio, ok := U64(ratios.Get(name))
			if !ok || ratio > 10_000 {
				return nil
			}
			// A carried Overview ratio never replaces one saved under the current name.
			if _, held := c.ratios[id]; name == id || !held {
				if !held {
					c.ratioOrder = append(c.ratioOrder, id)
				}
				c.ratios[id] = uint16(ratio)
			}
		}
	}
	if chart := Path(value, "chart"); chart != nil {
		if rangeMinutes, each, ok := decodeViewChart(chart); ok {
			c.chartRange, c.chartEach = rangeMinutes, each
		}
	}
	if key, ok := Str(Path(value, "quotaWindow")); ok {
		for _, window := range []quotaWindow{quotaWeekly, quotaShort} {
			if window.key() == key {
				c.quotaWindow = window
			}
		}
	}
	if label, ok := Str(Path(value, "digestWindow")); ok {
		if window, ok := parseDigestWindow(label); ok {
			c.digestWindow = window
		}
	}
	if rows, ok := Arr(Path(value, "usageRows")); ok && len(rows) <= maxRememberedRows {
		for _, row := range rows {
			name, ok := Str(row)
			if !ok {
				name = "—"
			}
			c.usageRows = append(c.usageRows, usageRowName(name))
		}
	}
	sortName, _ := Str(Path(value, "sort"))
	switch sortName {
	case "name":
		c.order.agents = SortName
	case "attention":
		c.order.agents = SortAttention
	case "members":
		c.order.agents = SortMembers
	default:
		return nil
	}
	reversed, ok := Path(value, "reversed").(bool)
	if !ok {
		return nil
	}
	c.order.reversed = reversed
	return c
}

func decodeViewChart(value any) (uint32, chartEachSetting, bool) {
	if o, ok := value.(*Object); ok && !o.Has("rangeMinutes") {
		if o.Get("eachMinutes") == nil {
			return 0, 0, true
		}
		each, valid := U64(o.Get("eachMinutes"))
		if valid && each <= 1440 && (each == 1 || containsUint32(chartEach, uint32(each))) {
			return 0, chartEachSetting(each), true
		}
		return 0, 0, false
	}
	rangeMinutes, ok := U64(Path(value, "rangeMinutes"))
	if !ok || rangeMinutes > 1<<32-1 || !containsUint32(chartRange, uint32(rangeMinutes)) {
		return 0, 0, false
	}
	object, _ := value.(*Object)
	if object == nil || !object.Has("eachMinutes") {
		return 0, 0, false
	}
	if object.Get("eachMinutes") == nil {
		return uint32(rangeMinutes), 0, true
	}
	each, ok := U64(object.Get("eachMinutes"))
	if !ok || each > 1<<32-1 || !(chartSelection{uint32(each), uint32(rangeMinutes)}).validate() {
		return 0, 0, false
	}
	return uint32(rangeMinutes), chartEachSetting(each), true
}

func containsUint32(values []uint32, value uint32) bool {
	for _, each := range values {
		if each == value {
			return true
		}
	}
	return false
}

func decodeScrolls(value any) ([]paneOffset, bool) {
	rows, ok := Arr(value)
	if !ok || len(rows) > 32 {
		return nil, false
	}
	seen := map[Pane]bool{}
	var out []paneOffset
	for _, row := range rows {
		pair, ok := Arr(row)
		if !ok || len(pair) != 2 {
			return nil, false
		}
		pane, ok := parsePane(pair[0])
		offset, offsetOK := U64(pair[1])
		if !ok || seen[pane] || !offsetOK {
			return nil, false
		}
		seen[pane] = true
		out = append(out, paneOffset{pane, int(offset)})
	}
	return out, true
}

func targetJSON(target OpsTarget) any {
	switch target.Kind {
	case TargetDigestAll:
		return Obj("kind", "workspace-digest-all")
	case TargetMember, TargetTerminal:
		// A terminal is not restored; its member is.
		var room any
		if target.HasRoom {
			room = target.Room
		}
		return Obj("kind", "workspace-member", "roomId", room, "id", target.Identity)
	case TargetSquad:
		return Obj("kind", "workspace-squad", "id", target.Room)
	case TargetPool:
		return Obj("kind", "workspace-pool")
	case TargetHidden:
		return Obj("kind", "workspace-hidden")
	}
	return nil
}

// targetFrom is resume.rs row_from for workspace rows; false otherwise.
func targetFrom(value any) (OpsTarget, bool) {
	kind, _ := Str(Path(value, "kind"))
	id, idOK := Str(Path(value, "id"))
	switch kind {
	case "workspace-squad":
		if idOK && uuidLike(id) {
			return squadTarget(id), true
		}
	case "workspace-digest-all":
		return OpsTarget{Kind: TargetDigestAll}, true
	case "workspace-pool":
		return poolTarget(), true
	case "workspace-hidden":
		return OpsTarget{Kind: TargetHidden}, true
	case "workspace-member":
		if !idOK || !uuidLike(id) {
			break
		}
		room := Path(value, "roomId")
		if room == nil {
			return memberTarget(nil, id), true
		}
		if text, ok := Str(room); ok && uuidLike(text) {
			return memberTarget(&text, id), true
		}
	}
	return OpsTarget{}, false
}

func decodeViewState(document any) *viewState {
	if version, ok := U64(Path(document, "version")); !ok || version != viewStateVersion {
		return nil
	}
	rooms, ok := Arr(Path(document, "squadsExpanded"))
	if !ok || len(rooms) > viewStateMaxRooms {
		return nil
	}
	state := &viewState{}
	switch shell, _ := Str(Path(document, "shell")); shell {
	case "overview", "agents", "work", "digest", "orchestration":
		state.shell = TabAgents
	case "activity":
		state.shell = TabActivity
	default:
		return nil
	}
	object := document.(*Object)
	if object.Has("controls") && object.Get("controls") != nil {
		if state.controls = decodeViewControls(object.Get("controls")); state.controls == nil {
			return nil
		}
	}
	if object.Has("scrolls") {
		if state.scrolls, ok = decodeScrolls(object.Get("scrolls")); !ok {
			return nil
		}
	}
	set := map[string]bool{}
	for _, room := range rooms {
		id, ok := Str(room)
		if !ok || !uuidLike(id) {
			return nil
		}
		set[id] = true
	}
	for id := range set {
		state.expanded = append(state.expanded, id)
	}
	sort.Strings(state.expanded)
	if state.poolExpanded, ok = Path(document, "poolExpanded").(bool); !ok {
		return nil
	}
	if !object.Has("selected") {
		return nil
	}
	if selected := object.Get("selected"); selected != nil {
		target, ok := targetFrom(selected)
		if !ok {
			return nil
		}
		state.selected = &target
	}
	return state
}

func (s *viewState) document() *Object {
	shell := "agents"
	if s.shell == TabActivity {
		shell = "activity"
	}
	var controls any
	if s.controls != nil {
		controls = s.controls.json()
	}
	scrolls := []any{}
	for _, each := range s.scrolls {
		scrolls = append(scrolls, []any{each.pane.Title(), uint64(each.offset)})
	}
	expanded := []any{}
	for _, id := range s.expanded {
		expanded = append(expanded, id)
	}
	var selected any
	if s.selected != nil {
		selected = targetJSON(*s.selected)
	}
	return Obj("version", uint64(viewStateVersion), "shell", shell, "controls", controls, "scrolls", scrolls,
		"squadsExpanded", expanded, "poolExpanded", s.poolExpanded, "selected", selected)
}

// bytes is the published document; nil when its own decoder would refuse it.
func (s *viewState) bytes() []byte {
	if len(s.expanded) > viewStateMaxRooms {
		return nil
	}
	text := Encode(s.document())
	decoded, err := Decode([]byte(text))
	if err != nil || !reflect.DeepEqual(decodeViewState(decoded), s) || len(text) > viewStateMaxBytes {
		return nil
	}
	return []byte(text)
}

func readViewState(path string) *viewState {
	raw, ok := readRegular(path, viewStateMaxBytes)
	if !ok {
		return nil
	}
	document, err := Decode(raw)
	if err != nil {
		return nil
	}
	if _, ok := document.(*Object); !ok {
		return nil
	}
	return decodeViewState(document)
}

// captureView is the current complete view; nil while loading, searching,
// failed or partial.
func (a *boardApp) captureView(ratios map[string]uint16, ratioOrder []string) *viewState {
	snapshot := a.snapshot()
	if snapshot == nil || a.searching || a.loading || a.err != nil || !snapshot.Roster.complete() {
		return nil
	}
	state := &viewState{shell: a.tab, poolExpanded: a.workspace.PoolExpanded, controls: a.controlsNow(ratios, ratioOrder), scrolls: a.scrollList()}
	for _, squad := range snapshot.Roster.Squads {
		if a.workspace.Expanded[squad.RoomID] {
			state.expanded = append(state.expanded, squad.RoomID)
		}
	}
	sort.Strings(state.expanded)
	state.expanded = compactStrings(state.expanded)
	if selected := a.workspace.Selected; selected != nil && snapshot.Roster.contains(*selected) {
		target := *selected
		state.selected = &target
	}
	return state
}

// controlsNow is Controls::capture: the view's retained controls.
func (a *boardApp) controlsNow(ratios map[string]uint16, ratioOrder []string) *viewControls {
	order := boardOrder{}
	if snapshot := a.snapshot(); snapshot != nil {
		order = boardOrder{agents: snapshot.Preferences.Sort, reversed: snapshot.Preferences.Reversed}
	}
	if a.workspace.order != nil {
		order = *a.workspace.order
	}
	if a.resize.ratios != nil {
		ratios, ratioOrder = a.resize.ratios, a.resize.order
	}
	if ratios == nil {
		ratios = map[string]uint16{}
	}
	return &viewControls{ratios: ratios, ratioOrder: ratioOrder, query: a.workspace.Query, quotaWindow: a.chart.quotaWindow,
		chartEach: a.chart.each, order: order,
		usageRows: append([]string(nil), a.chart.remembered...)}
}

// applyControls is Controls::apply.
func (a *boardApp) applyControls(c *viewControls) {
	a.resize = paneResize{ratios: c.ratios, order: c.ratioOrder}
	a.workspace.Query = c.query
	// Named views can carry legacy ranges, but only the global preference selects one.
	a.chart.quotaWindow = c.quotaWindow
	a.chart.restoreControls(a.chart.selection.rangeMinutes, c.chartEach)
	a.chart.remembered, a.chart.reservedRows = append([]string(nil), c.usageRows...), uint16(len(c.usageRows))
	order := c.order
	a.workspace.order = &order
}

// scrollList is every pane's offset, in pane order.
func (a *boardApp) scrollList() []paneOffset {
	var panes []Pane
	for pane := range a.scrolls {
		panes = append(panes, pane)
	}
	sort.Slice(panes, func(i, j int) bool { return panes[i] < panes[j] })
	var out []paneOffset
	for _, pane := range panes {
		out = append(out, paneOffset{pane, a.scrolls[pane]})
	}
	return out
}

func compactStrings(values []string) []string {
	var out []string
	for i, value := range values {
		if i == 0 || value != values[i-1] {
			out = append(out, value)
		}
	}
	return out
}

// restoreView applies a hint reconciled to the current roster
// (carry_view_hint, restore_pending); an explicit startup tab keeps its
// tab and the cold selection.
func (a *boardApp) restoreView(hint *viewState, explicitStartup bool) {
	roster := &a.snapshot().Roster
	a.workspace.Expanded = map[string]bool{}
	for _, id := range hint.expanded {
		for _, squad := range roster.Squads {
			if squad.RoomID == id {
				a.workspace.Expanded[id] = true
			}
		}
	}
	a.workspace.PoolExpanded = hint.poolExpanded
	if c := hint.controls; c != nil {
		a.applyControls(c)
	}
	for _, each := range hint.scrolls {
		a.scrolls[each.pane] = each.offset
	}
	if !explicitStartup {
		a.tab = hint.shell
		switch selected := hint.selected; {
		case selected != nil && roster.contains(*selected):
			target := *selected
			a.workspace.Selected = &target
		case selected == nil:
			// A proven-gone target has the cold default.
			a.workspace.Selected = nil
		}
	}
}

// viewSession owns the hint and its writer for one interactive board.
type viewSession struct {
	path            string
	hint            *viewState
	explicitStartup bool
	// Keep the saved ratios if navigation cancels the initial view hint.
	ratios     map[string]uint16
	ratioOrder []string
	latest     *viewState
	saved      *viewState
	attempted  time.Time
	queued     bool
}

func openViewSession(path string, explicitStartup, reset bool) *viewSession {
	if reset {
		_ = removeIfPresent(path)
	}
	saved := readViewState(path)
	session := &viewSession{path: path, hint: saved, saved: saved, latest: saved, explicitStartup: explicitStartup}
	if saved != nil && saved.controls != nil {
		session.ratios, session.ratioOrder = saved.controls.ratios, saved.controls.ratioOrder
	}
	return session
}

// tick restores a pending hint once a complete view exists, then offers
// the current view; the returned job publishes it on the lane.
func (s *viewSession) tick(a *boardApp, now time.Time) (LaneJob, bool) {
	current := a.captureView(s.ratios, s.ratioOrder)
	if current == nil {
		return LaneJob{}, false
	}
	if s.hint != nil {
		a.restoreView(s.hint, s.explicitStartup)
		s.hint = nil
		if current = a.captureView(s.ratios, s.ratioOrder); current == nil {
			return LaneJob{}, false
		}
	}
	s.latest = current
	if reflect.DeepEqual(s.latest, s.saved) || s.queued || !s.attempted.IsZero() && now.Sub(s.attempted) < viewStateEvery {
		return LaneJob{}, false
	}
	s.queued, s.attempted = true, now
	state, path := current, s.path
	return LaneJob{result: func(*Core) BoardEvent {
		bytes := state.bytes()
		var err error
		if bytes == nil {
			err = errInvalidViewState
		} else {
			err = cacheReplace(path, bytes)
		}
		return BoardEvent{unchanged: true, apply: func(*boardApp) {
			s.queued = false
			// A failure keeps the latest for a later bounded tick.
			if err == nil {
				s.saved = state
			}
		}}
	}}, true
}

// flush writes the latest view once more on exit, after the lanes joined.
func (s *viewSession) flush(a *boardApp) {
	if s.hint != nil {
		return
	}
	current := a.captureView(s.ratios, s.ratioOrder)
	if current == nil || reflect.DeepEqual(current, s.saved) {
		return
	}
	if bytes := current.bytes(); bytes != nil && cacheReplace(s.path, bytes) == nil {
		s.saved = current
	}
}

// navigated: a person moved before the hint applied; the hint is dropped.
func (s *viewSession) navigated() { s.hint = nil }
