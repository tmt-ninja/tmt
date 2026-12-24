package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func typeText(app *boardApp, text string) {
	for _, r := range text {
		app.key(plainKey(tui.CharKey(r)))
	}
}

func TestComposerActionRetainedDraft(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.tab = TabAgents
	app.kept.supported = ptr(true)
	app.skills.hold(sceneMember, nil, time.Now())
	app.composeMessage()
	typeText(app, "draft stays")
	pressKey(app, tui.KeyEsc, 0)
	drawScene(app)
	hit := app.composerActions.keep
	if hit.IsEmpty() || app.input != nil {
		t.Fatal("missing Keep reply on unfocused draft")
	}
	click := tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.X, Row: hit.Y}
	app.mouse(click)
	if app.input == nil || !app.input.keepReply || app.input.text.String() != "draft stays" {
		t.Fatal("click must focus the retained draft and toggle Keep reply")
	}
	drawScene(app)
	click.Column = app.composerActions.keep.X
	app.mouse(click)
	if app.input == nil || app.input.keepReply {
		t.Fatal("second click must turn off Keep reply")
	}
	app.input.text = tui.NewEditor("!! echo test")
	pressKey(app, tui.KeyEsc, 0)
	drawScene(app)
	if !app.composerActions.keep.IsEmpty() {
		t.Fatal("retained command must not offer Keep reply")
	}
}

func TestComposerActionClicks(t *testing.T) {
	for _, width := range []uint16{160, 80} {
		app := sceneBoard(t, boardLooks()[0].look)
		app.tab = TabAgents
		app.kept.supported = ptr(true)
		app.skills.hold(sceneMember, nil, time.Now())
		app.composeMessage()
		typeText(app, "draft stays")
		draw := func() *tui.Buffer {
			b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
			app.renderFrame(b)
			return b
		}
		buf := draw()
		hits := app.composerActions
		if hits.keep.IsEmpty() || hits.checklist.IsEmpty() {
			lines, _ := encodeFrame(buf)
			t.Fatalf("%d columns: missing actions %+v\n%s", width, hits, strings.Join(lines, "\n"))
		}
		if width == 160 {
			keep := snapshotSurface(buf, "keep", hits.keep).text
			checklist := snapshotSurface(buf, "checklist", hits.checklist).text
			if keep != app.composerKeepReplyKey()+" keep reply" || checklist != "^L checklist" {
				t.Fatalf("click areas must match the full labels, got %q and %q", keep, checklist)
			}
		}
		point := func(k tui.MouseEventKind, r tui.Rect) {
			app.mouse(tui.MouseEvent{Kind: k, Button: tui.MouseLeft, Column: r.Right() - 1, Row: r.Y})
		}
		for _, r := range []tui.Rect{hits.checklist, hits.keep} {
			point(tui.MouseMoved, r)
			if !draw().At(r.X, r.Y).Modifier.Contains(tui.ModifierUnderlined) {
				t.Fatalf("%d columns: missing hover on %v", width, r)
			}
		}
		point(tui.MouseDown, hits.keep)
		if app.input == nil || !app.input.keepReply || app.input.text.String() != "draft stays" {
			t.Fatalf("%d columns: keep click changed draft or missed", width)
		}
		draw()
		point(tui.MouseDown, app.composerActions.checklist)
		if app.notesOverlay == nil || !app.notesModal() || app.rightTab != RightTalk || app.input == nil || !app.input.keepReply || app.input.text.String() != "draft stays" {
			t.Fatalf("%d columns: checklist did not preserve draft", width)
		}
	}
}

func TestTalkCursorAndRetainedMention(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.references.agents = map[string]inventoryAgent{sceneMember: {name: "worker", canonical: "worker"}}
	app.skills.hold(sceneMember, nil, time.Now())
	board := &BoardSession{app: app}
	app.composeMessage()
	const raw = "Keep #tmt:worker raw #tmt:unknown"
	typeText(app, raw)
	if !bufferContains(board.Draw(160, 36), raw) || board.Cursor() == nil {
		t.Fatal("focused draft must show its raw source and caret")
	}
	pressKey(app, tui.KeyEsc, 0)
	if !bufferContains(board.Draw(160, 36), "Keep worker raw #tmt:unknown") || board.Cursor() != nil {
		t.Fatal("unfocused draft must show resolved names and hide its caret")
	}
	app.composeMessage()
	if app.input.text.String() != raw {
		t.Fatal("draft source changed")
	}
}

