package ops

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The board's pane arrangement (config.rs Board, split.rs, view.rs presets).

// Pane is one board pane; the order is Rust's enum order.
type Pane int

const (
	PaneRows Pane = iota
	PaneNotes
	PaneDetail
	PaneReplies
)

var paneTitles = [...]string{"rows", "notes", "detail", "replies"}

func (p Pane) Title() string { return paneTitles[p] }

func parsePane(value any) (Pane, bool) {
	name, _ := value.(string)
	for index, title := range paneTitles {
		if name == title {
			return Pane(index), true
		}
	}
	return 0, false
}

type BoardMode int

const (
	BoardSplit BoardMode = iota
	BoardTabs
)

type Direction int

const (
	LeftRight Direction = iota
	TopBottom
)

func (d Direction) name() string {
	if d == LeftRight {
		return "left-right"
	}
	return "top-bottom"
}

// SplitSize is a percentage or, when Grow, a grow share.
type SplitSize struct {
	Grow  bool
	Value uint16
}

// Split is one pane or a group of sized children.
type Split struct {
	Pane      *Pane
	Direction Direction
	Children  []SplitChild
}

type SplitChild struct {
	Size  SplitSize
	Split Split
}

func simpleSplit(direction Direction, panes []Pane, sizes []uint16) Split {
	split := Split{Direction: direction}
	for i := 0; i < len(panes) && i < len(sizes); i++ {
		pane := panes[i]
		split.Children = append(split.Children, SplitChild{SplitSize{Value: sizes[i]}, Split{Pane: &pane}})
	}
	return split
}

// Panes lists every pane in order.
func (s Split) Panes() []Pane {
	if s.Pane != nil {
		return []Pane{*s.Pane}
	}
	var panes []Pane
	for _, child := range s.Children {
		panes = append(panes, child.Split.Panes()...)
	}
	return panes
}

// Value is the split as the settings document shows it.
func (s Split) Value() any {
	if s.Pane != nil {
		return s.Pane.Title()
	}
	sizes, panes := []any{}, []any{}
	for _, child := range s.Children {
		if child.Size.Grow {
			sizes = append(sizes, strconv.Itoa(int(child.Size.Value))+"fr")
		} else {
			sizes = append(sizes, Num(int64(child.Size.Value)))
		}
		panes = append(panes, child.Split.Value())
	}
	return Obj("direction", s.Direction.name(), "sizes", sizes, "panes", panes)
}

const splitMaxDepth = 3

// readSplit reads a nested layout table.
func readSplit(item any, place string) (Split, *SquadError) {
	table, ok := TableLike(item)
	if !ok {
		return Split{}, invalidConfig("`" + place + "` must be a table.")
	}
	split, err := splitGroup(table, place, 1)
	if err != nil {
		return Split{}, err
	}
	panes := split.Panes()
	if !containsPane(panes, PaneRows) {
		return Split{}, invalidConfig("`" + place + "` must include rows.")
	}
	for index, pane := range panes {
		if containsPane(panes[:index], pane) {
			return Split{}, invalidConfig("`" + place + "` lists " + pane.Title() + " twice.")
		}
	}
	return split, nil
}

func containsPane(panes []Pane, pane Pane) bool {
	for _, p := range panes {
		if p == pane {
			return true
		}
	}
	return false
}

