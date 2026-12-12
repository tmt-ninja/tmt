package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func pressKey(app *boardApp, kind tui.KeyCodeKind, modifiers tui.KeyModifiers) {
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: kind}, Modifiers: modifiers, Kind: tui.KeyPress})
}

func drawSized(app *boardApp, width, height uint16) {
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, width, height)))
}

// pasteCase is composer/paste/tests.rs capture_case for the composer pastes.
func pasteCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := sceneBoard(t, look)
	for _, squad := range app.view.home.workspace.Roster.Squads {
		if app.view.home.workspace.SquadLooks == nil {
			app.view.home.workspace.SquadLooks = map[string]Look{}
		}
		app.view.home.workspace.SquadLooks[squad.RoomID] = look
	}
	if scene == "paste-ascii" {
		app.asciiGlyphs = true
	}
	if scene == "paste-terminal-ten" || scene == "paste-terminal-eleven" {
		pressKey(app, tui.KeyEnter, 0)
		lines := 10
		if scene == "paste-terminal-eleven" {
			lines = 11
		}
		app.paste(strings.Join(slicesRepeat("content line", lines), "\r\n") + "\r\n")
		drawSized(app, width, height)
		return app
	}
	if strings.HasPrefix(scene, "paste-form-") {
		app.input = &boardInput{prompt: "Message form", compose: composeTalk, to: "worker", squad: "product"}
		app.paste(strings.Repeat("form source 漢字\r\n", 11))
		if scene == "paste-form-expanded" {
			app.key(tui.KeyEvent{Code: tui.CharKey('p'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
		}
		drawSized(app, width, height)
		return app
	}
	pressKey(app, tui.KeyEnter, 0)
	app.paste("before ")
	source := strings.Repeat("x", 1123)
	if scene == "paste-preview" || scene == "paste-scrolled" {
		var lines []string
		for index := range 100 {
			lines = append(lines, "source line "+pad3(index))
		}
		source = strings.Join(lines, "\r\n")
	}
	app.paste(source)
	switch scene {
	case "paste-mixed", "paste-removed", "paste-retained", "paste-ascii":
		app.paste(" between ")
		app.paste(strings.Join(slicesRepeat("second source", 11), "\n"))
		app.paste(" after")
	}
	if scene == "paste-selected" {
		pressKey(app, tui.KeyLeft, tui.KeyModShift)
	}
	drawSized(app, width, height)
	switch scene {
	case "paste-preview", "paste-scrolled", "paste-preview-insert", "paste-preview-refused", "paste-preview-insert-tiny":
		app.previewPasteAtCursor()
		drawSized(app, width, height)
		switch scene {
		case "paste-scrolled":
			pressKey(app, tui.KeyPageDown, 0)
		case "paste-preview-refused":
			app.paste(strings.Repeat("x", messageLimit))
			drawSized(app, width, height)
		case "paste-preview-insert", "paste-preview-insert-tiny":
			app.paste(" inserted 漢字\r\n")
			drawSized(app, width, height)
		}
	case "paste-removed":
		hit := app.composer.pasteHits[len(app.composer.pasteHits)-1]
		app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.remove.X, Row: hit.remove.Y})
	case "paste-retained":
		pressKey(app, tui.KeyEsc, 0)
	}
	return app
}

func pad3(index int) string { s := itoa(index); return strings.Repeat("0", 3-len(s)) + s }

func slicesRepeat(text string, count int) []string {
	out := make([]string, count)
	for index := range out {
		out[index] = text
	}
	return out
}
