package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// An Ask to update waits on its request, then reads updated once that
// request has a final from the member.
func TestChecklistAskFollowsItsRequestToTheMembersFinal(t *testing.T) {
	app, key := notesReadWith(t, boardLooks()[0].look, []ChecklistItemView{notesTodo(1)})
	app.askChecklistUpdate()
	sender := *app.view.meID
	if ask := app.notes.asks[key.member]; ask == nil || ask.sender != sender || ask.request != "" {
		t.Fatalf("the ask is sending: %+v", ask)
	}
	app.askChecklistUpdate()
	if caption := app.notes.askCaption(key.member, "worker", nowMS(), nil); caption != "Sending…" {
		t.Fatalf("a second U sends nothing more: %q", caption)
	}
	app.finishedSend(sendCompleted{what: "Checklist update/" + key.member, to: "worker",
		outcome: sendOutcome{accepted: &accepted{request: "ask-request", disposition: dispositionSent}}})
	if !app.notes.awaitingAsk(sender, key.member) {
		t.Fatal("an accepted ask waits on its request")
	}
	app.applyFinals(finalsKey{sender, key.member}, []*Object{Obj("recipientId", key.member, "requestId", "other", "response", "no", "submittedAtMs", Num(1))}, nil)
	if !app.notes.awaitingAsk(sender, key.member) {
		t.Fatal("another request's final changes nothing")
	}
	// While the ask waits, a moved change cursor drops the member's held
	// finals so its answer is read again; an unchanged one keeps them.
	held := finalsKey{sender, key.member}
	app.tab = TabAgents
	app.openNotes()
	drawScene(app)
	if owner := app.conversationFinals(); owner == nil || *owner != held {
		t.Fatalf("the checklist page shows the member's conversation: %v", owner)
	}
	cursor := uint64(5)
	app.observeCursor(&cursor)
	app.applyFinals(held, nil, nil)
	if !app.rowDetails.hasFinals(held) {
		t.Fatal("the shown conversation holds the member's finals")
	}
	app.observeCursor(&cursor)
	if !app.rowDetails.hasFinals(held) {
		t.Fatal("an unchanged cursor keeps the held finals")
	}
	moved := uint64(6)
	app.observeCursor(&moved)
	if app.rowDetails.hasFinals(held) || !app.rowDetails.sentStale {
		t.Fatal("a moved cursor drops the awaited finals and reads the sends again")
	}
	app.applyFinals(finalsKey{sender, key.member}, []*Object{Obj("recipientId", key.member, "requestId", "ask-request", "response", "done", "submittedAtMs", Num(nowMS()-60_000))}, nil)
	if caption := app.notes.askCaption(key.member, "worker", nowMS(), nil); !strings.HasPrefix(caption, "✓ updated ") {
		t.Fatalf("the final marks it updated: %q", caption)
	}
}

func screenOf(app *boardApp, width, height uint16) string {
	buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
	app.renderFrame(buffer)
	var lines []string
	for y := range height {
		var line strings.Builder
		for x := range width {
			line.WriteString(buffer.At(x, y).Symbol)
		}
		lines = append(lines, line.String())
	}
	return strings.Join(lines, "\n")
}

// Off the Agents tab the checklist is a modal sheet: it paints, takes keys,
// and an outside press closes it.
func TestChecklistOffTheAgentsTabIsASheet(t *testing.T) {
	app, _ := notesReadWith(t, boardLooks()[0].look, []ChecklistItemView{notesLink(1), notesTodo(2)})
	app.tab = TabActivity
	app.openNotes()
	if !app.notesModal() || !app.overlayOpen() {
		t.Fatal("the checklist opens as a sheet")
	}
	screen := screenOf(app, 120, 36)
	if !strings.Contains(screen, "Checklist · worker · 2 items") || !strings.Contains(screen, "item 2") {
		t.Fatalf("the sheet lists the items:\n%s", screen)
	}
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: 0, Row: 0})
	if app.notesOverlay != nil {
		t.Fatal("an outside press closes the sheet")
	}
}