func splitGroup(table *TOMLTable, place string, depth int) (Split, *SquadError) {
	if depth > splitMaxDepth {
		return Split{}, invalidConfig(fmt.Sprintf("`%s` nests deeper than %d levels.", place, splitMaxDepth))
	}
	for _, key := range table.Keys() {
		if key != "direction" && key != "sizes" && key != "panes" {
			return Split{}, invalidConfig("`" + place + "." + key + "` is not a layout setting.")
		}
	}
	var direction Direction
	switch table.Get("direction") {
	case "left-right":
		direction = LeftRight
	case "top-bottom":
		direction = TopBottom
	default:
		return Split{}, invalidConfig("`" + place + ".direction` must be left-right or top-bottom.")
	}
	entries, ok := table.Get("panes").([]any)
	if !ok || len(entries) == 0 {
		return Split{}, invalidConfig("`" + place + ".panes` must list at least one pane.")
	}
	children := make([]Split, len(entries))
	for index, entry := range entries {
		child, err := splitChild(entry, fmt.Sprintf("%s.panes[%d]", place, index), depth)
		if err != nil {
			return Split{}, err
		}
		children[index] = child
	}
	sizes := make([]SplitSize, len(children))
	if given := table.Get("sizes"); given == nil {
		// Unsized panes share the split equally.
		for i := range sizes {
			sizes[i] = SplitSize{Grow: true, Value: 1}
		}
	} else {
		list, ok := given.([]any)
		if !ok || len(list) != len(children) {
			return Split{}, invalidConfig("`" + place + ".sizes` needs one size per pane.")
		}
		for index, size := range list {
			read, err := readSplitSize(size, fmt.Sprintf("%s.sizes[%d]", place, index))
			if err != nil {
				return Split{}, err
			}
			sizes[index] = read
		}
	}
	percent, allPercent := 0, true
	for _, size := range sizes {
		if size.Grow {
			allPercent = false
		} else {
			percent += int(size.Value)
		}
	}
	if percent > 100 || allPercent && percent != 100 {
		return Split{}, invalidConfig("`" + place + ".sizes` percentages must total 100, or at most 100 with grow shares.")
	}
	split := Split{Direction: direction}
	for index, child := range children {
		split.Children = append(split.Children, SplitChild{sizes[index], child})
	}
	return split, nil
}

func splitChild(entry any, place string, depth int) (Split, *SquadError) {
	if name, ok := entry.(string); ok {
		pane, ok := parsePane(name)
		if !ok {
			return Split{}, invalidConfig("`" + place + "` must be rows, notes, detail, replies or a split.")
		}
		return Split{Pane: &pane}, nil
	}
	table, ok := entry.(*TOMLTable)
	if !ok || !table.Inline {
		return Split{}, invalidConfig("`" + place + "` must be rows, notes, detail, replies or a split.")
	}
	return splitGroup(table, place, depth+1)
}

func readSplitSize(size any, place string) (SplitSize, *SquadError) {
	if percent, ok := size.(int64); ok {
		if percent < 10 || percent > 100 {
			return SplitSize{}, invalidConfig("`" + place + "` must be 10-100 percent.")
		}
		return SplitSize{Value: uint16(percent)}, nil
	}
	table, ok := size.(*TOMLTable)
	if !ok || !table.Inline {
		return SplitSize{}, invalidConfig("`" + place + "` must be a percentage or { grow = n }.")
	}
	var share *uint16
	for _, key := range table.Keys() {
		if key != "grow" {
			return SplitSize{}, invalidConfig("`" + place + "." + key + "` is not a size setting.")
		}
		value, ok := table.Get("grow").(int64)
		if !ok || value < 1 || value > 100 {
			return SplitSize{}, invalidConfig("`" + place + ".grow` must be 1-100.")
		}
		read := uint16(value)
		share = &read
	}
	if share == nil {
		return SplitSize{}, invalidConfig("`" + place + "` must be a percentage or { grow = n }.")
	}
	return SplitSize{Grow: true, Value: *share}, nil
}

// FoldBelow folds panes when the board is narrower than Width.
type FoldBelow struct {
	Width uint16
	Panes []Pane
}

// Board is [squad.<name>.board]: which panes show and how they sit.
type Board struct {
	// Members is the shared boxed member list.
	Members   bool
	Mode      BoardMode
	Panes     []Pane
	Split     Split
	Collapsed []Pane
	FoldBelow *FoldBelow
}

