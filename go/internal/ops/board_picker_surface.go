package ops

import (
	"errors"
	"reflect"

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
