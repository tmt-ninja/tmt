package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestJumpFocusesTheSelectedMembersPaneAndAPopupClosesAfterIt(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	app := sceneBoard(t, boardLooks()[0].look)
	app.popup = true
	core := fakeTMT(t, `case "$1" in
focus) printf '%s\n' '{"focused":{"pane":"%9"},"from":{"pane":"%1"},"client":"/dev/ttys009"}' ;;
*) exit 9 ;;
esac`)
	app.perform(mustParseAction("jump"))
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Jumping…" {
		t.Fatalf("jobs = %q (notice %+v)", progress, app.notice)
	}
	if app.notice == nil || app.notice.text != "Showing worker (%9)." || !app.quit {
		t.Fatalf("notice %+v quit %v", app.notice, app.quit)
	}
}

func TestJumpRefusesAMemberOnAnotherHost(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.driver = "herdr"
	app.selectedRow().Set("pane", Obj("location", Obj("host", "rex")))
	app.perform(mustParseAction("jump"))
	if len(app.TakeJobs()) != 0 || app.isFramed() || app.notice == nil || app.notice.text != "binding host unavailable" {
		t.Fatalf("notice %+v", app.notice)
	}
}

// A tmux member opens in the board's own frame from Herdr or standalone (#9099).
func TestJumpOpensATmuxMemberFromOutsideTmux(t *testing.T) {
	for _, driver := range []string{"herdr", "hosted"} {
		app := sceneBoard(t, boardLooks()[0].look)
		app.driver = driver
		app.perform(mustParseAction("jump"))
		if id, framed := app.terminal.framedIdentity(); !framed || id != sceneMember || app.notice != nil {
			t.Fatalf("%s: frame %q %v notice %+v", driver, id, framed, app.notice)
		}
	}
}

func TestSwapOpenAndCopyRunOnTheLane(t *testing.T) {
	directory := t.TempDir()
	app := sceneBoard(t, boardLooks()[0].look)
	core := fakeTMT(t, `case "$1" in
focus) printf '%s\n' '{"with":{"pane":"%2"},"swapped":{"pane":"%9"}}' ;;
*) exit 9 ;;
esac`)
	app.perform(mustParseAction("swap left"))
	runJobs(t, app, core)
	if app.notice == nil || app.notice.text != "Swapped worker into the left pane beside the board." {
		t.Fatalf("swap notice %+v", app.notice)
	}
	// Never the person's browser or clipboard: both programs are fakes.
	opened, copied := filepath.Join(directory, "opened"), filepath.Join(directory, "copied")
	opener := filepath.Join(directory, "opener")
	writeExecutable(t, opener, "#!/bin/sh\nprintf '%s' \"$1\" > '"+opened+"'\n")
	clipboard := filepath.Join(directory, "clipboard")
	writeExecutable(t, clipboard, "#!/bin/sh\ncat > '"+copied+"'\n")
	app.opener, app.clipboard = []string{opener, "{url}"}, []string{clipboard}
	app.perform(mustParseAction(`open "https://example.com/{name}"`))
	runJobs(t, app, core)
	// The opener runs detached; wait for it, bounded.
	var raw []byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if raw, _ = os.ReadFile(opened); len(raw) > 0 {
			break
		}
	}
	if string(raw) != "https://example.com/worker" {
		t.Fatalf("opened %q, notice %+v", raw, app.notice)
	}
	app.perform(mustParseAction(`copy {name}`))
	runJobs(t, app, core)
	if raw, _ := os.ReadFile(copied); string(raw) != "worker" {
		t.Fatalf("copied %q, notice %+v", raw, app.notice)
	}
}

