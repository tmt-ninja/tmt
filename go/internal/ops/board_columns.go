package ops

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Agents list's column tracks and header (board/workspace/columns.rs,
// board/header_sort.rs).

type agentsField int

const (
	FieldAgent agentsField = iota
	FieldState
	FieldHeld
	FieldSession
	FieldActivity
	FieldTokens
)

func (f agentsField) caption() string {
	return [...]string{"SQUAD / AGENT", "STATE", "HELD", "HOST", "ACTIVITY 1h", "TOK 1h"}[f]
}

func (f agentsField) minimum() uint16 { return [...]uint16{18, 15, 5, 8, 12, 7}[f] }

type fieldSlot struct {
	field agentsField
	rect  tui.Rect
}

type noSources struct{}

func (noSources) Compile(string, string, map[string]*tui.Schema) (struct{}, error) {
	return struct{}{}, fmt.Errorf("columns use no sources")
}

func (noSources) Resolve(struct{}, map[string]any) (*string, error) {
	return nil, fmt.Errorf("columns use no sources")
}

type track struct {
	field      agentsField
	cells, gap uint16
	title      string
}

// solveTracks lays the tracks out through the TUI solver.
func solveTracks(width uint16, tracks []track) []fieldSlot {
	if width == 0 || len(tracks) == 0 {
		return nil
	}
	var markup strings.Builder
	markup.WriteString(`<tmt-view version="1"><tmt-row class="flex-row h-1">`)
	for index, track := range tracks {
		fmt.Fprintf(&markup, `<tmt-text id="c%d" class="w-%d shrink-0 truncate">%s</tmt-text>`, index, track.cells, track.title)
		if index+1 < len(tracks) {
			fmt.Fprintf(&markup, `<tmt-text class="w-%d shrink-0"> </tmt-text>`, track.gap)
		}
	}
	markup.WriteString(`</tmt-row></tmt-view>`)
	const file = "ops.workspace.columns.xml"
	element, err := tui.Parse(file, markup.String())
	if err != nil {
		panic(err)
	}
	schema := tui.ObjectSchema(map[string]tui.Schema{})
	template, err := tui.CompileTemplate[struct{}](file, element, &schema, noSources{})
	if err != nil {
		panic(err)
	}
	root, err := template.Materialize(file, map[string]any{}, noSources{})
	if err != nil {
		panic(err)
	}
	cells, err := tui.Layout(root, [2]uint16{width, 1}, tui.MeasureText)
	if err != nil {
		panic(err)
	}
	var slots []fieldSlot
	for index, track := range tracks {
		id := fmt.Sprintf("c%d", index)
		for _, cell := range cells {
			if ids := cell.Node.ID; len(ids) > 0 && ids[len(ids)-1] == id {
				rect := tui.NewRect(uint16(max(cell.Rect.X, 0)), 0, uint16(min(cell.Rect.Width, 65535)), 1).Intersect(tui.NewRect(0, 0, width, 1))
				slots = append(slots, fieldSlot{track.field, rect})
				break
			}
		}
	}
	return slots
}

// Agent columns depend only on the painted rectangle and label space.
// A wheel step changes the visible rows but keeps this layout intact.
type agentColumns struct {
	area   tui.Rect
	labels bool
	slots  []fieldSlot
}

func (c *agentColumns) layout(area tui.Rect, labels bool) []fieldSlot {
	if c.area != area || c.labels != labels {
		*c = agentColumns{area, labels, agentsSlots(area, labels)}
	}
	return c.slots
}

// agentsSlots are the list's tracks within inside.
func agentsSlots(inside tui.Rect, labels bool) []fieldSlot {
	width := inside.Width
	fields := []agentsField{FieldAgent, FieldState, FieldHeld, FieldSession, FieldActivity, FieldTokens}
	demand := func(fields []agentsField) uint16 {
		total := uint16(0)
		for _, field := range fields {
			total += field.minimum()
		}
		return total + uint16(max(len(fields)-1, 0))
	}
	const optionalAgentRoom = 8
	for _, optional := range []agentsField{FieldSession, FieldActivity} {
		if demand(fields)+min(optionalAgentRoom, 4) <= width {
			break
		}
		kept := fields[:0:0]
		for _, field := range fields {
			if field != optional {
				kept = append(kept, field)
			}
		}
		fields = kept
	}
	labelRoom := uint16(0)
	if labels {
		labelRoom = 4
	}
	nameWidth := min(FieldAgent.minimum(), width)
	stateWidth := min(FieldState.minimum(), satSub16(width, nameWidth+FieldHeld.minimum()+2))
	spare := satSub16(width, demand(fields))
	// On a tight split reserve a couple of cells for state until a
	// label actually needs those cells beside the name.
	nameExtra := min(spare, optionalAgentRoom)
	if !labels && spare <= optionalAgentRoom {
		nameExtra = satSub16(nameExtra, 2)
	}
	spare -= nameExtra
	nameFirst := min(spare, satSub16(21+labelRoom, nameWidth+nameExtra))
	nameWidth += nameFirst
	spare -= nameFirst
	stateExtra := min(spare, satSub16(20, stateWidth))
	stateWidth += stateExtra
	spare -= stateExtra
	nameLast := min(spare, satSub16(24+labelRoom+optionalAgentRoom, nameWidth+nameExtra))
	nameWidth += nameLast + nameExtra
	tracks := make([]track, len(fields))
	for index, field := range fields {
		cells := field.minimum()
		switch field {
		case FieldAgent:
			cells = nameWidth
		case FieldState:
			cells = stateWidth
		}
		tracks[index] = track{field, cells, 1, field.caption()}
	}
	slots := solveTracks(width, tracks)
	for index := range slots {
		slot := slots[index].rect
		slots[index].rect = tui.NewRect(satAdd16(inside.X, slot.X), inside.Y, slot.Width, 1).Intersect(inside)
	}
	return slots
}

