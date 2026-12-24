package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const focusTerminal = "term_03030303030303030303030303030303"

func addTerminal(a *boardApp, member OpsTarget, id string) OpsTarget {
	a.terminals.add(member.Identity, listedTerminal{id: id, socket: "/tmp/" + id + ".sock"})
	target, _ := terminalTarget(member, id)
	return target
}

// Each board refresh dropped a selected terminal for the first row, and the
// next letters ran as shortcuts (#8862).
func TestABoardRefreshLeavesTheKeysInTheTerminal(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	refresh := func() {
		t.Helper()
		job, ok := board.Reload()
		if !ok {
			t.Fatal("no refresh is due")
		}
		board.Apply(job.Run(core))
		board.Draw(200, 50)
	}
	refresh()
	a := board.app
	target := addTerminal(a, memberTarget(ptr(sceneRoom), sceneMember), focusTerminal)
	a.workspace.Selected = &target
	a.terminalType()
	refresh()
	if selected := a.workspace.Selected; *selected != target || !a.typingSelectedTerminal() {
		t.Fatalf("after a refresh: selected %+v, typing %v", selected, a.terminals.typing)
	}
	board.Input(tui.KeyInputEvent(tui.CharKey('N'), 0))
	if a.input != nil || a.modalOpen() || a.terminal.held == nil {
		t.Fatal("a letter for the terminal ran as a shortcut")
	}
	// Its member leaves the board.
	a.view.home.workspace.Roster.Squads = nil
	a.keepSelection(&OpsRoster{MembershipComplete: true, Observation: ObservationComplete})
	for _, letter := range "qN/" {
		board.Input(tui.KeyInputEvent(tui.CharKey(letter), 0))
		if a.quit || a.input != nil || a.searching || a.modalOpen() || a.notice == nil || !strings.Contains(a.notice.text, "Esc goes back to the list") {
			t.Fatalf("%q acted on the board, notice %+v", letter, a.notice)
		}
	}
	board.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, 0))
	board.Input(tui.KeyInputEvent(tui.CharKey('/'), 0))
	if !a.searching {
		t.Fatal("the list does not get its keys back")
	}
}

func TestTheSelectionStaysOnEveryKindOfRowThatExists(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	roster := &a.snapshot().Roster
	member := memberTarget(ptr(sceneRoom), sceneMember)
	terminal := addTerminal(a, member, focusTerminal)
	a.saved.rows = []savedRow{{terminalID: "saved", placement: savedPlacement{kind: TargetLocalTerminals}}}
	gone, _ := terminalTarget(member, "term_gone")
	elsewhere, pooled := member, memberTarget(nil, sceneMember)
	elsewhere.Room = "99999999-9999-4999-8999-999999999999"
	moved, _ := terminalTarget(elsewhere, focusTerminal)
	for name, tc := range map[string]struct{ from, want OpsTarget }{
		"squad":                   {squadTarget(sceneRoom), squadTarget(sceneRoom)},
		"pool":                    {OpsTarget{Kind: TargetPool}, OpsTarget{Kind: TargetPool}},
		"member":                  {member, member},
		"terminal":                {terminal, terminal},
		"saved terminal":          {OpsTarget{Kind: TargetSavedTerminal, Terminal: "saved"}, OpsTarget{Kind: TargetSavedTerminal, Terminal: "saved"}},
		"local":                   {OpsTarget{Kind: TargetLocalTerminals}, OpsTarget{Kind: TargetLocalTerminals}},
		"closed terminal":         {gone, member},
		"member of another squad": {elsewhere, member},
		"member left the pool":    {pooled, member},
		"terminal of a moved one": {moved, terminal},
	} {
		a.workspace.Selected = &tc.from
		a.keepSelection(roster)
		if got := a.workspace.Selected; got == nil || *got != tc.want {
			t.Errorf("%s: selected %+v, want %+v", name, got, tc.want)
		}
	}
	lost := OpsTarget{Kind: TargetSavedTerminal, Terminal: "removed"}
	a.workspace.Selected = &lost
	if a.keepSelection(roster); a.workspace.Selected != nil {
		t.Fatal("a removed row stays selected")
	}
	partial := *roster
	partial.MembershipComplete, partial.Squads = false, nil
	a.workspace.Selected = &member
	if a.keepSelection(&partial); a.workspace.Selected == nil {
		t.Fatal("a partial read moves the selection")
	}
}

