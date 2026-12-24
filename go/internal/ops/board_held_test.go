package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// upgradeUnder watches a two-release install and then replaces the running
// release the way an upgrade does: the current link moves and the release
// directory this board started from is removed.
func upgradeUnder(t *testing.T, a *boardApp) (upgrade func(), program string) {
	t.Helper()
	root, program := launcherInstall(t)
	a.reload = watchOver(program, t.TempDir(), 1_000)
	return func() {
		flipCurrent(t, root, "two")
		if err := os.RemoveAll(filepath.Join(root, "one")); err != nil {
			t.Fatal(err)
		}
	}, program
}

func reloadsAsProgram(t *testing.T, b *BoardSession, program string) {
	t.Helper()
	var ran *reloadLauncher
	b.exec = func(launcher *reloadLauncher) error { ran = launcher; return os.ErrPermission }
	_ = b.Restart()
	if ran == nil || ran.program != program {
		t.Fatalf("restarted as %+v", ran)
	}
}

func TestAnUpgradeLeavesAFullScreenTerminalOpenAndTyping(t *testing.T) {
	h := newHostedTerminal(t, "ready")
	upgrade, program := upgradeUnder(t, h.b.app)
	upgrade()
	now := time.Now()
	if h.b.ReloadDue(now.Add(time.Minute), now) || !h.b.Tick(now) {
		t.Fatal("the upgrade must wait for the terminal and show at once")
	}
	if !bufferContains(h.draw(), "reload waiting · ") {
		t.Fatal("the header must say that a reload waits")
	}
	h.input("q")
	h.input("x")
	if got := h.sent(); got != "qx" || !h.b.app.isFramed() || h.b.Quit() {
		t.Fatalf("the member got %q", got)
	}
	h.input("\x07")
	left := now.Add(2 * time.Minute)
	if h.b.app.isFramed() || h.b.ReloadDue(left.Add(reloadIdle/2), left) {
		t.Fatal("the reload must wait for a quiet moment after the terminal")
	}
	if !h.b.ReloadDue(left.Add(reloadIdle), left) {
		t.Fatal("an idle board reloads once the terminal is left")
	}
	reloadsAsProgram(t, h.b, program)
}

