package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// removeChoice paints x's choice on the scene's squad member.
func removeChoice(t *testing.T, size [2]uint16) (*boardApp, func()) {
	t.Helper()
	app := crudCase(t, "crud-remove-choice", boardLooks()[0].look)
	var canvas sceneCanvas
	paint := func() { app.renderFrame(canvas.blank(size)) }
	paint()
	return app, paint
}

func TestXOnASquadMemberOffersLeaveFirst(t *testing.T) {
	app, _ := removeChoice(t, [2]uint16{80, 43})
	if app.form == nil || app.form.kind != kindRemove || !app.form.offerDelete {
		t.Fatalf("x opened %+v", app.form)
	}
	if app.form.review.Focus.Index != 0 || app.form.operation.membership.kind != "remove" {
		t.Fatalf("Enter would not leave the squad: %+v", app.form.review)
	}
	pressKey(app, tui.KeyEsc, tui.KeyModNone)
	if app.form != nil {
		t.Fatal("Esc kept the choice")
	}
}

func TestRemoveChoiceDeleteOpensTheDeleteReview(t *testing.T) {
	app, paint := removeChoice(t, [2]uint16{80, 43})
	pressKey(app, tui.KeyRight, tui.KeyModNone)
	paint()
	pressKey(app, tui.KeyEnter, tui.KeyModNone)
	if app.form == nil || app.form.kind != kindRemoveMember || app.form.stage != stageReview || app.form.member.ID != sceneMember {
		t.Fatalf("Close and delete opened %+v", app.form)
	}
}

func TestXOnACommonPoolAgentAsksOnlyToDelete(t *testing.T) {
	app := crudCase(t, "crud-member", boardLooks()[0].look)
	squadRoster(app, &[]string{squadLead}, []string{sceneMember})
	target := memberTarget(nil, sceneMember)
	app.workspace.Selected = &target
	app.removeMember()
	if app.form == nil || app.form.kind != kindRemoveMember {
		t.Fatalf("pool x opened %+v", app.form)
	}
}

func TestRowMenuNamesLeaveSquadAndClose(t *testing.T) {
	app := crudCase(t, "crud-member", boardLooks()[0].look)
	app.showRowActions()
	var labels []string
	for _, entry := range app.menu.entries {
		labels = append(labels, entry.label)
	}
	for _, want := range []string{"Leave squad", "Close and delete"} {
		if !contains(labels, want) {
			t.Fatalf("menu lacks %q: %v", want, labels)
		}
	}
	for _, entry := range app.menu.entries {
		if entry.label == "Close and delete" {
			app.menu = nil
			app.chooseRowAction(entry)
			break
		}
	}
	if app.form == nil || app.form.kind != kindRemoveMember {
		t.Fatalf("menu delete opened %+v", app.form)
	}
}