func openingHost(t *testing.T) *hostedTerminal {
	a := sceneBoard(t, boardLooks()[0].look)
	builtIn(a)
	a.focus = 0
	h := &hostedTerminal{t: t, b: &BoardSession{app: a}}
	h.draw()
	h.input("t")
	return h
}

func TestANewTerminalHasTheKeysAtOnce(t *testing.T) {
	h := openingHost(t)
	a := h.b.app
	h.input("q")
	h.input("/")
	core, _ := recordingTMT(t, `{"terminalId":"`+focusTerminal+`","socket":"/tmp/t3.sock","busy":false,"createdMs":3,"shell":"zsh"}`)
	runJobs(t, a, core)
	if !a.typingSelectedTerminal() || a.quit || a.searching || a.notice != nil {
		t.Fatalf("selected %+v, typing %v, quit %v, searching %v", a.workspace.Selected, a.terminals.typing, a.quit, a.searching)
	}
	h.draw()
	h.link = h.b.SyncTerminal()
	h.input("N")
	h.link.Snapshot(ptyprotocol.Size{Cols: 40, Rows: 10}, []byte("ready"))
	h.show()
	h.input("s")
	if got := h.sent(); got != "q/Ns" {
		t.Fatalf("the new terminal got %q", got)
	}
}

func TestLettersForATerminalThatDidNotOpenRunNothing(t *testing.T) {
	h := openingHost(t)
	a := h.b.app
	runJobs(t, a, fakeTMT(t, `cat >/dev/null; printf '%s\n' '{"error":{"code":"TERMINAL_LIMIT","message":"limit"}}'; exit 1`))
	h.input("q")
	h.input("\x1b[200~text\x1b[201~")
	if a.quit || a.input != nil || a.notice == nil || a.notice.text != "No terminal opened: This member already has 8 terminals. Esc goes back to the list." {
		t.Fatalf("quit %v, input %v, notice %+v", a.quit, a.input != nil, a.notice)
	}
}

func TestAnotherRowChosenWhileATerminalOpensKeepsTheKeys(t *testing.T) {
	h := openingHost(t)
	a := h.b.app
	// A click chooses the row; it ends the run of typing that t began.
	a.workspaceSelect(0)
	a.typed = typedRun{}
	chosen := *a.workspace.Selected
	core, _ := recordingTMT(t, `{"terminalId":"`+focusTerminal+`","socket":"/tmp/t3.sock","busy":false,"createdMs":3,"shell":"zsh"}`)
	runJobs(t, a, core)
	if *a.workspace.Selected != chosen || a.typingHere() {
		t.Fatalf("selected %+v, typing %v", a.workspace.Selected, a.typingHere())
	}
	h.input("/")
	if !a.searching {
		t.Fatal("the board does not have the keys")
	}
}

func TestAPasteIntoAOneLineFieldIsNeverDropped(t *testing.T) {
	for pasted, want := range map[string]string{
		"name\n": "name", "name\r\n": "name", "name \t\n\n": "name", "two\r\nlines": "two lines", "a\tb\nc": "a b c", " lead": " lead", "end ": "end ", "\n": "", "測試\n": "測試", "\x1b[31mred\x1b[0m\n": "red",
	} {
		if got := pastedLine(pasted); got != want {
			t.Errorf("%q became %q, want %q", pasted, got, want)
		}
	}
	a := sceneBoard(t, boardLooks()[0].look)
	a.input = &boardInput{prompt: "Name", text: tui.NewEditor("")}
	a.paste("two\nlines\n")
	if got := a.input.text.String(); got != "two lines" {
		t.Fatalf("the field holds %q", got)
	}
	a.input = nil
	a.openGoTo()
	if a.menu == nil || a.menu.find == nil {
		t.Fatal("no Go to field")
	}
	a.paste("lead\n")
	if got := a.menu.find.editor.String(); got != "lead" {
		t.Fatalf("Go to holds %q", got)
	}
}
