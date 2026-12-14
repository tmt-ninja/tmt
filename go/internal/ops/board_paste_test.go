package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestAPasteFillsTheFocusedNewMemberFieldAndSkipsControlText(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.workspaceAction("NewMember")
	c := app.newMember
	c.draft.fields[slotName] = tui.NewEditor("")
	session := &BoardSession{app: app}
	session.Input(tui.PasteInputEvent("night-7"))
	session.Input(tui.PasteInputEvent("x\ny"))
	if got := c.draft.text(slotName); got != "night-7" {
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
