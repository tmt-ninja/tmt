package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The terminal-send scenes (terminal_send/scenes.rs capture).

const terminalSendRequest = "req_00000000-0000-4000-8000-000000007184"

func sceneTerminalSend(request, line string, state terminalSendState, agoMS uint64) terminalSend {
	now := nowMS()
	at := now - agoMS
	settled := state != sendPendingState
	send := terminalSend{request: request, atMS: at, memberID: "00000000-0000-4000-8000-000000000071", member: ptr("gui-4"),
		terminal: ptr("Terminal 1"), line: line, state: state, expiresAtMS: now + 9*60_000 - 1_000}
	if settled {
		send.expiresAtMS, send.settledAtMS = at+600_000, ptr(at+30_000)
	}
	switch state {
	case sendFailedState:
		send.failure = ptr("TERMINAL_STALE")
	case sendTypedState:
		send.via = ptr("Phone")
	case sendDeniedState:
		send.via = ptr("tmt ops")
	}
	return send
}

func terminalSendCase(t *testing.T, scene string, look Look, width uint16) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	row := app.view.home.workspace.Rows[memberTarget(ptr(sceneRoom), sceneMember)]
	var sends []terminalSend
	if scene == "terminal-send-settled" {
		row.Set("waitingOnYou", []any{})
		sends = []terminalSend{
			sceneTerminalSend("req_00000000-0000-4000-8000-000000000001", "cargo test -p tmt-ops header::spinner ", sendTypedState, 900_000),
			sceneTerminalSend("req_00000000-0000-4000-8000-000000000002", "rm -rf target", sendDeniedState, 700_000),
			sceneTerminalSend("req_00000000-0000-4000-8000-000000000003", "git status", sendExpiredState, 500_000),
			sceneTerminalSend("req_00000000-0000-4000-8000-000000000004", "make lint", sendFailedState, 300_000),
		}
	} else {
		line := "cargo test -p tmt-ops header::spinner"
		if scene == "terminal-send-folded" {
			line = "printf '%s\\n' "
			for range 40 {
				line += "0123456789abcdef"
			}
			line += " "
		}
		row.Set("waitingOnYou", []any{Obj("requestId", terminalSendRequest, "preview", "terminal send", "preparedAtMs", Num(1))})
		sends = []terminalSend{sceneTerminalSend(terminalSendRequest, line, sendPendingState, 60_000)}
	}
	app.terminalSendState.supported = ptr(true)
	app.terminalSendState.publish(sceneMember, sends, nowMS())
	switch scene {
	case "terminal-send-answering":
		app.terminalSendState.answering = ptr(terminalSendRequest)
	case "terminal-send-refused":
		app.terminalSendState.refusals = map[string]string{terminalSendRequest: "No running terminal has this id; nothing was typed."}
	}
	// A narrow board shows Agents alone; Enter opens the selected agent's Talk.
	if width < 80 {
		pressKey(app, tui.KeyEnter, 0)
	}
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, width, 36)))
	return app
}
