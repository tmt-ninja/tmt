package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The live screen scenes (conversation/screen.rs capture_case): the read
// happened 3 s before the oracle's clock, and the rows are fixed text.
func liveScreenCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	app.focus = 1
	app.key(tui.KeyEvent{Code: tui.CharKey('v'), Kind: tui.KeyPress})
	if !app.conversation.screenMode {
		t.Fatal("v shows the live screen")
	}
	now := frozenNowMS
	readMS := now - 3_000
	live := "\x1b[1m$ cargo test\x1b[0m\n\x1b[32m   Compiling\x1b[0m tmt-ops v0.1.0\n\x1b[33mwarning\x1b[0m: unused variable: `x`\n" +
		"\x1b[31merror[E0308]\x1b[0m: mismatched types\n\x1b[2m  --> src/lib.rs:12:5\x1b[0m\n\x1b[7m running 3 tests \x1b[0m\n" +
		"test a ... \x1b[32mok\x1b[0m\ntest b ... \x1b[31mFAILED\x1b[0m"
	observation := screenObservation{}
	switch scene {
	case "screen-live", "screen-stale":
		observation = shownScreen(live, readMS)
	case "screen-clipped":
		observation = shownScreen(live+"\n"+strings.Repeat("0123456789", 24), readMS)
	case "screen-gone":
		observation = screenObservation{kind: screenGone}
	}
	key := keyOf(app.viewerID(), sceneMember)
	// The pane has to be drawn before it can take a read.
	drawSized(app, width, height)
	frozenNowMS = readMS
	app.applyPaneScreen(key, 0, observation)
	if scene == "screen-stale" {
		frozenNowMS = now
		app.applyPaneScreen(key, 1, screenObservation{kind: screenUnavailable, reason: "the host did not answer in time"})
	}
	frozenNowMS = now
	drawSized(app, width, height)
	return app
}