func TestTalkRunNewlineKeysNeverSubmit(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.tab = TabAgents
	app.skills.hold(sceneMember, nil, time.Now())
	app.composeMessage()
	typeText(app, "!!printf one")
	app.key(tui.NewKeyEvent(tui.KeyCode{Kind: tui.KeyEnter}, tui.KeyModAlt))
	typeText(app, "printf two")
	app.key(tui.NewKeyEvent(tui.CharKey('j'), tui.KeyModControl))
	typeText(app, "printf three")
	if app.input == nil || app.input.text.String() != "!!printf one\nprintf two\nprintf three" || app.standalone.running() {
		t.Fatal("Alt+Enter and Ctrl+J must edit one draft without running it")
	}
}

func TestTalkQueuesEachDraftForItsOriginalAgent(t *testing.T) {
	f := newCronFixture(t)
	f.change(func(m *Object) {
		m.Set("canPassthrough", Obj("available", true))
		Path(m, "members").([]any)[0].(*Object).Get("metadata").(*Object).Set("user", "true")
		m.Set("dispatchWake", "sent")
	})
	a := sceneBoard(t, boardLooks()[0].look)
	a.view.meID = ptr(cronUser)
	a.kept.supported = ptr(true)
	a.skills.hold(sceneMember, nil, time.Now())
	a.composeMessage()
	for i, body := range []string{"one", "two"} {
		a.input.text, a.input.keepReply = tui.NewEditor(body), i == 0
		pressKey(a, tui.KeyEnter, 0)
		if len(a.composer.pending) != i+1 || !a.input.text.IsEmpty() {
			t.Fatalf("send %d: %+v", i, a.notice)
		}
	}
	a.input.text = tui.NewEditor("third draft")
	a.workspace.Selected = ptr(poolTarget())
	runJobs(t, a, f.core)
	requests := f.creates()
	if len(requests) != 2 || len(a.composer.pending) != 0 || a.input.text.String() != "third draft" {
		t.Fatal(len(requests), a.notice, a.input.text.String())
	}
	for i, body := range []string{"one", "two"} {
		r := requests[i]
		ids, _ := Arr(Path(r, "input", "recipientIds"))
		if Path(r, "identity") != cronUser || len(ids) != 1 || ids[0] != sceneMember || Path(r, "input", "message") != body || (Path(r, "input", "keepReply") == true) != (i == 0) {
			t.Fatal(Encode(r))
		}
	}
}

func TestTalkSettlesARefusedDraftAfterItsRowLeaves(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.focusComposer()
	a.input.text = tui.NewEditor("not delivered")
	a.submitTalk()
	key := *a.input.draftKey
	session := a.conversation.sessions[keyOf(&key.sender, key.recipient)]
	if session == nil || len(session.outgoing) != 1 {
		t.Fatal("missing send")
	}
	ticket := session.outgoing[0].ticket
	session.outgoing = nil
	a.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{err: refusedAction("refused")}})
	if len(a.composer.pending) != 0 || a.input.text.String() != "not delivered" {
		t.Fatal("refused draft lost")
	}
}

func TestTalkQueueKeepsTheNextDraftAtCapacity(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.focusComposer()
	for i := 0; i < outgoingMaxBytes/messageLimit; i++ {
		a.input.text = tui.NewEditor(strings.Repeat("x", messageLimit))
		a.submitTalk()
		if !a.input.text.IsEmpty() {
			t.Fatalf("send %d refused early: %+v", i, a.notice)
		}
	}
	a.input.text = tui.NewEditor("wait")
	before := len(a.jobs)
	a.submitTalk()
	if len(a.jobs) != before || a.input.text.String() != "wait" || a.notice == nil || !strings.Contains(a.notice.text, "queue full") {
		t.Fatal(a.notice)
	}
}