func simpleBoard(mode BoardMode, direction Direction, panes []Pane, sizes []uint16) Board {
	return Board{Mode: mode, Split: simpleSplit(direction, panes, sizes), Panes: panes, Collapsed: []Pane{}}
}

func paneTitlesOf(panes []Pane) []any {
	titles := []any{}
	for _, pane := range panes {
		titles = append(titles, pane.Title())
	}
	return titles
}

func (b *Board) readPanes(item any, place string) ([]Pane, *SquadError) {
	names, ok := item.([]any)
	if !ok {
		return nil, invalidConfig("`" + place + "` must list panes.")
	}
	panes := []Pane{}
	for index, name := range names {
		pane, ok := parsePane(name)
		if !ok {
			return nil, invalidConfig(fmt.Sprintf("`%s[%d]` must be rows, notes, detail or replies.", place, index))
		}
		if !containsPane(b.Panes, pane) {
			return nil, invalidConfig(fmt.Sprintf("`%s[%d]` names %s which is not on this board.", place, index, pane.Title()))
		}
		if containsPane(panes, pane) {
			return nil, invalidConfig("`" + place + "` lists " + pane.Title() + " twice.")
		}
		panes = append(panes, pane)
	}
	sort.Slice(panes, func(i, j int) bool { return panes[i] < panes[j] })
	return panes, nil
}

func (b *Board) readCollapsed(item any, place string) *SquadError {
	if item == nil {
		return nil
	}
	place += ".collapsed"
	if b.Mode != BoardSplit {
		return invalidConfig("`" + place + "` applies to split mode only.")
	}
	panes, err := b.readPanes(item, place)
	if err == nil {
		b.Collapsed = panes
	}
	return err
}

func (b *Board) readFoldBelow(item any, place string) *SquadError {
	if item == nil {
		return nil
	}
	place += ".fold_below"
	if b.Mode != BoardSplit {
		return invalidConfig("`" + place + "` applies to split mode only.")
	}
	table, ok := TableLike(item)
	if !ok {
		return invalidConfig("`" + place + "` must be a table.")
	}
	for _, key := range table.Keys() {
		if key != "width" && key != "panes" {
			return invalidConfig("`" + place + "." + key + "` is not a fold setting.")
		}
	}
	width, ok := table.Get("width").(int64)
	if !ok || width < 1 || width > 1000 {
		return invalidConfig("`" + place + ".width` must be an integer from 1 to 1000.")
	}
	panes, err := b.readPanes(table.Get("panes"), place+".panes")
	if err != nil {
		return err
	}
	b.FoldBelow = &FoldBelow{uint16(width), panes}
	return nil
}

func boardFromSettings(table *TOMLTable, place string) (Board, *SquadError) {
	split, err := readSplit(table.Get("layout"), place+".layout")
	if err != nil {
		return Board{}, err
	}
	board := Board{Mode: BoardSplit, Panes: split.Panes(), Split: split, Collapsed: []Pane{}}
	if err := board.readCollapsed(table.Get("collapsed"), place); err != nil {
		return Board{}, err
	}
	return board, board.readFoldBelow(table.Get("fold_below"), place)
}

// ViewName is a factory view.
type ViewName string

const (
	ViewMembers ViewName = "members"
	ViewTeam    ViewName = "team"
	ViewFocus   ViewName = "focus"
	ViewNotes   ViewName = "notes"
	ViewDetail  ViewName = "detail"
	ViewWide    ViewName = "wide"
)

var allViews = []ViewName{ViewMembers, ViewTeam, ViewFocus, ViewNotes, ViewDetail, ViewWide}

func (v ViewName) Description() string {
	return map[ViewName]string{
		ViewMembers: "boxed members, inline detail and lead notes",
		ViewTeam:    "previous side panes: detail, replies and notes",
		ViewFocus:   "rows only",
		ViewNotes:   "read the lead's notes",
		ViewDetail:  "one member up close",
		ViewWide:    "three columns, 180+",
	}[v]
}

