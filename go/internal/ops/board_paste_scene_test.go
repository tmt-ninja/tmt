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

// quoteCase is composer/tests.rs quote_capture_case.
func quoteCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	pressKey(app, tui.KeyEnter, 0)
	switch scene {
	case "quote-caret-middle", "quote-tiny":
		app.paste("aaaa\nlater line kept")
		pressKey(app, tui.KeyHome, tui.KeyModControl)
		pressKey(app, tui.KeyRight, 0)
		app.addChatQuote("worker", "First question?\nThe complete selected passage.")
	case "quote-two", "quote-three", "quote-remove-middle":
		count := 3
		if scene == "quote-two" {
			count = 2
		}
		for n := 1; n <= count; n++ {
			app.addChatQuote("worker", "Question "+itoa(n)+": keep the reply inline?")
			if scene != "quote-remove-middle" && n < count {
				app.paste("Answer " + itoa(n) + ".")
			}
		}
	case "quote-exact":
		author, ok := app.quoteAuthor(sceneMember)
		if !ok {
			author = "response"
		}
		text := "Exact **raw** source\n\n漢字 é\n"
		key := messageKey{sender: "owner", lead: sceneMember, squad: "team", request: "req-private-quote-source", kind: exchangeReply}
		if !app.input.insertQuote(text, author, quoteSource{exact: true, key: key, end: len(text)}) {
			t.Fatal("the exact quote inserts")
		}
		app.paste("My note on this passage.")
	case "quote-preview":
		var lines strings.Builder
		for n := 1; n <= 30; n++ {
			lines.WriteString("Full selected source line " + itoa(n) + "\r\n")
		}
		app.addChatQuote("worker", lines.String())
	case "quote-mixed":
		app.insertDropped([]droppedFile{{path: "/fixture/spec.txt", size: 4096}})
		app.jobs = nil
		app.paste(strings.Repeat("pasted source ", 100))
		app.addChatQuote("worker", "How do the sources fit together?")
		app.paste("My answer.")
	case "quote-empty":
		app.addChatQuote("worker", "A selected passage with its full source.")
	default:
		t.Fatalf("unknown quote capture %s", scene)
	}
	drawSized(app, width, height)
	if scene == "quote-preview" || scene == "quote-remove-middle" {
		hits := app.composer.pasteHits
		hit := hits[0]
		area := hit.area
		if scene == "quote-remove-middle" {
			for _, each := range hits {
				if strings.Contains(each.label, "Question 2") {
					hit = each
				}
			}
			area = hit.remove
		}
		app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: area.X, Row: area.Y})
	}
	return app
}

// fileCase is composer/files/tests.rs capture_case.
func fileCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := sceneBoard(t, look)
	if app.view.home.workspace.SquadLooks == nil {
		app.view.home.workspace.SquadLooks = map[string]Look{}
	}
	for _, squad := range app.view.home.workspace.Roster.Squads {
		app.view.home.workspace.SquadLooks[squad.RoomID] = look
	}
	if scene == "file-ascii" {
		app.asciiGlyphs = true
	}
	pressKey(app, tui.KeyEnter, 0)
	app.paste("check ")
	shot := droppedFile{path: "/oracle/shots/screenshot.png", size: 312 * 1024}
	dropped := []droppedFile{shot}
	if scene == "file-mixed" || scene == "file-ascii" {
		dropped = append(dropped, droppedFile{path: "/oracle/notes/my notes.md", size: 4096},
			droppedFile{path: "/oracle/data/a-very-long-file-name-that-clips-the-chip-in-narrow-widths.json", size: 1536 * 1024})
	}
	app.insertDropped(dropped)
	// The probes are this fixture's own deliveries.
	app.jobs = nil
	if scene != "file-pending" {
		app.applyFileInfo(shot.path, fileHead{dims: &[2]uint32{1200, 800}, kind: "image/png"})
	}
	app.paste("thanks")
	drawSized(app, width, height)
	return app
}