func TestTalkRechecksTheDraftPairAfterRosterChanges(t *testing.T) {
	for _, which := range []string{"moved", "sender", "replacement", "partial"} {
		t.Run(which, func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			a.skills.hold(sceneMember, nil, time.Now())
			a.composeMessage()
			a.input.text = tui.NewEditor("for worker")
			s := a.snapshot()
			switch which {
			case "sender":
				a.view.meID = ptr(cronUser)
			case "replacement":
				s.Rows[*a.input.target].Set("id", cronWorker)
			default:
				a.references = inventoryFromListed(Obj("identities", []any{Obj("id", sceneMember, "name", "worker", "canonicalName", "worker")}))
				s.Roster.Squads[0].Members = nil
				s.Roster.MembershipComplete = which != "partial"
				s.Rows[memberTarget(nil, sceneMember)] = s.Rows[*a.input.target]
				delete(s.Rows, *a.input.target)
			}
			before := len(a.jobs)
			a.submitTalk()
			if which == "moved" {
				if len(a.jobs) != before+1 || *a.input.target != memberTarget(nil, sceneMember) || a.input.squad != "" {
					t.Fatal(a.notice, a.input.target)
				}
			} else if len(a.jobs) != before || a.input.text.String() != "for worker" {
				t.Fatal("unverified sender or recipient passed", a.notice)
			}
		})
	}
}

func TestTalkDraftSurvivesOpeningAnotherForm(t *testing.T) {
	for _, which := range []string{"new", "idle", "notes", "add", "room", "unkeyed", "field"} {
		t.Run(which, func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			a.composeMessage()
			input := a.input
			input.text, input.keepReply = tui.NewEditor("held message"), true
			original := *input.target
			switch which {
			case "new":
				a.openNewMember()
			case "idle":
				a.openIdleAlert(nil)
			case "notes":
				a.openNotes()
			case "add":
				a.openNotesAdding(*a.conversationChecklistKey())
			case "room":
				a.openRoomChecklist(sceneRoom)
			default:
				if which == "unkeyed" {
					input.draftKey = nil
				} else {
					input.compose = composeWorkspace
				}
				a.openNewMember()
				if a.newMember != nil || a.input != input || input.text.String() != "held message" {
					t.Fatal("unrestorable field lost")
				}
				return
			}
			if !a.overlayOpen() || a.input != nil {
				t.Fatalf("form did not open over a kept message: %+v", a.notice)
			}
			pressKey(a, tui.KeyEsc, 0)
			if which == "add" && a.notesModal() {
				pressKey(a, tui.KeyEsc, 0)
			}
			if a.overlayOpen() {
				t.Fatal("Esc did not close form")
			}
			a.workspace.Selected = &original
			a.composeMessage()
			if a.input == nil || !sameDraftKey(a.input.draftKey, input.draftKey) || a.input.text.String() != "held message" || !a.input.keepReply {
				t.Fatal("original draft did not come back")
			}
		})
	}
}

func TestTalkKeepsTheDraftPerRecipientAcrossEscAndReopen(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.tab = TabAgents
	// A held skills read keeps the lane to the cut's copy.
	app.skills.hold(sceneMember, nil, time.Now())
	app.composeMessage()
	if app.input == nil || app.input.compose != composeTalk || app.focus != 1 {
		t.Fatalf("Talk opens the focused composer: %+v focus %d", app.input, app.focus)
	}
	typeText(app, "draft words")
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}, Modifiers: tui.KeyModAlt, Kind: tui.KeyPress})
	typeText(app, "two")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.input != nil || app.focus != 0 || app.notice == nil || app.notice.text != "Nothing sent." {
		t.Fatalf("Esc keeps the draft and leaves: %+v %d %+v", app.input, app.focus, app.notice)
	}
	if projection := app.composerProjection(); projection == nil || projection.focused || projection.text == nil || projection.text.String() != "draft words\ntwo" {
		t.Fatal("the unfocused composer shows the kept draft")
	}
	app.composeMessage()
	if app.input.text.String() != "draft words\ntwo" {
		t.Fatalf("reopening restores the draft: %q", app.input.text.String())
	}
	// Ctrl-X cuts the selection to the clipboard.
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyHome}, Modifiers: tui.KeyModShift, Kind: tui.KeyPress})
	app.key(tui.KeyEvent{Code: tui.CharKey('x'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
	if app.input.text.String() != "draft words\n" || len(app.TakeJobs()) != 1 {
		t.Fatalf("cut: %q", app.input.text.String())
	}
	// Emptied and left, nothing is kept.
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyBackspace}, Kind: tui.KeyPress})
	for !app.input.text.IsEmpty() {
		app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyBackspace}, Kind: tui.KeyPress})
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if len(app.composer.drafts) != 0 {
		t.Fatal("an empty draft is dropped")
	}
}

