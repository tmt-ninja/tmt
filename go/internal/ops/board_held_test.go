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

func TestAReloadCarriesTheTerminalWithTheKeys(t *testing.T) {
	h := newHostedTerminal(t, "ready")
	h.b.layer = "default"
	upgrade, program := upgradeUnder(t, h.b.app)
	directory := h.b.app.reload.directory
	upgrade()
	now := time.Now()
	if h.b.ReloadDue(now.Add(reloadIdle/2), now) {
		t.Fatal("the reload must wait for a quiet moment")
	}
	if !h.b.ReloadDue(now.Add(reloadIdle), now) {
		t.Fatalf("an open terminal holds the reload: %q", h.b.app.reloadWaiting())
	}
	carried := takeResume(directory, os.Getpid(), nowMS())
	if carried == nil || carried.typing == nil || !carried.typing.framed || carried.typing.terminal != sceneMember {
		t.Fatalf("carried %+v", carried)
	}
	reloadsAsProgram(t, h.b, program)

	// The next board opens the terminal, and it gets what was typed meanwhile.
	next := newHostedTerminal(t, "ready")
	next.b.app.closeMemberFrame()
	next.b.app.pendingTyping = carried.typing
	next.b.app.pendingTyping.since = now
	next.b.Input(tui.KeyInputEvent(tui.CharKey('q'), tui.KeyModNone))
	if next.b.app.isFramed() || next.b.Quit() {
		t.Fatal("a key went to the board and not to the terminal")
	}
	next.b.restoreTyping(now)
	if !next.b.app.isFramed() || next.b.app.pendingTyping != nil {
		t.Fatal("the terminal is not open again")
	}
}

func TestATerminalStateThatOnlyThisProcessKnowsHoldsAReload(t *testing.T) {
	for name, keep := range map[string]func(a *boardApp){
		"menu":     func(a *boardApp) { a.terminal.setMenu(ptr(menuSession)) },
		"pressed":  func(a *boardApp) { a.terminal.pressed = true },
		"scrolled": func(a *boardApp) { a.terminal.view(sceneMember).screen.Scrolled = 3 },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHostedTerminal(t, "ready")
			upgrade, _ := upgradeUnder(t, h.b.app)
			upgrade()
			keep(h.b.app)
			now := time.Now()
			if h.b.ReloadDue(now.Add(time.Minute), now) || !strings.Contains(h.b.app.reloadWaiting(), "leave the terminal") {
				t.Fatalf("the reload would lose it: %q", h.b.app.reloadWaiting())
			}
		})
	}
}

func TestACarriedTerminalThatIsGoneSaysSo(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	now := time.Now()
	a.pendingTyping = &carriedTyping{framed: true, terminal: "pty_gone", since: now}
	b.Input(tui.PasteInputEvent("words"))
	b.restoreTyping(now.Add(carriedTypingWait / 2))
	if a.pendingTyping == nil {
		t.Fatal("gave up too soon")
	}
	b.restoreTyping(now.Add(carriedTypingWait))
	if a.pendingTyping != nil || !strings.Contains(a.terminals.lost, "Your typing was not sent.") {
		t.Fatalf("the person must know: %q", a.terminals.lost)
	}
}

func TestAReloadCarriesTalkDrafts(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	b := &BoardSession{app: a, layer: "default"}
	upgrade, program := upgradeUnder(t, a)
	directory := a.reload.directory
	key := draftKey{"33333333-3333-4333-8333-333333333333", sceneMember}
	text := tui.NewEditor("")
	text.InsertFolded("quoted words", "Quote · worker", messageLimit)
	text.Insert("\n\nmy answer 草稿", messageLimit) // Wide text is test data.
	text.InsertFolded("a long\npaste", "Pasted · 2 lines", messageLimit)
	text.Key(plainKey(tui.KeyCode{Kind: tui.KeyLeft}), 80, messageLimit)
	quote := quoteSource{exact: true, start: 3, end: 15, key: messageKey{"s", "l", "q", "r", exchangeReply}}
	a.composer.drafts = map[draftKey]composerDraft{key: {text: text, keepReply: true, inlineQuotes: map[uint64]quoteSource{text.Folds()[0].ID: quote}}}
	upgrade()
	if !b.ReloadDue(time.Now().Add(time.Minute), time.Time{}) {
		t.Fatal("a draft that is carried does not hold the reload")
	}
	carried := takeResume(directory, os.Getpid(), nowMS())
	if carried == nil {
		t.Fatal("no state was written before the board ended")
	}
	next := sceneBoard(t, boardLooks()[0].look)
	next.pendingResume = carried
	next.restorePending()
	got, ok := next.composer.drafts[key]
	if !ok || !got.text.Equal(&text) || !got.keepReply || len(got.inlineQuotes) != 1 || got.inlineQuotes[text.Folds()[0].ID] != quote {
		t.Fatalf("carried %+v", got)
	}
	next.composeTalk(*next.workspace.Selected, "worker", "product")
	if next.input == nil || next.input.text.String() != text.String() {
		t.Fatalf("the message opens as %+v", next.input)
	}
	reloadsAsProgram(t, b, program)
}