func slotOf(slots []fieldSlot, field agentsField) (tui.Rect, bool) {
	for _, slot := range slots {
		if slot.field == field {
			return slot.rect, true
		}
	}
	return tui.Rect{}, false
}

type tokHeading struct {
	tokRange TokRange
	money    bool
}

func (h tokHeading) unit() string {
	if h.money {
		return "≈$"
	}
	return "TOK"
}

func (h tokHeading) caption() string { return h.tokRange.CaptionIn(h.money) }

func (a *boardApp) tokHeading() tokHeading {
	heading := tokHeading{tokRange: TokHour}
	if snapshot := a.snapshot(); snapshot != nil {
		heading = tokHeading{a.tokRange(), snapshot.Preferences.SavingsUnit == SavingsCost}
	}
	return heading
}

func (a *boardApp) order() boardOrder {
	if a.workspace.order != nil {
		return *a.workspace.order
	}
	if snapshot := a.snapshot(); snapshot != nil {
		return boardOrder{snapshot.Preferences.Sort, snapshot.Preferences.Reversed}
	}
	return boardOrder{}
}

// sortMark is the sorted header's direction; hover marks join with pointer input.
// headerControl is the Agents header part under the pointer (header_sort::Control).
type headerControl int

const (
	headerNone headerControl = iota
	headerSortName
	headerSortAttention
	headerUnit
	headerWindow
)

func sortControl(sort OpsSort) headerControl {
	if sort == SortName {
		return headerSortName
	}
	return headerSortAttention
}

// lit is a header part's style: the accent while hovered.
func (a *boardApp) lit(control headerControl, base tui.Style) tui.Style {
	if a.headerHover != headerNone && a.headerHover == control {
		return base.Patch(a.role(clistyle.RoleAccent))
	}
	return base
}

func (a *boardApp) sortMark(sort OpsSort) string {
	order := a.order()
	if order.agents != sort {
		if a.headerHover == sortControl(sort) {
			if a.asciiGlyphs {
				return "~"
			}
			return "↕"
		}
		return ""
	}
	ascending := (sort == SortName) != order.reversed
	switch {
	case ascending && a.asciiGlyphs:
		return "^"
	case ascending:
		return "↑"
	case a.asciiGlyphs:
		return "v"
	}
	return "↓"
}

// paintAgentsHeader paints the column captions.
func (a *boardApp) paintAgentsHeader(buffer *tui.Buffer, area tui.Rect, slots []fieldSlot) {
	if area.Height == 0 {
		return
	}
	base := a.role(clistyle.RoleMuted)
	tok := a.tokHeading()
	for _, slot := range slots {
		caption := slot.field.caption()
		align, style := clistyle.AlignLeft, base
		switch slot.field {
		case FieldActivity:
			caption = "ACTIVITY " + a.liveWindowLabel()
		case FieldTokens:
			unit, window := tok.unit(), tok.tokRange.Argument()
			width := clistyle.DisplayWidth(unit) + 1 + clistyle.DisplayWidth(window)
			if lead := int(slot.rect.Width) - width; lead >= 0 {
				spans := []tui.Span{tui.StyledSpan(strings.Repeat(" ", max(lead-1, 0)), base)}
				if lead > 0 {
					spans = append(spans, tui.StyledSpan(" ", base))
				}
				if a.headerHover == headerUnit {
					// The other unit may be a cell wider: it then takes the mark's cell.
					other := tokHeading{tokRange: tok.tokRange, money: !tok.money}.unit()
					pad := max(clistyle.DisplayWidth(unit)-clistyle.DisplayWidth(other), 0)
					if lead == 0 || clistyle.DisplayWidth(other) > clistyle.DisplayWidth(unit) {
						spans = spans[:1]
					}
					spans = append(spans, tui.StyledSpan(strings.Repeat(" ", pad)+other, a.lit(headerUnit, base)))
				} else {
					spans = append(spans, tui.StyledSpan(unit, base))
				}
				spans = append(spans, tui.StyledSpan(" ", base), tui.StyledSpan(window, a.lit(headerWindow, base)))
				tui.PaintLeft(buffer, slot.rect, tui.LineFromSpans(spans...))
				continue
			}
			caption, align = tok.caption(), clistyle.AlignRight
		case FieldAgent, FieldState:
			sort, lead := SortName, "  "
			if slot.field == FieldState {
				sort, lead = SortAttention, ""
			}
			caption = lead + caption
			if mark := a.sortMark(sort); mark != "" {
				caption += " " + mark
			}
			style = a.lit(sortControl(sort), base)
		}
		tui.PaintLeft(buffer, slot.rect, tui.StyledLine(tui.FitLine(caption, slot.rect.Width, tui.TruncateFlow(), align), style))
	}
}