// Completing a room item asks for the exact update, then writes it with
// the revision it was read at.
func TestRoomChecklistCompleteConfirmsTheExactItem(t *testing.T) {
	app := roomChecklistListCase(t, boardLooks()[0].look)
	c := app.roomChecklist
	pressKey(app, tui.KeyEnter, 0)
	if c.screen.kind != roomDetails || c.screen.item == nil || *c.screen.item != notesView(1, nil, false, false).Item.ID {
		t.Fatalf("Enter opens the first item's details: %+v", c.screen)
	}
	app.roomChoose(c, "complete", nil)
	if c.screen.kind != roomConfirm || c.submit == nil || c.submit.Action.Mutation.Kind != MutationComplete || c.submit.Action.Revision != 1 {
		t.Fatalf("complete asks to confirm the exact item: %+v %+v", c.screen, c.submit)
	}
	if screen := screenOf(app, 120, 40); !strings.Contains(screen, "Confirm update") || !strings.Contains(screen, "item revision 1") {
		t.Fatalf("the confirm names the target:\n%s", screen)
	}
	pressKey(app, tui.KeyDown, 0)
	pressKey(app, tui.KeyEnter, 0)
	if c.pending != nil || c.notice == nil || !strings.Contains(*c.notice, "Confirm is not visible") {
		t.Fatal("a consumed frame cannot authorize confirmation before repaint")
	}
	screenOf(app, 120, 40)
	pressKey(app, tui.KeyEnter, 0)
	if c.pending == nil {
		t.Fatalf("a visible, reviewed confirm writes: %v", c.notice)
	}
}

func TestRoomChecklistPreviewAndConfirmCreatesItem(t *testing.T) {
	f := newChecklistFixture(t)
	preview, err := f.manager().Preview()
	if err != nil {
		t.Fatal(err)
	}
	app := sceneBoard(t, boardLooks()[0].look)
	c := newRoomChecklist(1, ptr(ChecklistID(clRoom)))
	app.roomChecklist = c
	c.preview = &preview
	app.roomTask(c, roomJobIDs)
	runJob := func() {
		t.Helper()
		if len(app.jobs) != 1 {
			t.Fatalf("expected one checklist job, got %d (notice %v)", len(app.jobs), c.notice)
		}
		job := app.jobs[0]
		app.jobs = nil
		app.Apply(job.Run(f.core))
	}
	runJob()
	const title = "Launch checklist"
	if c.draft == nil {
		t.Fatal("create did not open the draft")
	}
	c.draft.title = title
	c.reconcile()
	c.panel.list.Select("apply")
	if !strings.Contains(screenOf(app, 188, 53), "› Preview update") {
		t.Fatal("Preview must be selected")
	}
	pressKey(app, tui.KeyEnter, 0)
	if !strings.Contains(screenOf(app, 188, 53), "› Cancel") || len(app.jobs) != 0 {
		t.Fatal("review must default to Cancel without writing")
	}
	id := c.submit.Action.ItemID
	pressKey(app, tui.KeyDown, 0)
	if !strings.Contains(screenOf(app, 188, 53), "› Confirm update") {
		t.Fatal("Down must select the visible confirmation")
	}
	pressKey(app, tui.KeyEnter, 0)
	runJob()
	saved, err := f.service().Preview()
	if err != nil {
		t.Fatal(err)
	}
	if items := saved.Current.Items; len(items) != 1 || items[0].Item.ID != id || items[0].Item.Content.Title != title {
		t.Fatalf("expected only the reviewed item, got %+v", items)
	}
}