func TestMemberJUsesFrozenLiteralArgumentsAndBoardCaller(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	keys := Bindings{"j": mustParseAction(`run probe "with space" {board_pane} {pane} {task} {{left-of}}`)}
	app.snapshot().Sections = map[OpsTarget]map[OpsKeyScope]WorkspaceKeys{*app.workspace.Selected: {ScopeMember: {Bindings: keys}}}
	const task = "one argument ; $(echo bad)"
	row := app.selectedRow()
	row.Set("pane", Obj("id", "%7", "location", Obj("host", "tmux"))).Set("fields", Obj("task", task, "board_pane", "%99"))
	var got []string
	app.startProgram = func(argv []string) error { got = argv; return nil }
	typeText(app, "j")
	row.Set("fields", Obj("task", "changed"))
	runJobs(t, app, fakeTMT(t, `case "$1" in whoami) echo '{"pane":"%3"}';; *) exit 9;; esac`))
	if !slices.Equal(got, []string{"probe", "with space", "%3", "%7", task, "{left-of}"}) {
		t.Fatalf("argv %q notice %+v", got, app.notice)
	}
	got = nil
	typeText(app, "j")
	runJobs(t, app, fakeTMT(t, `echo '{}'`))
	if got != nil || app.notice == nil || !strings.Contains(app.notice.text, "board_pane") {
		t.Fatalf("missing caller: argv %q notice %+v", got, app.notice)
	}
}

func TestTabCyclesVisibleBoardPanes(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	drawSized(app, 160, 50)
	pressKey(app, tui.KeyTab, 0)
	if app.focused() != PaneReplies {
		t.Fatalf("Tab focused %v", app.focused())
	}
	drawSized(app, 160, 50)
	pressKey(app, tui.KeyTab, tui.KeyModShift)
	if app.focused() != PaneRows {
		t.Fatalf("backtab focused %v", app.focused())
	}
}

func TestAuthoredJSwapsFromListReaderAndSquadLead(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.driver = "tmux"
	snapshot := app.snapshot()
	snapshot.Roster.Squads[0].Lead = ptr(sceneMember)
	if err := os.WriteFile(sceneConfigFile(t, app), []byte("[bind]\nj = \"swap left\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := ReadConfig(snapshot.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := snapshot.configure(config); err != nil {
		t.Fatal(err)
	}
	core := fakeTMT(t, `case "$1 $2 $3 $4" in
"focus `+sceneMember+` --into left") echo '{"with":{"pane":"%2"},"already":true,"swapped":null}' ;;
*) exit 9 ;;
esac`)
	for _, place := range []string{"list", "reader", "squad"} {
		switch place {
		case "reader":
			pressKey(app, tui.KeyTab, 0)
		case "squad":
			pressKey(app, tui.KeyTab, 0)
			app.workspace.Selected = ptr(squadTarget(sceneRoom))
		}
		drawSized(app, 160, 51)
		typeText(app, "j")
		runJobs(t, app, core)
		if app.notice == nil || app.notice.text != "worker is already beside the board." {
			t.Fatalf("%s: %+v scope %v", place, app.notice, app.scope())
		}
	}
}

func TestRowDestinationHints(t *testing.T) {
	for _, tc := range []struct {
		action string
		fields *Object
		want   bool
	}{
		{"open", Obj(), false},
		{"open", Obj("link", "https://example.test/"), true},
		{"open", Obj("link", "file:///tmp/doc"), false},
		{"copy {task}", Obj(), false},
		{"copy {task}", Obj("task", "two words"), true},
		{"open https://example.test/{task}", Obj("task", "ready"), true},
		{"open https://example.test/{task}", Obj("task", "two words"), false},
	} {
		a := sceneBoard(t, boardLooks()[0].look)
		action := mustParseAction(tc.action)
		keys := Bindings{"enter": action}
		a.snapshot().Sections = map[OpsTarget]map[OpsKeyScope]WorkspaceKeys{*a.workspace.Selected: {ScopeMember: {Bindings: keys}}}
		a.selectedRow().Set("fields", tc.fields)
		hints, ok := a.agentsLine(400)
		shown := slices.ContainsFunc(hints, func(h keyHint) bool { return h.key == "⏎" })
		a.openRowActions()
		offered := slices.ContainsFunc(a.menu.entries, func(e boardMenuEntry) bool { return e.rowAction != nil && e.rowAction.action == action })
		if !ok || shown != tc.want || offered != tc.want {
			t.Fatalf("%s %s want %v hints %v offered %v", tc.action, Encode(tc.fields), tc.want, hints, offered)
		}
		if !tc.want {
			pressKey(a, tui.KeyEsc, 0)
			pressKey(a, tui.KeyEnter, 0)
			if len(a.TakeJobs()) != 0 || a.notice == nil || !strings.HasPrefix(a.notice.text, action.Verb+":") {
				t.Fatal("explicit shortcut did not explain unavailable action")
			}
		}
	}
}