// mentionPickerCase is mentions/tests.rs capture_case: three night agents
// in product, tmt/ni typed and the second chosen.
func mentionPickerCase(t *testing.T, look Look) *boardApp {
	app := sceneCase(t, "conversation", look)
	roster := &app.view.home.workspace.Roster
	agents := []struct {
		id, name string
		phase    Phase
		waiting  bool
	}{
		{"66666666-6666-4666-8666-000000000001", "night-lead", PhaseWorking, false},
		{"66666666-6666-4666-8666-000000000002", "night-1", PhaseIdle, false},
		{"66666666-6666-4666-8666-000000000003", "night-2", PhaseWorking, true},
	}
	var identities []any
	for _, agent := range agents {
		roster.Members[agent.id] = &OpsMember{ID: agent.id, Name: agent.name, Waiting: agent.waiting, Presence: ptr(true), Activity: ObservedActivity{Phase: agent.phase}}
		squad := &roster.Squads[0]
		squad.Members = append(squad.Members, agent.id)
		squad.MemberStates[agent.id] = OpsMembershipState{Waiting: agent.waiting}
		identities = append(identities, Obj("id", agent.id, "name", agent.name, "canonicalName", agent.name))
	}
	roster.Squads[0].Lead = ptr(agents[0].id)
	app.references = inventoryFromListed(Obj("identities", identities))
	app.input.text = tui.Editor{}
	typeText(app, "tmt/ni")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	if !app.mentions.completion.Open() {
		t.Fatal("the scene shows the picker")
	}
	return app
}

func TestAChosenMentionIsAnExpandedFoldNamingTheIdentityAndEscDismissesIt(t *testing.T) {
	app := mentionPickerCase(t, boardLooks()[0].look)
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyTab}))
	folds := app.input.text.Folds()
	if app.input.text.String() != "tmt/night-2 " || app.mentions.completion.Open() || len(folds) != 1 || !folds[0].Expanded ||
		folds[0].Label != mentionIdentity+"66666666-6666-4666-8666-000000000003" {
		t.Fatalf("%q %+v", app.input.text.String(), folds)
	}
	typeText(app, "@ni")
	if !app.mentions.completion.Open() {
		t.Fatal("@ opens the picker too")
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.mentions.completion.Open() || app.input == nil {
		t.Fatal("Esc closes the picker, not the composer")
	}
}

// colabPickerCase is conversation_checklist overlay reference_case for the
// Colab pickers: two checklist to-dos, the work index, Enter, then # or ##.
func colabPickerCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	app.tab = TabAgents
	app.notes = notesState{lists: map[checklistKey]*notesEntry{{room: sceneRoom, member: sceneMember}: {summary: checklistSummary{counts: &checklistCounts{todo: 2}}}}}
	workReferencesFixture(t, app)
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if scene == "colab-todo-picker" {
		typeText(app, "##")
	} else {
		typeText(app, "#")
	}
	return app
}

