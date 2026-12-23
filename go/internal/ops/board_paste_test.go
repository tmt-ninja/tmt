package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestAPasteFillsTheFocusedNewMemberFieldOnOneLine(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.workspaceAction("NewMember")
	c := app.newMember
	c.draft.fields[slotName] = tui.NewEditor("")
	session := &BoardSession{app: app}
	session.Input(tui.PasteInputEvent("night-7"))
	session.Input(tui.PasteInputEvent("x\ny\n"))
	if got := c.draft.text(slotName); got != "night-7x y" {
		t.Fatalf("name = %q", got)
	}
}

// #7445: a paste goes to the shown overlay, never to the input under it.
func TestAPasteGoesToTheShownNewMemberNotTheWorkspaceInput7445(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.workspaceAction("NewMember")
	c := app.newMember
	c.draft.fields[slotName] = tui.NewEditor("")
	// An input left open under the overlay must not take the paste.
	app.input = &boardInput{prompt: "Rename", text: tui.NewEditor("")}
	(&BoardSession{app: app}).Input(tui.PasteInputEvent("night-9"))
	if c.draft.text(slotName) != "night-9" || app.input.text.String() != "" {
		t.Fatalf("overlay %q, input %q", c.draft.text(slotName), app.input.text.String())
	}
}

// A copied line ends in a break. It still fills these one-line fields.
func TestAPasteFillsTheLabelNameAndTheFormAnswer(t *testing.T) {
	app, draw := glanceScene(t)
	pressKey(app, tui.KeyDown, 0)
	pressKey(app, tui.KeyDown, 0)
	draw()
	session := &BoardSession{app: app}
	session.Input(tui.PasteInputEvent("iced\ntea\n"))
	if got := app.glance.text.String(); got != "iced tea" {
		t.Fatalf("answer = %q", got)
	}
	app.labelStudio = &labelStudio{field: labelName, name: tui.NewEditor("")}
	session.Input(tui.PasteInputEvent("on call\n"))
	if got := app.labelStudio.name.String(); got != "on call" || app.glance.text.String() != "iced tea" {
		t.Fatalf("name = %q, answer = %q", got, app.glance.text.String())
	}
}