const factoryViews = `
[members]
layout = { direction = "top-bottom", sizes = [60, 40], panes = ["rows", "notes"] }
[team]
fold_below = { width = 100, panes = ["detail", "replies"] }
layout = { direction = "top-bottom", sizes = [60, 40], panes = [{ direction = "left-right", sizes = [62, 38], panes = ["rows", { direction = "top-bottom", sizes = [50, 50], panes = ["detail", "replies"] }] }, "notes"] }
[focus]
layout = { direction = "top-bottom", sizes = [70, 10, 10, 10], panes = ["rows", "detail", "replies", "notes"] }
collapsed = ["detail", "replies", "notes"]
[notes]
layout = { direction = "top-bottom", sizes = [80, 10, 10], panes = [{ direction = "left-right", sizes = [35, 65], panes = ["rows", "notes"] }, "detail", "replies"] }
collapsed = ["detail", "replies"]
[detail]
layout = { direction = "top-bottom", sizes = [90, 10], panes = [{ direction = "top-bottom", sizes = [35, 65], panes = ["rows", { direction = "left-right", sizes = [50, 50], panes = ["detail", "replies"] }] }, "notes"] }
collapsed = ["notes"]
fold_below = { width = 100, panes = ["replies"] }
[wide]
layout = { direction = "left-right", sizes = [40, 30, 30], panes = ["rows", { direction = "top-bottom", sizes = [50, 50], panes = ["detail", "replies"] }, "notes"] }
fold_below = { width = 180, panes = ["detail", "replies"] }
`

// Settings is the factory view's table.
func (v ViewName) Settings() *TOMLTable {
	document, err := ParseTOML(factoryViews)
	if err != nil {
		panic("factory views are valid TOML")
	}
	table, _ := TableLike(document.Get(string(v)))
	return table
}

func factoryBoard(view ViewName) Board {
	board, err := boardFromSettings(view.Settings(), string(view))
	if err != nil {
		panic("factory view is valid")
	}
	board.Members = view == ViewMembers
	return board
}

func presetBoard(layout Layout) Board {
	switch layout {
	case LayoutTeam:
		return factoryBoard(ViewTeam)
	case LayoutCrew:
		return simpleBoard(BoardSplit, LeftRight, []Pane{PaneRows, PaneNotes}, []uint16{60, 40})
	case LayoutPrQueue:
		return simpleBoard(BoardSplit, TopBottom, []Pane{PaneRows, PaneDetail}, []uint16{70, 30})
	}
	return simpleBoard(BoardSplit, LeftRight, []Pane{PaneRows}, []uint16{100})
}

// CustomBoard reports a hand-written board layout or panes.
func (c *Config) CustomBoard(squad string) (bool, *SquadError) {
	table, err := c.squadTable(squad)
	if err != nil {
		return false, err
	}
	board, ok := TableLike(table.Get("board"))
	return ok && (board.Get("layout") != nil || board.Get("panes") != nil), nil
}

// ViewSource is the effective view ("" when none) and where it came from.
func (c *Config) ViewSource(squad string) (ViewName, string, *SquadError) {
	global, err := c.viewSetting("", false)
	if err != nil {
		return "", "", err
	}
	own, err := c.viewSetting(squad, true)
	if err != nil {
		return "", "", err
	}
	custom, err := c.CustomBoard(squad)
	if err != nil {
		return "", "", err
	}
	switch {
	case custom:
		return "", "custom", nil
	case own != "":
		return ViewName(own), "squad", nil
	case global != "":
		return ViewName(global), "board", nil
	}
	layout, err := c.Layout(squad)
	if err != nil {
		return "", "", err
	}
	table, _ := c.squadTable(squad)
	if layout != LayoutTeam {
		if board, ok := TableLike(table.Get("board")); ok && (board.Get("direction") != nil || board.Get("sizes") != nil) {
			return "", "layout", nil
		}
	}
	return ViewMembers, "default", nil
}

