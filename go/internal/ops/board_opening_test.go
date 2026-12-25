package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func openingBoard() *BoardSession {
	return &BoardSession{app: &boardApp{tab: TabAgents, workspace: OpsWorkspace{Expanded: map[string]bool{}}, scrolls: scrollOffsets{}}}
}

func openingText(b *BoardSession, width, height uint16) string {
	lines, _ := encodeFrame(b.Draw(width, height))
	return strings.Join(lines, "\n")
}

// A store that is held answers no read. The board says so and can be left.
func TestTheOpeningBoardSaysThatItWaits(t *testing.T) {
	t.Parallel()
	for _, height := range []uint16{40, 5, 3} {
		b := openingBoard()
		if text := openingText(b, 80, height); !strings.Contains(text, "Loading squads…") || strings.Contains(text, "Still waiting") {
			t.Fatalf("first frame:\n%s", text)
		}
		start := b.opening.since
		if !b.Tick(start.Add(openingWait)) {
			t.Fatal("the word about the wait is not due")
		}
		b.opening.since = start.Add(-openingWait)
		text := openingText(b, 80, height)
		if !strings.Contains(text, "Still waiting for TMT's data · q quits") || strings.Contains(text, "Loading squads") {
			t.Fatalf("late frame at height %d:\n%s", height, text)
		}
		if height > 5 && !strings.Contains(text, "The board goes on by itself.") {
			t.Fatalf("late frame does not say that it goes on:\n%s", text)
		}
	}
	if every := openingBoard().Refresh(); every == nil || *every != defaultRefresh {
		t.Fatalf("a board without a first view reads again after %v", every)
	}
}

func TestTheOpeningBoardCanBeLeft(t *testing.T) {
	t.Parallel()
	q := tui.KeyInputEvent(tui.CharKey('q'), 0)
	interrupt := tui.KeyInputEvent(tui.CharKey('c'), tui.KeyModControl)
	guide := func(b *BoardSession) {
		b.app.terminalKeys = &terminalKeysForm{guide: true, driver: KeyHosted}
	}
	carried := func(b *BoardSession) { b.app.pendingTyping = &carriedTyping{terminal: "x", since: time.Now()} }
	search := func(b *BoardSession) { b.app.searching = true }
	plain := func(*BoardSession) {}
	for _, test := range []struct {
		name  string
		state func(*BoardSession)
		late  bool
		key   tui.Event
		quit  bool
	}{
		{"q", plain, false, q, true},
		{"q, late", plain, true, q, true},
		{"q below the first-run guide", guide, false, q, true},
		{"Ctrl-C below the guide", guide, true, interrupt, true},
		{"q in a search is text", search, false, q, false},
		{"q after the board named it", search, true, q, true},
		{"q for a carried terminal is text", carried, true, q, false},
		{"Ctrl-C for a carried terminal", carried, false, interrupt, false},
		{"Ctrl-C after the board named it", carried, true, interrupt, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := openingBoard()
			test.state(b)
			b.Draw(80, 24)
			if test.late {
				b.opening.since = b.opening.since.Add(-openingWait)
				if text := openingText(b, 80, 24); strings.Contains(text, "Ctrl-C quits") != (b.app.pendingTyping != nil) {
					t.Fatalf("the frame names another key:\n%s", text)
				}
			}
			b.Input(test.key)
			if b.Quit() != test.quit {
				t.Fatalf("quit = %v", b.Quit())
			}
		})
	}
	b := openingBoard()
	guide(b)
	b.Draw(80, 24)
	b.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, 0))
	if b.app.terminalKeys == nil {
		t.Fatal("a key reached a dialog that is not on the screen")
	}
}

// A finished read may open a dialog while a person types for the board below it.
func TestAKeyDoesNotReachADialogThatAReadHasJustOpened(t *testing.T) {
	t.Parallel()
	q := tui.KeyInputEvent(tui.CharKey('q'), 0)
	esc := tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, 0)
	open := func(itself bool) *BoardSession {
		a := sceneBoard(t, boardLooks()[0].look)
		b := &BoardSession{app: a}
		b.Draw(120, 30)
		b.Apply(BoardEvent{apply: func(a *boardApp) {
			a.driverKeys = &KeyObservation{Driver: KeyHosted, ShowGuide: true,
				Settings: DriverKeys{Back: &DriverKey{Key: "C-g", Action: KeyAction{Kind: KeyBack}}}}
			if a.editTerminalKey("back", true); itself {
				a.openedItself()
			}
		}})
		return b
	}
	for _, itself := range []bool{true, false} {
		b := open(itself)
		if b.Input(q); !b.Quit() {
			t.Errorf("itself %v: q before the dialog was painted did not end the board", itself)
		}
		b = open(itself)
		if b.Input(esc); b.app.terminalKeys == nil {
			t.Errorf("itself %v: Esc reached a dialog that was not painted", itself)
		}
		b.Draw(120, 30)
		if b.Input(esc); (b.app.terminalKeys == nil) == itself {
			t.Errorf("itself %v: Esc just after the first frame: open %v", itself, b.app.terminalKeys != nil)
		}
	}
	b := open(true)
	b.Draw(120, 30)
	if b.Input(q); !b.Quit() {
		t.Error("q just after the dialog came up by itself did not end the board")
	}
	b = open(true)
	b.Draw(120, 30)
	b.app.late.seen = time.Now().Add(-typingGap)
	if b.Input(q); b.Quit() {
		t.Error("q in a dialog that stands for a while ended the board")
	}
	if b.Input(esc); b.app.terminalKeys != nil {
		t.Error("Esc does not leave the dialog")
	}
}
