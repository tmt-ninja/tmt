package ops

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const shellBusy = `printf '%s\n' '{"error":{"code":"TERMINAL_BUSY","message":"sleep runs in the shell of the terminal."}}'; exit 1`

func (h *hostedTerminal) click(label string) {
	h.t.Helper()
	for y, line := range frameText(h.draw()) {
		if before, _, found := strings.Cut(line, label); found {
			h.b.Input(tui.Event{Kind: tui.EventMouse, Mouse: tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft,
				Column: uint16(len([]rune(before))) + 1, Row: uint16(y)}})
			return
		}
	}
	h.t.Fatalf("no %q to press", label)
}

func (h *hostedTerminal) lacks(text string) {
	h.t.Helper()
	if screen := strings.Join(frameText(h.draw()), "\n"); strings.Contains(screen, text) {
		h.t.Fatalf("%q is shown in\n%s", text, screen)
	}
}

// A shell on a member's terminal has its way back on the bar. What runs in it
// is named and asked about once, with the mouse alone (#9080).
func TestAShellOnTheBoardGoesBackToTheAgent(t *testing.T) {
	h := newHostedTerminal(t, "$ ")
	h.answered(located{kind: locatedStream, term: memberTerm{shell: true}})
	h.shows("○ shell", " Resume ", " New ")
	core, calls := coreCalls(t, `,"foreground":"shell"`, shellBusy)
	h.click(" New ")
	h.shows("◌ starting…")
	runJobs(t, h.b.app, core)
	h.shows("The terminal is in use", "sleep runs in the shell of", "› Cancel", "End it and start new")
	if got := calls(); !strings.Contains(got, "restart --new --json -- "+sceneMember) || strings.Contains(got, `"seen"`) {
		t.Fatalf("calls %s", got)
	}
	h.click("Cancel")
	h.lacks("The terminal is in use")
	h.click(" Resume ")
	runJobs(t, h.b.app, core)
	h.click("End it and resume")
	accepted, agreed := coreCalls(t, `,"ended":{"code":0}`, restartAccepted)
	runJobs(t, h.b.app, accepted)
	if got := agreed(); !strings.Contains(got, "restart --json -- "+sceneMember) || !strings.Contains(got, `"seen":["7 a"]`) {
		t.Fatalf("calls %s", got)
	}
}

// A yes counts only for what the question named: when more runs by then, the
// board ends nothing and asks about that.
func TestAChangedTerminalIsAskedAboutAgain(t *testing.T) {
	for _, way := range []string{"restart", "reset"} {
		t.Run(way, func(t *testing.T) {
			h := newHostedTerminal(t, "$ ")
			h.answered(located{kind: locatedStream, term: memberTerm{shell: true}})
			calls := filepath.Join(t.TempDir(), "calls")
			core := func(running string) *Core {
				return fakeTMT(t, `case "$1" in
restart) `+shellBusy+` ;;
*) request=$(cat); printf '%s\n' "$request" >> '`+calls+`'
case "$request" in
*'"check":true'*) printf '%s\n' '{"reset":false,"silent":false,"shell":true,"running":["`+running+`"],"seen":["7 `+running+`"]}' ;;
*terminal.reset*) printf '%s\n' '{"error":{"code":"TERMINAL_CHANGED","message":"The terminal of worker changed."}}'; exit 1 ;;
*) printf '%s\n' '{"operations":[]}' ;;
esac ;;
esac`)
			}
			yes := "End it and resume"
			if way == "reset" {
				yes = "Reset terminal"
				h.b.app.resetFramed()
			} else {
				h.click(" Resume ")
			}
			runJobs(t, h.b.app, core("sleep"))
			h.shows("sleep")
			h.rested()
			h.input("\x1b[B")
			h.rested()
			h.input("\r")
			changed := core("claude")
			runJobs(t, h.b.app, changed)
			runJobs(t, h.b.app, changed) // The board reads the terminal again.
			h.shows("claude", yes, "› Cancel")
			if got := readText(t, calls); strings.Count(got, `"seen":["7 sleep"]`) != 1 || strings.Contains(got, `"seen":["7 claude"]`) {
				t.Fatalf("calls %s", got)
			}
		})
	}
}