var boardKeys = []string{"mode", "direction", "panes", "sizes", "layout", "refresh", "collapsed", "fold_below", "token_rate", "tok", "view", "hidden_columns", "ask_lead"}

// Board is the squad's resolved board arrangement.
func (c *Config) Board(squad string) (Board, *SquadError) {
	layout, err := c.Layout(squad)
	if err != nil {
		return Board{}, err
	}
	view, _, err := c.ViewSource(squad)
	if err != nil {
		return Board{}, err
	}
	preset := presetBoard(layout)
	if view != "" {
		preset = factoryBoard(view)
	}
	place := "squad." + squad + ".board"
	own, err := c.squadTable(squad)
	if err != nil {
		return Board{}, err
	}
	item := own.Get("board")
	if item == nil {
		return preset, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return Board{}, invalidConfig("`" + place + "` must be a table.")
	}
	for _, key := range table.Keys() {
		if !containsString(boardKeys, key) {
			return Board{}, invalidConfig("`" + place + "." + key + "` is not a board setting.")
		}
	}
	mode := preset.Mode
	if value := table.Get("mode"); value != nil {
		switch value {
		case "split":
			mode = BoardSplit
		case "tabs":
			mode = BoardTabs
		default:
			return Board{}, invalidConfig("`" + place + ".mode` must be split or tabs.")
		}
	}
	finish := func(board Board) (Board, *SquadError) {
		if err := board.readCollapsed(table.Get("collapsed"), place); err != nil {
			return Board{}, err
		}
		if err := board.readFoldBelow(table.Get("fold_below"), place); err != nil {
			return Board{}, err
		}
		return board, nil
	}
	// The full form is a nested split; the one-level keys are its simple
	// form, so the two never mix.
	if layoutItem := table.Get("layout"); layoutItem != nil {
		for _, key := range []string{"direction", "panes", "sizes"} {
			if table.Get(key) != nil {
				return Board{}, invalidConfig("`" + place + "` sets both `layout` and `" + key + "`; keep `layout`.")
			}
		}
		if mode == BoardTabs {
			return Board{}, invalidConfig("`" + place + ".layout` applies to split mode only.")
		}
		split, err := readSplit(layoutItem, place+".layout")
		if err != nil {
			return Board{}, err
		}
		return finish(Board{Mode: mode, Panes: split.Panes(), Split: split, Collapsed: []Pane{}})
	}
	if (layout == LayoutTeam || view != "") && table.Get("panes") == nil {
		for _, key := range []string{"direction", "sizes"} {
			if table.Get(key) != nil {
				return Board{}, invalidConfig("`" + place + "." + key + "` cannot partially override the resolved arrangement; set `" + place + ".layout` or `" + place + ".panes`.")
			}
		}
		board := preset
		board.Mode = mode
		if mode == BoardTabs {
			board.FoldBelow = nil
			board.Collapsed = []Pane{}
		}
		return finish(board)
	}
	direction, panes := LeftRight, append([]Pane(nil), preset.Panes...)
	sizes := []uint16{100}
	if preset.Split.Pane == nil {
		direction, sizes = preset.Split.Direction, nil
		for _, child := range preset.Split.Children {
			if child.Size.Grow {
				sizes = append(sizes, 0)
			} else {
				sizes = append(sizes, child.Size.Value)
			}
		}
	}
	switch value := table.Get("direction"); value {
	case nil:
	case "left-right":
		direction = LeftRight
	case "top-bottom":
		direction = TopBottom
	default:
		return Board{}, invalidConfig("`" + place + ".direction` must be left-right or top-bottom.")
	}
	panesSet := table.Get("panes") != nil
	if panesSet {
		names, ok := table.Get("panes").([]any)
		if !ok {
			return Board{}, invalidConfig("`" + place + ".panes` must list panes.")
		}
		chosen := []Pane{}
		for _, name := range names {
			pane, ok := parsePane(name)
			if !ok {
				return Board{}, invalidConfig("`" + place + ".panes` entries are rows, notes, detail or replies.")
			}
			if containsPane(chosen, pane) {
				return Board{}, invalidConfig("`" + place + ".panes` lists " + pane.Title() + " twice.")
			}
			chosen = append(chosen, pane)
		}
		if !containsPane(chosen, PaneRows) {
			return Board{}, invalidConfig("`" + place + ".panes` must include rows.")
		}
		panes = chosen
	}
	given := table.Get("sizes")
	switch {
	case given != nil && mode == BoardTabs:
		return Board{}, invalidConfig("`" + place + ".sizes` applies to split mode only.")
	case given != nil:
		list, ok := given.([]any)
		if !ok {
			return Board{}, invalidConfig("`" + place + ".sizes` must list percentages.")
		}
		sizes = nil
		for _, size := range list {
			value, ok := size.(int64)
			if !ok || value < 10 || value > 100 {
				return Board{}, invalidConfig("`" + place + ".sizes` entries must be 10-100.")
			}
			sizes = append(sizes, uint16(value))
		}
	case panesSet:
		// Changed panes without sizes share the width equally.
		share := uint16(100 / len(panes))
		sizes = make([]uint16, len(panes))
		for i := range sizes {
			sizes[i] = share
		}
		sizes[len(sizes)-1] += 100 - share*uint16(len(panes))
	}
	total := 0
	for _, size := range sizes {
		total += int(size)
	}
	if mode == BoardSplit && (len(sizes) != len(panes) || total != 100) {
		return Board{}, invalidConfig("`" + place + ".sizes` needs one percentage per pane, summing to 100.")
	}
	// In tabs mode the lead's full notes always get their own tab.
	if mode == BoardTabs && !containsPane(panes, PaneNotes) {
		panes = append(panes, PaneNotes)
		sizes = append(sizes, 0)
	}
	return finish(simpleBoard(mode, direction, panes, sizes))
}