func TestAnUpgradeKeepsAnUnsentDraftUntilThePersonAgrees(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	upgrade, program := upgradeUnder(t, a)
	target := *a.workspace.Selected
	a.composeTalk(target, "worker", "product")
	typeText(a, "unsent words")
	pressKey(a, tui.KeyEsc, 0)
	if a.input != nil || len(a.composer.drafts) != 1 {
		t.Fatalf("no kept draft: %+v", a.composer.drafts)
	}
	upgrade()
	later := time.Now().Add(time.Minute)
	due := func() bool { return b.ReloadDue(later, time.Time{}) }
	if due() {
		t.Fatal("the reload dropped an unsent draft")
	}
	for _, width := range []uint16{80, 120, 200} {
		if frame := b.Draw(width, 30); !bufferContains(frame, "reload waiting · unsent text · ^P Reload now") {
			t.Fatalf("no way to reload at %d columns:\n%s", width, screenOf(a, width, 30))
		}
	}
	ask := func() {
		a.key(tui.KeyEvent{Code: tui.CharKey('p'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
		typeText(a, "reload now")
		pressKey(a, tui.KeyEnter, 0)
		if a.confirm == nil || !strings.Contains(strings.Join(a.confirm.lines, "\n"), "a message to worker") {
			t.Fatalf("Reload now must name what is lost: %+v", a.confirm)
		}
		b.Draw(120, 30)
	}
	ask()
	pressKey(a, tui.KeyEnter, 0) // Cancel has the focus.
	if a.confirm != nil || due() || len(a.composer.drafts) != 1 {
		t.Fatal("Cancel must keep the draft and the wait")
	}
	ask()
	pressKey(a, tui.KeyLeft, 0)
	pressKey(a, tui.KeyEnter, 0)
	// Text written after the answer is not part of it.
	a.composeTalk(target, "worker", "product")
	if due() {
		t.Fatal("an open message holds the reload")
	}
	pressKey(a, tui.KeyEsc, 0)
	if due() {
		t.Fatal("a draft kept after the answer asks again")
	}
	ask()
	pressKey(a, tui.KeyLeft, 0)
	pressKey(a, tui.KeyEnter, 0)
	if !due() {
		t.Fatal("the person agreed to reload now")
	}
	reloadsAsProgram(t, b, program)
}

func TestEverythingKeptUnsentHoldsAReload(t *testing.T) {
	for name, keep := range map[string]func(a *boardApp){
		"terminal panel": func(a *boardApp) {
			id := "pty_test"
			row, _ := terminalTarget(*a.workspace.Selected, id)
			a.terminals.members = map[string]*terminalMember{sceneMember: {rows: []terminalRow{{id: id, number: 1}}}}
			a.workspace.Selected, a.terminals.typing = &row, &id
		},
		"message": func(a *boardApp) {
			a.composer.drafts = map[draftKey]composerDraft{{"me", sceneMember}: {text: tui.NewEditor("x")}}
		},
		"checklist item": func(a *boardApp) {
			draft := addNotesDraft()
			draft.fields[0].Insert("x", 10)
			a.notes.keep(checklistKey{member: sceneMember}, draft)
		},
		"squad checklist": func(a *boardApp) { a.roomChecklist = &roomChecklist{draft: &roomDraft{title: "x"}} },
		"agent question":  func(a *boardApp) { a.providerAnswer.draft = &formDraft{questions: []formAnswer{{choices: []int{0}}}} },
		"label studio":    func(a *boardApp) { a.labelStudio = &labelStudio{} },
		"form answer": func(a *boardApp) {
			menu := &glanceMenu{id: "q", options: []glanceOption{{label: "Other", text: true}}}
			a.setGlance(sceneMember, &memberGlance{phase: "menu", answerable: true, menu: menu})
			a.glance.follow(sceneMember, menu, 0)
			a.glance.text.Insert("x", 10)
		},
		"form":            func(a *boardApp) { a.form = &workspaceDraft{} },
		"new agent":       func(a *boardApp) { a.newMember = &newMemberForm{} },
		"set aside agent": func(a *boardApp) { a.keptMembers = []*newMemberForm{{}} },
		"idle alert":      func(a *boardApp) { a.idleEditor = &idleEditor{} },
		"timer":           func(a *boardApp) { a.cron.draft = &cronDraft{} },
		"rule":            func(a *boardApp) { a.orch.form = &orchPlanForm{} },
		"terminal key":    func(a *boardApp) { a.terminalKeysDraft = &terminalKeysForm{} },
		"snapshot name":   func(a *boardApp) { a.recovery = &recoveryController{reopened: true} },
		"running command": func(a *boardApp) { a.standalone.page = &runPage{kind: runPageRunning} },
		"command result":  func(a *boardApp) { a.standalone.page = &runPage{kind: runPageFinished} },
		"palette":         func(a *boardApp) { a.openPalette() },
	} {
		t.Run(name, func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			b := &BoardSession{app: a}
			upgrade, _ := upgradeUnder(t, a)
			upgrade()
			later := time.Now().Add(time.Minute)
			if !b.ReloadDue(later, time.Time{}) {
				t.Fatal("nothing holds this reload")
			}
			keep(a)
			if b.ReloadDue(later, time.Time{}) || a.reloadWaiting() == "" {
				t.Fatal("the reload would lose it")
			}
		})
	}
	a := sceneBoard(t, boardLooks()[0].look)
	a.notes.keep(checklistKey{member: sceneMember}, addNotesDraft())
	a.providerAnswer.draft = &formDraft{questions: []formAnswer{{}}}
	if held := a.held(); held.open || held.terminal || len(held.unsent) != 0 {
		t.Fatalf("empty drafts hold nothing: %+v", held)
	}
}

// A long wait can meet a second upgrade halfway: the board stays until the
// launcher runs again.
func TestAWaitingReloadNeedsARunnableLauncher(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	upgrade, program := upgradeUnder(t, a)
	upgrade()
	later := time.Now().Add(time.Minute)
	a.reload.poll(later)
	target, err := os.Readlink(program)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	if b.ReloadDue(later, time.Time{}) {
		t.Fatal("reloaded into a missing launcher")
	}
	if err := os.Symlink(target, program); err != nil {
		t.Fatal(err)
	}
	if !b.ReloadDue(later, time.Time{}) {
		t.Fatal("the launcher is back")
	}
}
