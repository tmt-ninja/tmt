package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The talk-terminal-mention scenes (mentions/tests.rs terminal_scene, #7189).
func terminalMentionCase(t *testing.T, scene string, width, height uint16) *boardApp {
	// The fixture's squad keeps its configured look, which wins over the view's.
	app := sceneBoard(t, boardLooks()[2].look)
	listed, err := Decode([]byte(`{"identities":[{"id":"` + sceneMember + `","name":"worker","canonicalName":"worker"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	app.references = inventoryFromListed(listed.(*Object))
	build, second := listedTerminalAt(1, false), listedTerminalAt(2, true)
	build.name, build.createdMS, second.createdMS = ptr("Build"), 0, 0
	app.terminals.listed(sceneMember, terminalList{terminals: []listedTerminal{build, second}}, 0)
	// The old shell belonged to a member that has left the roster: listed once, then gone.
	old := "term_" + strings.Repeat("ab", 16)
	app.terminals.listed("former-member", terminalList{terminals: []listedTerminal{{id: old, socket: "/nonexistent/" + old + ".sock", shell: ptr("zsh")}}}, 0)
	app.terminals.listed("former-member", terminalList{}, 0)
	app.syncTerminalLinks()
	if scene == "talk-terminal-mention-menu" {
		app.input = &boardInput{compose: composeTalk, to: "worker", squad: "product"}
		app.paste("read @wor")
	} else {
		app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "terminal-mention",
			"response", "Build output is in tmt/terminal/"+build.id+"; tmt/terminal/"+old+" was the old shell.")}
		app.focus = 1
	}
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, width, height)))
	return app
}
