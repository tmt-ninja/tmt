package ops

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Selection menu scenes (conversation/source/scenes.rs): a real drag
// selection with the menu below it mid-pane, flipped left near the right
// edge, and above it in a short pane whose last row is selected.

func selectionSceneSize(scene string) (uint16, uint16) {
	if scene == "selection-menu-bottom" {
		return 100, 36
	}
	return 100, 56
}

func selectionMouse(app *boardApp, kind tui.MouseEventKind, column, row uint16) {
	app.mouse(tui.MouseEvent{Kind: kind, Button: tui.MouseLeft, Column: column, Row: row})
}

func TestSelectionSurvivesPaneRefreshAndGrowth(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "r1", "response", "first question", "submittedAtMs", Num(nowMS()-60_000))}
	drawScene(a)
	pane := *a.conversation.responseArea
	for i, line := range a.conversation.surface.rows {
		if x := strings.Index(line, "first question"); x >= 0 {
			start, row := pane.X+uint16(len([]rune(line[:x]))), pane.Y+uint16(i)
			selectionMouse(a, tui.MouseDown, start, row)
			selectionMouse(a, tui.MouseDrag, start+14, row)
			selectionMouse(a, tui.MouseUp, start+14, row)
			break
		}
	}
	if a.conversation.selection == nil {
		t.Fatal("question not selected")
	}
	original, ok := a.selectionPassage(a.conversation.selection)
	if !ok || original != "first question" {
		t.Fatal("missing initial selection")
	}
	ended := nowMS()
	for i, text := range []string{"step 1 is done", "step 1 is done and the agent keeps writing · growth 1"} {
		read := a.paneOutputPlan()
		if read == nil {
			t.Fatal("missing pane refresh")
		}
		page := &recentPage{capture: ptr(true), items: []recentItem{{text: text, provider: "claude", endedMS: ended, originalBytes: uint64(len(text))}}}
		a.applyAnswerRead(*read, paneObservation{kind: observationObserved, page: page})
		buf := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
		a.renderFrame(buf)
		if !bufferContains(buf, "step 1 is done") || !bufferContains(buf, "q› Quote") || !bufferContains(buf, "y  Copy") || i == 1 && !bufferContains(buf, "growth 1") {
			t.Fatalf("missing answer or controls after %q: %q", text, selectionSnapshot(buf, tui.NewRect(pane.X, pane.Y, pane.Width, 10), OpsTarget{}).rows)
		}
		if got, ok := a.selectionPassage(a.conversation.selection); !ok || got != original {
			t.Fatalf("selection changed to %q", got)
		}
		if a.paneOutputPlan() != nil {
			t.Fatal("duplicate read before a new snapshot")
		}
		a.snapshotApplied()
	}
}

func selectionCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	var source strings.Builder
	switch scene {
	case "selection-menu-right-edge":
		for n := range 8 {
			var words []string
			for word := range 40 {
				words = append(words, fmt.Sprintf("note%dword%d", n, word))
			}
			source.WriteString(strings.Join(words, " ") + "\n\n")
		}
	case "selection-menu-bottom":
		for n := range 7 {
			fmt.Fprintf(&source, "passage %03d  \n", n)
		}
	default:
		for n := range 60 {
			fmt.Fprintf(&source, "passage %03d  \n", n)
		}
	}
	app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "r1", "response", source.String())}
	width, height := selectionSceneSize(scene)
	draw := func() *tui.Buffer {
		buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
		app.renderFrame(buffer)
		return buffer
	}
	draw()
	area := app.conversation.responseArea
	if area == nil {
		t.Fatal("pane")
	}
	pane := *area
	row := pane.Y + pane.Height/2
	switch scene {
	case "selection-menu-bottom":
		row = pane.Bottom() - 1
	case "selection-menu-right-edge":
		buffer := draw()
		middle := pane.Y + pane.Height/2
		found := false
		for offset := uint16(0); offset < pane.Height && !found; offset++ {
			step := (offset + 1) / 2
			y := satSub16(middle, step)
			if offset%2 == 1 {
				y = middle + step
			}
			for x := satSub16(pane.Right(), 14); x < pane.Right(); x++ {
				if buffer.At(x, y).Symbol != " " {
					row, found = y, true
					break
				}
			}
		}
		if !found {
			t.Fatal("a wrapped row that reaches the right edge")
		}
	}
	buffer := draw()
	first, last := -1, -1
	for x := pane.X; x < pane.Right(); x++ {
		if buffer.At(x, row).Symbol != " " {
			if first < 0 {
				first = int(x - pane.X)
			}
			last = int(x-pane.X) + 1
		}
	}
	if first < 0 {
		t.Fatal("a painted row")
	}
	selectionMouse(app, tui.MouseDown, pane.X+uint16(first), row)
	selectionMouse(app, tui.MouseDrag, pane.X+uint16(last), row)
	selectionMouse(app, tui.MouseUp, pane.X+uint16(last), row)
	_ = time.Now
	draw()
	return app
}
