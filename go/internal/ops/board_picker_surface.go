package ops

import (
	"errors"
	"reflect"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Shared component state for the board's modal pickers (picker_surface.rs).
// Controllers own projection and actions; this keeps the list cursor, the
// materialized scene and the painted hit map.

type pickerData struct{}

func (pickerData) Compile(_, _ string, _ map[string]*tui.Schema) (struct{}, error) {
	return struct{}{}, errors.New("picker projections have no field sources")
}

func (pickerData) Resolve(_ struct{}, _ map[string]any) (*string, error) {
	return nil, errors.New("picker projections have no field sources")
}

func pickerSchema(fields []string, scene []string) tui.Schema {
	row := map[string]tui.Schema{"id": tui.StableIDSchema(), "disabled": tui.BooleanSchema()}
	for _, field := range fields {
		row[field] = tui.ScalarSchema()
	}
	note := tui.ObjectSchema(map[string]tui.Schema{"id": tui.StableIDSchema(), "text": tui.ScalarSchema()})
	sceneFields := map[string]tui.Schema{
		"rows":   tui.CollectionSchema(tui.ObjectSchema(row)),
		"query":  tui.ScalarSchema(),
		"footer": tui.ScalarSchema(),
		"status": tui.ScalarSchema(),
		"notes":  tui.CollectionSchema(note),
	}
	for _, field := range scene {
		sceneFields[field] = tui.ScalarSchema()
	}
	return tui.ObjectSchema(sceneFields)
}

func compilePicker(file, markup string, schema tui.Schema) *tui.SurfaceTemplate[struct{}] {
	parsed, err := tui.Parse(file, markup)
	if err != nil {
		panic("embedded picker markup: " + err.Error())
	}
	template, err := tui.CompileSurface[struct{}](file, parsed, &schema, pickerData{})
	if err != nil {
		panic("embedded picker schema: " + err.Error())
	}
	return template
}

type pickerState struct {
	list      tui.ListState
	frame     *tui.FrameMap
	listFocus bool
	value     any
	scene     *tui.ModalSurface
}

func newPickerState(rows []tui.ListRow) *pickerState {
	state := &pickerState{listFocus: true}
	state.reconcile(rows)
	return state
}

func (s *pickerState) reconcile(rows []tui.ListRow) {
	if !reflect.DeepEqual(s.list.Rows(), rows) {
		s.frame = nil
	}
	if err := s.list.Reconcile(rows); err != nil {
		panic("projected unique row identities: " + err.Error())
	}
}

func (s *pickerState) outer() *tui.Rect {
	if s.frame == nil {
		return nil
	}
	return &s.frame.Areas.Outer
}

func (s *pickerState) render(file string, template *tui.SurfaceTemplate[struct{}], value any, buffer *tui.Buffer, look Look, body tui.Rect) {
	if s.scene == nil || !reflect.DeepEqual(s.value, value) {
		scene, err := template.Materialize(file, value, pickerData{})
		if err != nil {
			panic("typed picker projection: " + err.Error())
		}
		s.frame, s.value, s.scene = nil, value, scene
	}
	focus := s.listFocus
	frame, err := tui.RenderSurfaceList(s.scene, &s.list, body, buffer, tui.RenderStyle{Theme: look.Theme, Depth: look.Depth}, func(role clistyle.Role) tui.Style {
		if focus {
			return look.selection().Patch(look.rowSpan(true, look.role(role), false))
		}
		return look.role(role)
	})
	if err != nil {
		panic("admitted picker surface: " + err.Error())
	}
	s.frame = &frame
}

// revealGroup scrolls a group heading through a row and `after` more lines
// into view; it reports whether the view moved.
func (s *pickerState) revealGroup(group, row string, after int) (bool, bool) {
	if s.frame == nil || s.frame.List == nil {
		return false, false
	}
	list := s.frame.List
	var rowGeometry *tui.RowGeometry
	start := -1
	for index := range list.Geometry {
		switch list.Geometry[index].ID {
		case row:
			rowGeometry = &list.Geometry[index]
		}
		if list.Geometry[index].ID == group {
			start = list.Geometry[index].Lines.Start
		}
	}
	if rowGeometry == nil {
		return false, false
	}
	if start < 0 || group == row {
		start = max(rowGeometry.Lines.Start-1, 0)
	}
	before := s.list.Scroll.Offset()
	s.list.Scroll.Reveal(tui.LineRange{Start: start, End: rowGeometry.Lines.End + after})
	moved := s.list.Scroll.Offset() != before
	if moved {
		s.frame = nil
	}
	return moved, true
}

// renderModal paints a modal whose body scrolls without a list.
func (s *pickerState) renderModal(file string, template *tui.SurfaceTemplate[struct{}], value any, buffer *tui.Buffer, look Look, body tui.Rect) {
	if s.scene == nil || !reflect.DeepEqual(s.value, value) {
		scene, err := template.Materialize(file, value, pickerData{})
		if err != nil {
			panic("typed modal projection: " + err.Error())
		}
		s.frame, s.value, s.scene = nil, value, scene
	}
	frame, err := tui.RenderSurface(s.scene, &s.list.Scroll, body, buffer, tui.RenderStyle{Theme: look.Theme, Depth: look.Depth}, look.role)
	if err != nil {
		panic("admitted modal surface: " + err.Error())
	}
	s.frame = &frame
}

// A left press activates even the already-selected row. Ignore stale geometry.
func (ui *pickerState) press(at tui.Position) string {
	if ui.frame == nil || ui.frame.List == nil {
		return ""
	}
	list := ui.frame.List
	if !list.Viewport.Contains(at) || list.Viewport != ui.list.Scroll.Viewport() || list.Offset != ui.list.Scroll.Offset() || !slices.Equal(list.Rows, ui.list.Rows()) {
		return ""
	}
	for _, hit := range list.Geometry {
		if hit.Visible.Contains(at) {
			ui.list.Select(hit.ID)
			if selected, ok := ui.list.Selected(); ok && selected == hit.ID {
				return selected
			}
			break
		}
	}
	return ""
}

// input routes an event to the list (PickerUi::input). Before the first
// paint only keys navigate, over the rows as one line each; no hits are
// made up.
func (s *pickerState) input(event tui.Event) *tui.PickerInput {
	var frame tui.ListFrame
	switch {
	case s.frame != nil && s.frame.List != nil:
		frame = *s.frame.List
	case s.frame == nil && (event.Kind == tui.EventKey || event.Kind == tui.EventPaste):
		frame = tui.ListFrame{Rows: s.list.Rows(), Viewport: s.list.Scroll.Viewport(), Offset: s.list.Scroll.Offset()}
		for index, row := range s.list.Rows() {
			frame.Geometry = append(frame.Geometry, tui.RowGeometry{ID: row.ID, Lines: tui.LineRange{Start: index, End: index + 1}})
		}
	default:
		return nil
	}
	picker := tui.Picker{List: s.list}
	input := picker.InputField(event, frame, tui.PickerFieldList)
	s.list = picker.List
	s.frame = nil
	return input
}

// reviewReadable: every note and both review choices were painted whole
// (surface.rs readable), so a restore never activates on a clipped target.
func (state *pickerState) reviewReadable(notes []string, noteID func(int, string) string, confirm string) bool {
	frame := state.frame
	if frame == nil || frame.Areas.Content.Width < 38 || frame.List == nil {
		return false
	}
	for i, text := range notes {
		id := noteID(i, text)
		height := tui.MeasureText(text, tui.WrapFlow(), tui.CellsSpace(frame.Areas.Content.Width))[1]
		found := false
		for _, hit := range frame.Hits {
			found = found || len(hit.ID) > 0 && hit.ID[len(hit.ID)-1] == id && hit.Rect.Height == height
		}
		if !found {
			return false
		}
	}
	for _, id := range []string{"cancel", confirm} {
		found := false
		for _, row := range frame.List.Geometry {
			found = found || row.ID == id && int(row.Visible.Height) == row.Lines.End-row.Lines.Start
		}
		if !found {
			return false
		}
	}
	return true
}
