package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func typeText(app *boardApp, text string) {
	for _, r := range text {
		app.key(plainKey(tui.CharKey(r)))
	}
}

func TestTalkKeepsTheDraftPerRecipientAcrossEscAndReopen(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.tab = TabAgents
	app.composeMessage()
	if app.input == nil || app.input.compose != composeTalk || app.focus != 1 {
		t.Fatalf("Talk opens the focused composer: %+v focus %d", app.input, app.focus)
	}
	typeText(app, "draft words")
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}, Modifiers: tui.KeyModAlt, Kind: tui.KeyPress})
	typeText(app, "two")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.input != nil || app.focus != 0 || app.notice == nil || app.notice.text != "Nothing sent." {
		t.Fatalf("Esc keeps the draft and leaves: %+v %d %+v", app.input, app.focus, app.notice)
	}
	if projection := app.composerProjection(); projection == nil || projection.focused || projection.text == nil || projection.text.String() != "draft words\ntwo" {
		t.Fatal("the unfocused composer shows the kept draft")
	}
	app.composeMessage()
	if app.input.text.String() != "draft words\ntwo" {
		t.Fatalf("reopening restores the draft: %q", app.input.text.String())
	}
	// Ctrl-X cuts the selection to the clipboard.
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyHome}, Modifiers: tui.KeyModShift, Kind: tui.KeyPress})
	app.key(tui.KeyEvent{Code: tui.CharKey('x'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
	if app.input.text.String() != "draft words\n" || len(app.TakeJobs()) != 1 {
		t.Fatalf("cut: %q", app.input.text.String())
	}
	// Emptied and left, nothing is kept.
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyBackspace}, Kind: tui.KeyPress})
	for !app.input.text.IsEmpty() {
		app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyBackspace}, Kind: tui.KeyPress})
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if len(app.composer.drafts) != 0 {
		t.Fatal("an empty draft is dropped")
	}
}
