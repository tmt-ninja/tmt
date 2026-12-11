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
