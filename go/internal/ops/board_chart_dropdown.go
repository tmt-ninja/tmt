package ops

import (
	"strconv"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Usage band's Range and Time-per-bar dropdowns (chart/host/dropdown.rs)
// on the board menu surface's dropdown presentation (menu_surface.rs).
// Opening, keys and pointer choices join with the input port; this keeps
// the open dropdown's entries and draws them.

type chartFocus int

const (
	chartFocusRange chartFocus = iota
	chartFocusEach
)

// menuEntry is one menu row: its key column, label and whether it is
// unavailable, with the reason the footer gives.
type menuEntry struct {
	key, label  string
	unavailable *string
}

type chartTarget struct {
	rangeMinutes uint32
	each         *chartEachSetting
}

type chartDropdown struct {
	focus    chartFocus
	selected int
	targets  []chartTarget
	entries  []menuEntry
	hint     *string
	list     tui.ListState
}

func newChartDropdown(chart *usageChart, focus chartFocus) *chartDropdown {
	dropdown := &chartDropdown{focus: focus}
	if focus == chartFocusRange {
		for _, minutes := range chartRange {
			dropdown.targets = append(dropdown.targets, chartTarget{rangeMinutes: minutes})
		}
	} else {
		dropdown.targets = append(dropdown.targets, chartTarget{each: ptr(chartEachSetting(0))})
		for _, each := range eachChoices(chart.selection.rangeMinutes) {
			dropdown.targets = append(dropdown.targets, chartTarget{each: ptr(chartEachSetting(each))})
		}
	}
	for index, target := range dropdown.targets {
		current := target.each == nil && target.rangeMinutes == chart.selection.rangeMinutes ||
			target.each != nil && *target.each == chart.each
		if current {
			dropdown.selected = index
		}
		entry := menuEntry{}
		if current {
			entry.key = "✓"
		}
		switch {
		case target.each == nil:
			entry.label = chartRangeLabel(target.rangeMinutes)
		case *target.each == 0:
			entry.label = "Automatic (" + chartInterval_(chartEachSetting(0).resolve(chart.selection.rangeMinutes, chart.viewport).eachMinutes) + " per bar)"
		default:
			n := uint32(*target.each)
			entry.label = chartInterval_(n) + " per bar"
			if !(chartSelection{n, chart.selection.rangeMinutes}).validate() {
				for _, minimum := range eachChoices(chart.selection.rangeMinutes) {
					if chart.selection.rangeMinutes/minimum <= rollupMaxBars {
						entry.unavailable = ptr(chartRangeLabel(chart.selection.rangeMinutes) + " needs at least " + chartInterval_(minimum) + " per bar")
						break
					}
				}
			}
		}
		dropdown.entries = append(dropdown.entries, entry)
	}
	return dropdown
}

// hintFor shows an unavailable entry's reason in the footer.
func (d *chartDropdown) hintFor(index int) {
	d.hint = nil
	if index >= 0 && index < len(d.entries) {
		d.hint = d.entries[index].unavailable
	}
}

const (
	dropdownFile   = "squad.menu.xml"
	dropdownMarkup = `<tmt-view version="1" class="w-full"><tmt-list id="choices" bind="$.rows" empty=""><tmt-row class="flex-row gap-0 h-1"><tmt-cell bind="row.key" class="w-3 shrink-0" token="muted"/><tmt-cell bind="row.label" class="truncate"/></tmt-row></tmt-list></tmt-view>`
)

var dropdownTemplate = sync.OnceValue(func() *tui.Table[struct{}] {
	parsed, err := tui.Parse(dropdownFile, dropdownMarkup)
	if err != nil {
		panic("embedded dropdown markup: " + err.Error())
	}
	schema := pickerSchema([]string{"key", "cursor", "label"}, nil)
	table, err := tui.CompileCollection[struct{}](dropdownFile, parsed, &schema, pickerData{})
	if err != nil {
		panic("embedded dropdown schema: " + err.Error())
	}
	return table
})

// menuArea places a menu below its anchor, or above when there is more room.
func menuArea(screen, anchor tui.Rect, desired uint16) *tui.Rect {
	if anchor.Intersect(screen) != anchor {
		return nil
	}
	below := satSub16(screen.Bottom(), anchor.Bottom())
	above := satSub16(anchor.Y, screen.Y)
	available, down := below, true
	if !(below >= desired || below >= above) {
		available, down = above, false
	}
	height := min(desired, available)
	if height < 5 {
		return nil
	}
	width := min(screen.Width, 48)
	y := anchor.Bottom()
	if !down {
		y = anchor.Y - height
	}
	area := tui.NewRect(min(anchor.X, satSub16(screen.Right(), width)), y, width, height)
	return &area
}

// renderChartControls paints the open dropdown under its trigger.
func (a *boardApp) renderChartControls(buffer *tui.Buffer) {
	d := a.chart.dropdown
	if d == nil {
		return
	}
	screen := buffer.Area
	usable := tui.NewRect(screen.X, screen.Y, screen.Width, satSub16(screen.Height, 1))
	width := 18
	for _, entry := range d.entries {
		width = max(width, clistyle.DisplayWidth(entry.label)+3)
	}
	trigger := "range"
	label := "Range"
	if d.focus == chartFocusEach {
		trigger, label = "each", "Time per bar"
	}
	anchor, ok := a.chart.controlHits[trigger]
	if !ok {
		anchor = a.chart.controlHits["controls"]
	}
	area := tui.NewRect(anchor.X, usable.Y, uint16(min(width, 65535)), min(usable.Height, uint16(len(d.entries))))
	if placed := menuArea(usable, anchor, uint16(len(d.entries))); placed != nil {
		area = *placed
	}
	area.Width = min(satSub16(screen.Width, 2), uint16(min(width, 65535)))
	area.X = min(anchor.X, satSub16(screen.Right(), area.Width+1))
	footer := label + " · ↑↓ choose · Enter apply · Esc close"
	if d.hint != nil {
		footer = *d.hint
	}
	tui.PaintLeft(buffer, tui.NewRect(screen.X, satSub16(screen.Bottom(), 1), screen.Width, 1), tui.StyledLine(fit(footer, int(screen.Width)), a.role(clistyle.RoleMuted)))
	// The menu surface's dropdown presentation.
	var rows []any
	var listRows []tui.ListRow
	for index, entry := range d.entries {
		id := "entry-" + strconv.Itoa(index)
		listRows = append(listRows, tui.ListRow{ID: id})
		rows = append(rows, map[string]any{"id": id, "disabled": entry.unavailable != nil, "key": " " + entry.key, "cursor": "", "label": entry.label})
	}
	if err := d.list.Reconcile(listRows); err != nil {
		panic(err)
	}
	d.list.Select("entry-" + strconv.Itoa(d.selected))
	for index, row := range rows {
		if selected, _ := d.list.Selected(); selected == "entry-"+strconv.Itoa(index) {
			row.(map[string]any)["cursor"] = "›"
		}
	}
	scene, err := dropdownTemplate().Materialize(dropdownFile, map[string]any{"rows": rows, "query": "", "footer": "Enter runs · Esc closes", "status": "", "notes": []any{}}, pickerData{})
	if err != nil {
		panic("projected dropdown choices: " + err.Error())
	}
	look := a.look
	if _, err := tui.RenderCollection(scene, &d.list, area, buffer, tui.RenderStyle{Theme: look.Theme, Depth: look.Depth}, func(role clistyle.Role) tui.Style {
		style := look.selection().Patch(look.rowSpan(true, look.role(role), false))
		if look.Depth == clistyle.NoColor {
			style = style.WithModifier(tui.ModifierBold)
		}
		return style
	}); err != nil {
		panic("admitted dropdown list: " + err.Error())
	}
	// Collection paint owns text and selection; the popup's idle fill
	// goes under every cell that kept the default background.
	idle := inputFieldStyle(look, false)
	fill := tui.NewStyle()
	if idle.HasBg {
		fill = fill.WithBg(idle.Bg)
	}
	fill = fill.WithModifier(idle.AddModifier)
	visible := area.Intersect(buffer.Area)
	for y := visible.Y; y < visible.Bottom(); y++ {
		for x := visible.X; x < visible.Right(); x++ {
			if cell := buffer.At(x, y); cell.Bg == tui.ResetColor {
				cell.SetStyle(fill)
			}
		}
	}
}