// configSource is path's dotted name when the document sets it.
func (c *Config) configSource(path []string, fallback string) string {
	var item any = c.document
	for _, key := range path {
		table, ok := TableLike(item)
		if !ok {
			return fallback
		}
		if item = table.Get(key); item == nil {
			return fallback
		}
	}
	return strings.Join(path, ".")
}

// BoardSetting is the board and each arrangement key's source.
func (c *Config) BoardSetting(squad string) (Board, map[string]string, *SquadError) {
	board, err := c.Board(squad)
	if err != nil {
		return Board{}, nil, err
	}
	layout, _ := c.Layout(squad)
	preset := "preset:" + string(layout)
	_, source, _ := c.ViewSource(squad)
	arrangement := map[string]string{
		"custom": "squad." + squad + ".board", "squad": "squad." + squad + ".board.view",
		"board": "board.view", "default": "default:members",
	}[source]
	if arrangement == "" {
		arrangement = preset
	}
	at := func(key string) []string { return []string{"squad", squad, "board", key} }
	set := func(key string) bool { return c.configSource(at(key), "") != "" }
	sources := map[string]string{"view": arrangement}
	for _, name := range []string{"mode", "layout", "panes", "collapsed", "fold_below", "direction", "sizes"} {
		fallback := arrangement
		if source == "custom" {
			switch name {
			case "mode", "direction":
				fallback = preset
			case "collapsed":
				fallback = "default:[]"
			case "fold_below":
				fallback = "default:none"
			}
		}
		switch {
		case name == "layout" && (set("direction") || set("panes") || set("sizes")):
			sources[name] = "squad." + squad + ".board (simple split over " + preset + ")"
		case (name == "panes" || name == "direction" || name == "sizes") && set("layout"):
			sources[name] = "squad." + squad + ".board.layout"
		case name == "sizes" && !set("sizes") && set("panes"):
			sources[name] = "squad." + squad + ".board.panes (equal shares)"
		default:
			sources[name] = c.configSource(at(name), fallback)
		}
	}
	return board, sources, nil
}