func TestAChangeToAnOlderVersionHoldsWhatItWouldLose(t *testing.T) {
	older := func(t *testing.T, a *boardApp) {
		root, program := launcherInstall(t)
		a.reload = watchOver(program, t.TempDir(), 1_000)
		installLauncher(t, filepath.Join(root, "two", "tmt-ops"), "an older version")
		flipCurrent(t, root, "two")
	}
	later := time.Now().Add(time.Minute)
	h := newHostedTerminal(t, "ready")
	older(t, h.b.app)
	if h.b.ReloadDue(later, time.Time{}) || !strings.Contains(h.b.app.reloadWaiting(), "leave the terminal") {
		t.Fatalf("the open terminal would close: %q", h.b.app.reloadWaiting())
	}
	a := sceneBoard(t, boardLooks()[0].look)
	b := &BoardSession{app: a, layer: "default"}
	older(t, a)
	a.composer.drafts = map[draftKey]composerDraft{{sceneMember, sceneMember}: {text: tui.NewEditor("unsent")}}
	if b.ReloadDue(later, time.Time{}) || !strings.Contains(a.reloadWaiting(), "a message to ") {
		t.Fatalf("the draft would be lost: %q", a.reloadWaiting())
	}
	a.composer.drafts = nil
	if !b.ReloadDue(later, time.Time{}) || !b.RestartsOlder() {
		t.Fatal("an idle board changes to the older version, in the terminal's first modes")
	}
}

func TestAnUpgradeKeepsADraftItCannotCarryUntilThePersonAgrees(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	upgrade, program := upgradeUnder(t, a)
	a.reload.directory = "" // Nowhere to write the draft.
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
		if frame := b.Draw(width, 30); !bufferContains(frame, "reload waiting · a message to worker · ^P Reload now") {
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

func TestAWelcomeDialogClosedUnchangedHoldsNoReload(t *testing.T) {
	for name, change := range map[string]string{"unchanged": "", "changed": "x"} {
		t.Run(name, func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			b := &BoardSession{app: a}
			upgrade, _ := upgradeUnder(t, a)
			a.driverKeys = &KeyObservation{Driver: KeyHosted, ShowGuide: true,
				Settings: DriverKeys{Back: &DriverKey{Key: "C-g", Action: KeyAction{Kind: KeyBack}}}}
			a.editTerminalKey("back", true)
			if frame := b.Draw(120, 30); !bufferContains(frame, "Welcome · TMT hosted") {
				t.Fatalf("no Welcome dialog:\n%s", screenOf(a, 120, 30))
			}
			if change != "" {
				a.terminalKeys.state.Focus = tui.Focus{Kind: tui.FocusField}
				typeText(a, change)
			}
			pressKey(a, tui.KeyEsc, 0)
			if a.terminalKeys != nil {
				t.Fatal("Esc must close the dialog")
			}
			upgrade()
			due := b.ReloadDue(time.Now().Add(time.Minute), time.Time{})
			if due != (change == "") {
				t.Fatalf("reload due %v; waiting %q", due, a.reloadWaiting())
			}
			if frame := b.Draw(80, 30); !due && !bufferContains(frame, "reload waiting · a terminal key · ^P Reload now") {
				t.Fatalf("the bottom line does not name the key:\n%s", screenOf(a, 80, 30))
			}
		})
	}
}

func TestAHeldReloadNamesOneAndCountsTheRest(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	upgrade, _ := upgradeUnder(t, a)
	a.cron.draft, a.orch.form = &cronDraft{}, &orchPlanForm{}
	upgrade()
	a.reload.poll(time.Now().Add(time.Minute))
	if got := a.reloadWaiting(); got != "reload waiting · a timer and 1 more · ^P Reload now" {
		t.Fatal(got)
	}
	a.cron.draft, a.orch.form = nil, nil
	a.reload.uncarried = true
	a.composer.drafts = map[draftKey]composerDraft{{sceneMember, sceneMember}: {text: tui.NewEditor("x")}}
	a.snapshot().Roster.Members[sceneMember].Name = strings.Repeat("long", 20)
	if got := a.reloadWaiting(); !strings.HasSuffix(got, " · ^P Reload now") || len([]rune(got)) > 74 {
		t.Fatal(got)
	}
}

func TestEverythingKeptUnsentHoldsAReload(t *testing.T) {
	for name, keep := range map[string]func(a *boardApp){
		"terminal panel": func(a *boardApp) {
			id := "pty_test"
			row, _ := terminalTarget(*a.workspace.Selected, id)
			a.terminals.members = map[string]*terminalMember{sceneMember: {rows: []terminalRow{{id: id, number: 1}}}}
			a.workspace.Selected, a.terminals.typing = &row, &id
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
		"terminal key":    func(a *boardApp) { a.terminalKeysDraft = &terminalKeysForm{prefix: true} },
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