// Edit asks the same question, over the terminal, and goes on with what was
// chosen in it.
func TestARestartFromEditAsksAboutTheShell(t *testing.T) {
	h := newHostedTerminal(t, "$ ")
	h.answered(located{kind: locatedStream, term: memberTerm{shell: true}})
	h.b.app.closeMemberFrame()
	core := fakeTMT(t, `case "$1" in
restart) `+shellBusy+` ;;
ls) printf '%s\n' '{"identities":[{"id":"`+sceneMember+`","name":"worker"}]}' ;;
*) printf '%s\n' '{"reset":false,"silent":false,"shell":true,"running":["sleep"],"seen":["7 a"]}' ;;
esac`)
	config, _ := configAt(t, "")
	h.b.app.newMember = &newMemberForm{shown: true, stage: memberStageLaunching, loaded: &launchLoaded{config: config}, edit: &memberEdit{}}
	h.b.app.applyMemberEdit(&editPlan{target: editTarget{id: sceneMember, name: "worker", observation: Obj()},
		runtime: &restartRequest{identity: sceneMember, driver: "codex", model: "two", whenIdle: true}})
	runJobs(t, h.b.app, core)
	if h.b.app.newMember != nil || !h.b.app.isFramed() {
		t.Fatalf("frame %t, Edit %+v", h.b.app.isFramed(), h.b.app.newMember)
	}
	h.shows("The terminal is in use", "sleep runs in the shell of", "› Cancel", "End it and resume")
	h.click("End it and resume")
	accepted, agreed := coreCalls(t, `,"ended":{"code":0}`, restartAccepted)
	runJobs(t, h.b.app, accepted)
	if got := agreed(); !strings.Contains(got, "restart --driver=codex --model=two --json -- "+sceneMember) {
		t.Fatalf("calls %s", got)
	}
}

// The question takes the keys, and none of them reaches the shell.
func TestTheQuestionAboutAShellIsAnsweredWithKeys(t *testing.T) {
	h := newHostedTerminal(t, "$ ")
	h.answered(located{kind: locatedStream, term: memberTerm{shell: true}})
	h.sent()
	core, _ := coreCalls(t, `,"foreground":"shell"`, shellBusy)
	h.b.app.relaunchFramed(ptyprotocol.RelaunchResume, nil)
	runJobs(t, h.b.app, core)
	// An Enter that comes with the question answers nothing, on either choice.
	h.input("\r")
	h.shows("The terminal is in use", "› Cancel")
	h.input("\x1b[B")
	h.input("\r")
	h.shows("The terminal is in use", "› End it and resume")
	if len(h.b.app.jobs) != 0 {
		t.Fatal("an early Enter went on")
	}
	h.input("\x1b[A")
	h.shows("› Cancel")
	h.rested()
	h.input("x")
	h.shows("The terminal is in use")
	h.rested()
	h.input("\x1b[B")
	h.shows("› End it and resume")
	h.rested()
	// Frames that come meanwhile do not start the pause again.
	h.draw()
	h.draw()
	h.input("\r")
	accepted, agreed := coreCalls(t, `,"ended":{"code":0}`, restartAccepted)
	runJobs(t, h.b.app, accepted)
	if got := agreed(); !strings.Contains(got, "restart --json -- "+sceneMember) || !strings.Contains(got, `"seen":["7 a"]`) || h.sent() != "" {
		t.Fatalf("calls %s", got)
	}
}