// skillReportFixture is skills/tests.rs report: two TMT skills, one of the
// agent's own and one of the project's.
func skillReportFixture(syntax string) *skillReport {
	document, _ := Decode([]byte(`{"syntax":` + syntax + `,"skills":[
		{"name":"tmt-checklist","description":"Add an item to the conversation Checklist, or mark it done","source":{"group":"tmt"}},
		{"name":"tmt-colab","description":"Create and update Colab pages, answer page comments","source":{"group":"tmt"}},
		{"name":"code-review","description":"Review the current change for correctness bugs","source":{"group":"user"}},
		{"name":"tmt-dev","description":"The development workflow to read before changing this repository","source":{"group":"project"}}],
		"truncated":false,"rootsStamp":"` + strings.Repeat("a", 64) + `","observedAtMs":1}`))
	return parseSkillReport(document)
}

// skillsCase is skills/tests.rs capture_case: a Talk composer with the
// member's held report, then the scene's text.
func skillsCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	app.tab = TabAgents
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	recipient, _ := app.skillRecipient()
	if app.input == nil || recipient != sceneMember {
		t.Fatal("Enter opens the member's composer")
	}
	switch scene {
	case "skills-loading":
	case "skills-empty":
		report := skillReportFixture(`{"kind":"prefix","sigil":"/"}`)
		report.skills = nil
		app.skills.hold(sceneMember, report, time.Now())
	case "skills-codex", "skills-mid-message":
		app.skills.hold(sceneMember, skillReportFixture(`{"kind":"prefix","sigil":"$"}`), time.Now())
	case "skills-unsupported":
		report := skillReportFixture(`{"kind":"unsupported"}`)
		report.skills = report.skills[:2]
		app.skills.hold(sceneMember, report, time.Now())
	default:
		app.skills.hold(sceneMember, skillReportFixture(`{"kind":"prefix","sigil":"/"}`), time.Now())
	}
	text := map[string]string{"skills-filtered": "/colab", "skills-project": "/dev", "skills-dismissed": "/tmt-colab", "skills-mid-message": "Please /colab"}[scene]
	if text == "" {
		text = "/"
	}
	app.paste(text)
	if scene == "skills-dismissed" {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	}
	return app
}

func TestSlashOpensSkillsOnlyWhileTheTokenIsSkillShapedAndTabInsertsAFold(t *testing.T) {
	for _, typed := range []string{"/co", "ask /co", "line\n/co", "/"} {
		app := skillsCase(t, "skills-claude", boardLooks()[0].look)
		app.input.text = tui.Editor{}
		app.paste(typed)
		if !app.skills.completion.Open() {
			t.Fatalf("%q opens", typed)
		}
	}
	for _, typed := range []string{"/Users/ben", "/Users", "a/b", "$HOME", "x/co", "/co!", "//"} {
		app := skillsCase(t, "skills-claude", boardLooks()[0].look)
		app.input.text = tui.Editor{}
		app.paste(typed)
		if app.skills.completion.Open() {
			t.Fatalf("%q stays closed", typed)
		}
	}
	app := skillsCase(t, "skills-codex", boardLooks()[0].look)
	app.input.text = tui.Editor{}
	app.paste("ask /colab")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyTab}))
	if folds := app.input.text.Folds(); app.input.text.String() != "ask /tmt-colab " || len(folds) != 1 || folds[0].Label != skillFold+"tmt-colab" {
		t.Fatalf("%q %+v", app.input.text.String(), folds)
	}
}

// workReferencesFixture is work_references: one page with a section and a
// to-do.
func workReferencesFixture(t *testing.T, app *boardApp) {
	document, err := Decode([]byte(`{"spaceId":"work-space","pages":[{"pageId":"12345678-aaaa-4aaa-8aaa-123456789abc","workNumber":"TUI-12","title":"Terminal resize",
		"summary":{"status":"working","sections":[{"id":"12345678-cccc-4ccc-8ccc-123456789abc","title":"Resize details","state":"working"}],
		"todos":[{"id":"12345678-bbbb-4bbb-8bbb-123456789abc","number":"TUI-13","text":"Check narrow pane","checked":false}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, ok := decodeWorkSnapshot(document)
	if !ok {
		t.Fatal("work snapshot")
	}
	app.work.apply(time.Now(), snapshot, false)
}