func TestChecklistDialogKeepsChat(t *testing.T) {
	a, key := notesReadWith(t, boardLooks()[0].look, []ChecklistItemView{notesTodo(1), notesDone(2)})
	a.composeMessage()
	typeText(a, "still typing")
	pressKey(a, tui.KeyLeft, 0)
	before := a.input.text.Cursor()
	toggle := func() { a.key(tui.NewKeyEvent(tui.CharKey('l'), tui.KeyModControl)) }
	toggle()
	if !a.notesModal() {
		t.Fatal("Ctrl+L from draft")
	}
	s := snapshotSurfaceForNotes(a, 160, 38)
	t.Log(s)
	if !strings.Contains(s, "1/2 done") || !strings.Contains(s, "✓ item 2") {
		t.Fatal(s)
	}
	c := a.notesOverlay
	click := func(i int) {
		r := c.hits.Buttons[i]
		if r == nil {
			t.Fatalf("missing button %d", i)
		}
		a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: r.Right() - 1, Row: r.Y})
	}
	click(1)
	if a.notes.draft(key) == nil {
		t.Fatal("Add did not start a draft")
	}
	typeText(a, "new task")
	screenOf(a, 160, 38)
	click(1)
	if a.notesModal() || a.input == nil || a.input.text.String() != "still typing" || a.input.text.Cursor() != before {
		t.Fatal("lost chat draft or caret")
	}
	toggle()
	if s := snapshotSurfaceForNotes(a, 80, 28); !strings.Contains(s, "new task") {
		t.Fatal(s)
	}
}

func TestChecklistDialogRejectsChangedMember(t *testing.T) {
	a, key := notesOpened(t, boardLooks()[0].look, []ChecklistItemView{notesTodo(1)})
	drawScene(a)
	a.workspace.Selected = nil
	typeText(a, "U")
	if a.notes.asks[key.member] != nil || a.notesOverlay == nil || a.notesOverlay.notice == nil {
		t.Fatal("stale checklist target")
	}
}

func TestChecklistQuickDialog(t *testing.T) {
	app, key := notesReadWith(t, boardLooks()[0].look, []ChecklistItemView{notesTodo(1), notesTodo(2)})
	click := func(r tui.Rect) {
		app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: r.X, Row: r.Y})
	}
	screen := screenOf(app, 160, 36)
	if strings.Contains(screen, "Measure") || app.bindings()["M"] != nil {
		t.Fatal("unexpected Measure shortcut")
	}
	for _, hit := range app.workspaceActions {
		if hit.kind == hitMemberNotes {
			click(hit.area)
			break
		}
	}
	if !app.notesModal() || app.rightTab != RightTalk {
		t.Fatal("Checklist must open over Talk")
	}
	screen = screenOf(app, 160, 36)
	c := app.notesOverlay
	if !strings.Contains(screen, "Ask for update") || len(c.hits.Buttons) != 4 || c.hits.Buttons[0] == nil || c.hits.Outer.Width > 78 {
		t.Fatal(screen)
	}
	t.Log(snapshotSurfaceForNotes(app, 160, 36))
	ask := *c.hits.Buttons[0]
	app.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: ask.X, Row: ask.Y})
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
	app.renderFrame(b)
	if !b.At(ask.X, ask.Y).Modifier.Contains(tui.ModifierUnderlined) {
		t.Fatal("missing Ask hover")
	}
	click(ask)
	if app.notes.asks[key.member] == nil {
		t.Fatal("missing update request")
	}
	jobs := len(app.jobs)
	if !strings.Contains(screenOf(app, 160, 36), "Sending") {
		t.Fatal("missing progress")
	}
	click(ask)
	if len(app.jobs) != jobs {
		t.Fatal("duplicate update request")
	}
	app.key(tui.NewKeyEvent(tui.CharKey('l'), tui.KeyModControl))
	if app.notesModal() {
		t.Fatal("Ctrl+L must close the dialog")
	}
	app.openNotes()
	screenOf(app, 80, 26)
	click(tui.Rect{})
	if app.notesModal() {
		t.Fatal("outside click must dismiss")
	}
}

func snapshotSurfaceForNotes(a *boardApp, w, h uint16) string {
	b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
	a.renderFrame(b)
	return snapshotSurface(b, "dialog", a.notesOverlay.hits.Outer).text
}

