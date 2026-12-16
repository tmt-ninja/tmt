package ops

import (
	"errors"
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// ChipGroup (board/chip_group.rs): admitted options laid out from markup,
// each actionable one painted as a board button.

type chipChoice struct {
	id, text, gap                          string
	actionable, selected, disabled, cursor bool
}

type chipGroup struct {
	label   string
	choices []chipChoice
}

const (
	chipFile   = "ops.board.chip-group.xml"
	chipMarkup = `<tmt-view version="1" class="w-full"><tmt-repeat each="$.rows" as="row"><tmt-row class="h-1 w-full"><tmt-text bind="row.label" class="shrink-0"/><tmt-repeat each="row.options" as="option"><tmt-text id-bind="option.id" bind="option.text" class="shrink-0"/><tmt-text bind="option.gap" class="shrink-0"/></tmt-repeat></tmt-row></tmt-repeat></tmt-view>`
)

type chipValues struct{}

func (chipValues) Compile(string, string, map[string]*tui.Schema) (struct{}, error) {
	return struct{}{}, errors.New("controls use bound values only")
}

func (chipValues) Resolve(struct{}, map[string]any) (*string, error) {
	return nil, errors.New("controls use bound values only")
}

var chipTemplate = sync.OnceValue(func() *tui.Template[struct{}] {
	option := tui.ObjectSchema(map[string]tui.Schema{"id": tui.StableIDSchema(), "text": tui.ScalarSchema(), "gap": tui.ScalarSchema()})
	row := tui.ObjectSchema(map[string]tui.Schema{"label": tui.ScalarSchema(), "options": tui.CollectionSchema(option)})
	schema := tui.ObjectSchema(map[string]tui.Schema{"rows": tui.CollectionSchema(row)})
	element, err := tui.Parse(chipFile, chipMarkup)
	if err != nil {
		panic(err)
	}
	template, err := tui.CompileTemplate[struct{}](chipFile, element, &schema, chipValues{})
	if err != nil {
		panic(err)
	}
	return template
})

type chipHit struct {
	area tui.Rect
	id   string
}

type chipLayout struct {
	width, height uint16
	choices       []chipChoice
	cells         []tui.LayoutCell
}

func layoutChips(area tui.Rect, groups []chipGroup) chipLayout {
	var rows []any
	var choices []chipChoice
	for _, group := range groups {
		var options []any
		for _, choice := range group.choices {
			options = append(options, map[string]any{"id": choice.id, "text": choice.text, "gap": choice.gap})
			choices = append(choices, choice)
		}
		rows = append(rows, map[string]any{"label": group.label, "options": options})
	}
	node, err := chipTemplate().Materialize(chipFile, map[string]any{"rows": rows}, chipValues{})
	if err != nil {
		panic(err)
	}
	cells, err := tui.Layout(node, [2]uint16{area.Width, area.Height}, tui.MeasureText)
	if err != nil {
		panic(err)
	}
	return chipLayout{area.Width, area.Height, choices, cells}
}

// owned marks an overlay's own controls, which stay live while it is open.
func (a *boardApp) paintChips(buffer *tui.Buffer, area tui.Rect, groups []chipGroup, idle tui.Style, owned ...bool) []chipHit {
	return a.paintChipLayout(buffer, area, layoutChips(area, groups), idle, len(owned) > 0 && owned[0])
}

func (a *boardApp) paintChipLayout(buffer *tui.Buffer, area tui.Rect, layout chipLayout, idle tui.Style, owned bool) []chipHit {
	active := owned || !a.modalOpen() && !a.searching
	cells, choices := layout.cells, layout.choices
	var hits []chipHit
	for _, cell := range cells {
		if cell.Node.Text == nil || cell.Rect.X < 0 || cell.Rect.Y < 0 {
			continue
		}
		value := *cell.Node.Text
		rect := tui.NewRect(satAdd16(area.X, uint16(cell.Rect.X)), satAdd16(area.Y, uint16(cell.Rect.Y)), uint16(cell.Rect.Width), uint16(cell.Rect.Height)).
			Intersect(area).Intersect(buffer.Area)
		var choice *chipChoice
		if ids := cell.Node.ID; len(ids) > 0 {
			for index := range choices {
				if choices[index].id == ids[len(ids)-1] {
					choice = &choices[index]
					break
				}
			}
		}
		if choice == nil || !choice.actionable {
			tui.PaintLeft(buffer, rect, tui.StyledLine(value, a.role(clistyle.RoleMuted)))
			continue
		}
		if cell.Cut {
			continue
		}
		label := value
		if trimmed, ok := strings.CutPrefix(value, " "); ok {
			if inner, ok := strings.CutSuffix(trimmed, " "); ok {
				label = inner
			}
		}
		button := tui.SecondaryButton(label).WithSelected(choice.selected).WithFocused(choice.cursor).WithEnabled(!choice.disabled).WithIdle(idle)
		row := tui.ButtonRow{Theme: a.look.Theme, Depth: a.look.Depth, Align: clistyle.AlignLeft, Active: active}
		if painted := row.Paint(buffer, rect, []tui.Button{button}); painted[0] != nil && !choice.disabled {
			hits = append(hits, chipHit{*painted[0], choice.id})
		}
	}
	return hits
}
