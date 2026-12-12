package ops

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Run command and Talk run scenes (standalone/scenes.rs).

const runSceneTerminal = "00000000-0000-4000-8000-000000000675"

func runSceneResult() *Object {
	ended := nowMS() - 120_000
	return Obj("runId", "00000000-0000-4000-8000-000000006754", "terminalId", runSceneTerminal, "revision", Num(1),
		"placement", Obj("kind", "local"), "command", "make test", "cwd", "/work/core-ops-spinner",
		"startedMs", Num(ended-41_000), "endedMs", Num(ended), "exitCode", Num(0), "signal", nil, "timedOut", false, "truncated", false,
		"stdout", "cargo test -p tmt-ops header::spinner\ntest result: ok. 12 passed; 0 failed\n", "stderr", "")
}

func runSceneTarget() *Object {
	return Obj("cwd", "/work/core-ops-spinner", "bindingId", "00000000-0000-4000-8000-000000006755", "paneIncarnation", "fixture")
}

// resolveRunTarget answers the member directory the open form asked for.
func resolveRunTarget(t *testing.T, app *boardApp) {
	t.Helper()
	if len(app.jobs) == 0 || !app.standalone.editing() || !app.standalone.page.form.observing {
		t.Fatal("the form must resolve the selected worker")
	}
	app.jobs = nil
	app.standaloneTarget(app.standalone.targetGen, sceneMember, runSceneTarget(), nil)
}

func lastSessionRun(t *testing.T, app *boardApp) uint64 {
	t.Helper()
	tasks := app.standalone.session
	if len(tasks) == 0 || tasks[len(tasks)-1].kind != taskRun {
		t.Fatalf("expected a run, got %+v", tasks)
	}
	return tasks[len(tasks)-1].run
}

func runCommandCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	local := scene == "run-command-kept" || scene == "run-command-moving"
	if local {
		pool := poolTarget()
		app.workspace.Selected = &pool
	}
	app.standalone.launchDirectory = ptr("/work/core-ops-spinner")
	app.key(tui.KeyEvent{Code: tui.CharKey('!'), Kind: tui.KeyPress})
	if !local {
		resolveRunTarget(t, app)
	}
	// A bracketed paste reaches the open form, as typed keys do (#7444).
	app.paste("make test")
	if scene == "run-command" {
		return app
	}
	pressKey(app, tui.KeyEnter, 0)
	run := lastSessionRun(t, app)
	if scene == "run-command-running" {
		app.standalone.elapsed = 12
		app.standalone.progress(run, "cargo test -p tmt-ops header::spinner\n   Compiling tmt-ops v0.1.0-dev\n", false, false)
		return app
	}
	app.standaloneFinished(run, runSceneResult(), nil)
	if scene == "run-command-result" {
		return app
	}
	pressKey(app, tui.KeyEnter, 0)
	if tasks := app.standalone.session; len(tasks) == 0 || tasks[len(tasks)-1].kind != taskKeep {
		t.Fatalf("Enter keeps the result: %+v", tasks)
	}
	app.standaloneKept(runSceneResult(), nil)
	target := OpsTarget{Kind: TargetSavedTerminal, Terminal: runSceneTerminal}
	app.workspace.Selected = &target
	app.savedPreviewed(savedKey{runSceneTerminal, 1}, runSceneResult(), nil)
	if scene == "run-command-moving" {
		app.key(plainKey(tui.CharKey('m')))
		pressKey(app, tui.KeyDown, 0)
		if app.saved.moving == nil {
			t.Fatal("m lifts the saved terminal")
		}
	}
	return app
}

func talkRunCase(t *testing.T, scene string, look Look, width uint16) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	app.focusComposer()
	if app.input == nil {
		t.Fatal("Talk composer")
	}
	draft := "!pwd"
	if width == 100 {
		draft = "！！pwd"
	}
	app.input.text = tui.NewEditor(draft)
	if scene == "talk-run-marker" {
		return app
	}
	pressKey(app, tui.KeyEnter, 0)
	resolveRunTarget(t, app)
	run := lastSessionRun(t, app)
	request := app.standalone.session[len(app.standalone.session)-1].request
	if command, _ := Str(request.Get("command")); command != "pwd" {
		t.Fatalf("the submitted command: %q", command)
	}
	app.standalone.elapsed = 12
	app.standalone.progress(run, "/work/core-ops-spinner\n", false, false)
	app.syncTalkRunCard()
	if scene == "talk-run-running" {
		return app
	}
	finished := runSceneResult()
	finished.Set("command", "pwd")
	finished.Set("stdout", "/work/core-ops-spinner\n")
	switch scene {
	case "talk-run-failed-stderr":
		started, _ := U64(finished.Get("startedMs"))
		finished.Set("exitCode", Num(101))
		finished.Set("endedMs", Num(started+9_000))
		finished.Set("stderr", "error: test failed\n")
	case "talk-run-long-scrolled":
		var lines strings.Builder
		for line := 1; line <= 100; line++ {
			fmt.Fprintf(&lines, "output line %03d\n", line)
		}
		finished.Set("stdout", lines.String())
	}
	app.jobs = nil
	app.standaloneFinished(run, finished, nil)
	if len(app.jobs) > 0 {
		// The public result went to the agent: Core accepts it.
		app.jobs = nil
		var ticket *sendTicket
		for _, session := range app.conversation.sessions {
			for _, entry := range session.outgoing {
				if entry.ticket.run != nil && *entry.ticket.run == run {
					held := entry.ticket
					ticket = &held
				}
			}
		}
		app.finishedSend(sendCompleted{ticket: ticket, what: "Message", to: "worker",
			outcome: sendOutcome{accepted: &accepted{request: "run-scene-request", disposition: dispositionSent, passthrough: true}}})
	}
	if app.input != nil {
		t.Fatal("the run consumed the draft")
	}
	if scene == "talk-run-long-scrolled" || scene == "talk-run-closed" {
		drawSized(app, width, 36)
		app.talkRunAction(run, runOutput)
		if scene == "talk-run-closed" {
			app.talkRunAction(run, runOutput)
		} else {
			drawSized(app, width, 36)
			app.scrollPane(PaneReplies, scrollStep{pages: -1})
		}
	}
	return app
}