func TestPaintedWorkspaceActions(t *testing.T) {
	for _, tc := range []struct {
		name, scene string
		kind        workspaceHitKind
		index       int
	}{
		{"notes", "overview", hitMemberNotes, 0},
		{"provider", "overview", hitHostAction, 0},
		{"host", "overview", hitHostAction, 1},
		{"room", "unread-squads", hitRoomChecklist, 0},
		{"usage", "unread-squads", hitUsageMember, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, change := range []string{"changed", "hidden", "current"} {
				a := sceneCase(t, tc.scene, boardLooks()[0].look)
				screenOf(a, 160, 36)
				var hits []workspaceActionHit
				for _, hit := range a.workspaceActions {
					if hit.kind == tc.kind {
						hits = append(hits, hit)
					}
				}
				if len(hits) <= tc.index {
					t.Fatalf("missing painted action: %+v", a.workspaceActions)
				}
				hit := hits[tc.index]
				if a.workspace.Selected == nil || *a.workspace.Selected != hit.owner || !a.selectionVisible() {
					t.Fatal("missing visible owner")
				}
				switch change {
				case "changed":
					a.workspace.Selected = ptr(poolTarget())
				case "hidden":
					a.workspace.Query = "no-match-in-this-roster"
					if a.selectionVisible() {
						t.Fatal("filter did not hide the painted owner")
					}
				}
				selected := *a.workspace.Selected
				a.jobs = nil
				a.notice = nil
				clickAt(a, hit.area)
				if change != "current" {
					if a.notice == nil || !strings.Contains(a.notice.text, "selected row changed") || a.roomChecklistShown() || a.notesModal() || len(a.jobs) != 0 || *a.workspace.Selected != selected {
						t.Fatalf("%s selection: stale click escaped: %+v", change, a.notice)
					}
					continue
				}
				switch tc.kind {
				case hitMemberNotes:
					if !a.notesModal() || a.notesOverlay == nil {
						t.Fatal("member checklist did not open")
					}
				case hitHostAction:
					if len(a.jobs) != 1 || a.jobs[0].progress != "Jumping…" {
						t.Fatalf("expected one jump: %+v", a.notice)
					}
				case hitRoomChecklist:
					if !a.roomChecklistShown() || a.roomChecklist.room == nil || string(*a.roomChecklist.room) != hit.owner.Room {
						t.Fatal("wrong room checklist")
					}
				case hitUsageMember:
					if *a.workspace.Selected != hit.destination || !a.workspace.Expanded[hit.owner.Room] {
						t.Fatal("usage row did not reveal its member")
					}
				}
			}
		})
	}
}

func TestSearchMemberChecklistCompletionClearsBothCounts(t *testing.T) {
	app, key := notesReadWith(t, boardLooks()[0].look, []ChecklistItemView{notesTodo(1)})
	typeText(app, "/worker")
	pressKey(app, tui.KeyEnter, 0)
	pressKey(app, tui.KeyEnd, 0)
	frame := screenOf(app, 180, 50)
	if !strings.Contains(frame, "· 1 todo") || !strings.Contains(frame, "Checklist 1") {
		t.Fatalf("initial counts missing\n%s", frame)
	}
	app.key(tui.NewKeyEvent(tui.CharKey('l'), tui.KeyModControl))
	if !strings.Contains(screenOf(app, 180, 50), "Todo · 1") {
		t.Fatal("Ctrl-L did not open the selected checklist")
	}
	done := notesView(1, nil, true, false)
	done.Item.Revision = 2
	app.notesFinished(notesCompleted{key: key, epoch: app.notes.entry(key).epoch, kind: notesRead, preview: notesPreviewOf([]ChecklistItemView{done})})
	frame = screenOf(app, 180, 50)
	if !strings.Contains(frame, "Done · 1") || !strings.Contains(frame, "✓ item 1") {
		t.Fatalf("completion missing\n%s", frame)
	}
	pressKey(app, tui.KeyEsc, 0)
	frame = screenOf(app, 180, 50)
	if app.notesOverlay != nil || app.workspace.Query != "worker" || !strings.Contains(frame, "worker") || !strings.Contains(frame, "Checklist") || strings.Contains(frame, "Checklist 1") || strings.Contains(frame, "· 1 todo") {
		t.Fatal("stale completion counts")
	}
	typeText(app, "q")
	if !app.quit {
		t.Fatal("q did not leave the board after Escape")
	}
}
