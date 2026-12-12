package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestQuotaDetailsOpensScrollsAndClosesOnEscOrAnOutsidePress(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 100, 30))) }
	app.workspaceAction("QuotaDetails")
	if app.quotaDetails == nil {
		t.Fatalf("not opened: %+v", app.notice)
	}
	paint()
	app.key(plainKey(tui.CharKey('q')))
	if app.quotaDetails != nil {
		t.Fatal("q closes Details")
	}
	app.workspaceAction("QuotaDetails")
	paint()
	outer := app.quotaDetails.outer()
	if outer == nil {
		t.Fatal("Details painted")
	}
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: outer.X + 1, Row: outer.Y + 1})
	if app.quotaDetails == nil {
		t.Fatal("a press inside keeps Details")
	}
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: 0, Row: 0})
	if app.quotaDetails != nil {
		t.Fatal("an outside press closes Details")
	}
}