func resetCore(t *testing.T, check, reset string) (*Core, func() string) {
	calls := filepath.Join(t.TempDir(), "calls")
	core := fakeTMT(t, `request=$(cat); printf '%s\n' "$request" >> '`+calls+`'
case "$request" in
*capabilities*) printf '%s\n' '{"operations":["terminal.stream","terminal.reset"]}' ;;
*'"check":true'*) printf '%s\n' '`+check+`' ;;
*terminal.reset*) printf '%s\n' '`+reset+`' ;;
*) printf '%s\n' '{"identityId":"`+sceneMember+`","host":"pty","socket":"/private/test.sock","pane":"pty_test","paused":false}' ;;
esac`)
	return core, func() string { return readText(t, calls) }
}

// Reset says what it ends before it does, and a silent terminal says so.
func TestResetNamesWhatItEnds(t *testing.T) {
	for name, each := range map[string]struct{ check, says, sends string }{
		"agent":  {`{"identityId":"i","reset":false,"silent":false,"shell":false,"running":["claude"]}`, "This ends claude.", ""},
		"shell":  {`{"identityId":"i","reset":false,"silent":false,"shell":true,"running":["vim"]}`, "This ends vim and the shell.", ""},
		"silent": {`{"identityId":"i","reset":false,"silent":true,"shell":false,"running":[]}`, "The terminal does not answer.", `"silent":true`},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHostedTerminal(t, "ready")
			h.answered(located{kind: locatedStream})
			core, calls := resetCore(t, each.check, `{"identityId":"i","reset":true,"silent":false,"shell":false,"running":[]}`)
			h.click("▾ Session")
			h.click("Reset terminal…")
			runJobs(t, h.b.app, core)
			h.shows(each.says, "worker stays,", "› Cancel", "Reset terminal")
			if name == "shell" {
				h.lacks("The last turn may be lost.")
			} else {
				h.shows("The last turn may be lost.")
			}
			if got := calls(); strings.Count(got, "terminal.reset") != 1 {
				t.Fatalf("calls before the answer: %s", got)
			}
			h.rested()
			h.input("\x1b[B")
			h.rested()
			h.input("\r")
			runJobs(t, h.b.app, core)
			if got := calls(); strings.Count(got, "terminal.reset") != 2 || strings.Contains(got, `"silent":true`) != (each.sends != "") {
				t.Fatalf("calls %s", got)
			}
		})
	}
}

// Core gets no answer from the terminal: the bar says so and has the way out.
func TestATerminalThatDoesNotAnswerOffersReset(t *testing.T) {
	h := newHostedTerminal(t, "still here")
	h.answered(located{kind: locatedStream})
	h.b.app.terminal.silent = sceneMember
	h.shows("◌ no answer", "Reset terminal…", "still here")
	// Reset ended it: the member can be started from here.
	h.b.app.applyTerminalLocated(sceneMember, located{kind: locatedNoStream})
	h.b.app.terminal.silent = ""
	h.shows("○ ended", " Resume ", " New ")
}

// An input method draws its text at the real cursor, which stands at the
// program's while the terminal takes the typing (#5590, #9080).
func TestTheRealCursorFollowsTheProgram(t *testing.T) {
	h := newHostedTerminal(t, "\x1b[2J\x1b[4;7H")
	h.answered(located{kind: locatedStream})
	want := func(shown bool) {
		t.Helper()
		h.draw()
		// The program's screen is below the bar.
		if at := h.b.Cursor(); at == nil || at.X != 6 || at.Y != 4 || at.Shown != shown {
			t.Fatalf("cursor %+v, want 6,4 shown %v", at, shown)
		}
	}
	want(true)
	h.output("\x1b[?25l")
	want(false)
	h.click("▾ Session")
	h.draw()
	if at := h.b.Cursor(); at != nil {
		t.Fatalf("a menu takes the keys, but the cursor is at %+v", at)
	}
	h.input("\x1b")
	want(false)
}

// Settings leads to Actions by keyboard, and is gone once a terminal shows.
func TestAFrameLeavesNoSettingsBehind(t *testing.T) {
	h := newHostedTerminal(t, "ready")
	h.b.app.openHelp(true)
	h.b.app.openMemberFrame(sceneMember)
	if h.b.app.help != nil {
		t.Fatal("Settings stayed open under the terminal")
	}
}
