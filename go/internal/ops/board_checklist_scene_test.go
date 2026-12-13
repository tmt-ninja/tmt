package ops

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The conversation checklist fixtures and scenes
// (board/conversation_checklist/tests).

const (
	notesActor = "55555555-5555-4555-8555-555555555555"
	notesAlice = "66666666-6666-4666-8666-666666666666"
)

func notesView(n int, reference *string, complete, archived bool) ChecklistItemView {
	return ChecklistItemView{Item: ChecklistItem{ID: ChecklistID(fmt.Sprintf("33333333-3333-4333-8333-3333333333%02d", n)), Revision: 1,
		Content: ItemContent{Title: fmt.Sprintf("item %d", n), Reference: reference}, Complete: complete, Archived: archived},
		AssigneeAvailable: true}
}

func notesPreviewOf(items []ChecklistItemView) *ChecklistPreview {
	room, member := ChecklistID(sceneRoom), ChecklistID(sceneMember)
	checklist, revision := ConversationChecklistID(room, member), uint64(1)
	return &ChecklistPreview{ActorID: notesActor, Current: ChecklistCurrent{
		Room:   ChecklistRoomView{ID: room, Name: ptr("product"), Available: true, Manager: true},
		Member: &ChecklistMemberView{ID: member, Name: ptr("worker")}, ChecklistID: &checklist, InventoryRevision: &revision,
		Items: items}, Members: []ChecklistMemberName{{notesActor, "lead"}, {notesAlice, "alice"}}}
}

// notesItemsOf is a list holding exactly these counts.
func notesItemsOf(counts checklistCounts) []ChecklistItemView {
	items := []ChecklistItemView{}
	for index := range counts.todo {
		var reference *string
		if index < counts.links {
			reference = ptr("https://example.com/a")
		}
		items = append(items, notesView(index+1, reference, false, false))
	}
	return items
}

// notesReading answers a read of task with a list of these counts, or a
// failure.
func notesReading(task notesTask, counts checklistCounts, failure *string) notesCompleted {
	completed := notesCompleted{key: task.key, epoch: task.epoch, kind: notesRead, failure: failure}
	if failure == nil {
		completed.preview = notesPreviewOf(notesItemsOf(counts))
	}
	return completed
}

func notesListKeys(app *boardApp) []checklistKey {
	var keys []checklistKey
	for target := range app.snapshot().Rows {
		if key, ok := checklistListKey(target); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// admitEmptyNotes reads every list of the fixture as empty.
func admitEmptyNotes(app *boardApp) {
	state := notesState{reading: true}
	keys := notesListKeys(app)
	state.reconcile(keys)
	now := time.Now()
	for range keys {
		task, _ := state.offerBackground(nil, now)
		state.finished(notesCompleted{key: task.key, epoch: task.epoch, kind: notesCounts}, now)
	}
	app.notes = state
}

// notesChipCase is capture_case: the chip once the read answered with
// counts, with nothing, and with a failure.
func notesChipCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = map[string]Look{}
	key := checklistKey{room: sceneRoom, member: sceneMember}
	failure := "No admitted caller or recorded active user."
	if scene == "notes-unavailable" {
		app.notes = notesState{reading: true}
		app.notes.reconcile(notesListKeys(app))
	} else {
		admitEmptyNotes(app)
	}
	now := time.Now()
	task, ok := app.notes.offer(&key, now)
	if !ok {
		t.Fatal("the member's list is read")
	}
	switch scene {
	case "notes-counts":
		app.notes.finished(notesReading(task, checklistCounts{links: 3, todo: 5}, nil), now)
	case "notes-empty":
		app.notes.finished(notesReading(task, checklistCounts{}, nil), now)
	default:
		app.notes.finished(notesReading(task, checklistCounts{}, &failure), now)
		room := checklistKey{room: sceneRoom}
		task, _ := app.notes.offer(&room, now)
		app.notes.finished(notesCompleted{key: task.key, epoch: task.epoch, kind: notesCounts, failure: &failure}, now)
	}
	return app
}

const notesStranger = "77777777-7777-4777-8777-777777777777"

func notesLink(n int) ChecklistItemView {
	return notesView(n, ptr("https://example.com/a"), false, false)
}
func notesTodo(n int) ChecklistItemView { return notesView(n, nil, false, false) }
func notesDone(n int) ChecklistItemView { return notesView(n, nil, true, false) }

func notesStamped(view ChecklistItemView, title, by string, agoMS uint64) ChecklistItemView {
	view.Item.Content.Title = title
	view.Item.Added = &ChecklistStamp{By: ChecklistID(by), AtMS: nowMS() - agoMS}
	view.Item.LastChanged = view.Item.Added
	return view
}

// notesReadWith is read_with: the member selected, its list answered with
// these items.
func notesReadWith(t *testing.T, look Look, items []ChecklistItemView) (*boardApp, checklistKey) {
	app := sceneBoard(t, look)
	key := *app.conversationChecklistKey()
	app.notes = notesState{reading: true}
	now := time.Now()
	task, _ := app.notes.offer(&key, now)
	app.notesFinished(notesCompleted{key: task.key, epoch: task.epoch, kind: notesRead, preview: notesPreviewOf(items)})
	return app, key
}

// notesOpened is opened: ^L opens the list.
func notesOpened(t *testing.T, look Look, items []ChecklistItemView) (*boardApp, checklistKey) {
	app, key := notesReadWith(t, look, items)
	app.key(tui.NewKeyEvent(tui.CharKey('l'), tui.KeyModControl))
	if app.notesOverlay == nil {
		t.Fatal("^L opens the list")
	}
	return app, key
}

// notesRefused answers the write on the lane with a refusal.
func notesRefused(app *boardApp, key checklistKey, err *ChecklistError) {
	entry := app.notes.entry(key)
	app.notesFinished(notesCompleted{key: key, epoch: entry.epoch, kind: notesWrite, refused: err})
}

// notesListCase is list_case.
func notesListCase(t *testing.T, scene string, look Look) *boardApp {
	// Ages sit mid-interval, so a slow run still reads the same word.
	const minutes, hours, days = 150_000, 9_000_000, 129_600_000
	var items []ChecklistItemView
	switch scene {
	case "notes-list-empty":
	case "notes-list-completed":
		items = []ChecklistItemView{notesStamped(notesDone(3), "Review the open checklist", notesActor, minutes)}
	default:
		// The recorded frames show this exact link (overlay.rs), so it keeps
		// the old organization; the link ratchet counts it.
		items = []ChecklistItemView{
			notesStamped(notesLink(1), "Notes list design, frame 3", notesAlice, hours),
			notesStamped(notesView(2, ptr("https://github.com/pj-tmt/tmt/issues/4554"), false, false), "Notes list overlay", notesActor, minutes),
			notesStamped(notesView(6, ptr("https://documentation.internal.example.org/notes/overlay"), false, false),
				"A title long enough to need truncating at the narrow widths of the board", notesStranger, days),
			notesStamped(notesTodo(3), "Answer the lead about the N key", notesActor, minutes),
			notesStamped(notesTodo(4), "Check a retired member's list", notesStranger, days),
			notesStamped(notesDone(5), "Read the conversation list contract", notesAlice, hours),
		}
	}
	app, key := notesOpened(t, look, items)
	app.view.home.workspace.SquadLooks = map[string]Look{}
	switch scene {
	case "notes-ask-waiting", "notes-ask-updated":
		ask := &notesAsk{sender: notesActor, request: "checklist-fixture-request"}
		if scene == "notes-ask-updated" {
			at := nowMS() - minutes
			ask = &notesAsk{updatedMS: &at}
		}
		app.notes.asks = map[string]*notesAsk{key.member: ask}
		return app
	case "notes-list-empty", "notes-list-completed":
		return app
	case "notes-form-reopened":
		// A kept draft with text opened again: Title, Link, then Discard.
		typeText(app, "n")
		typeText(app, "half a thought")
		pressKey(app, tui.KeyEsc, 0)
		app.openNotes()
		return app
	}
	pressKey(app, tui.KeyDown, 0)
	switch scene {
	case "notes-list-retired":
		pressKey(app, tui.KeyDown, 0)
		pressKey(app, tui.KeyDown, 0)
		typeText(app, "e")
		typeText(app, " change")
		pressKey(app, tui.KeyEnter, 0)
		notesRefused(app, key, &ChecklistError{Code: ChecklistMemberUnavailable,
			Message: "The member worker is retired: its conversation list stays readable and takes no writes."})
	case "notes-list-conflict":
		pressKey(app, tui.KeyDown, 0)
		pressKey(app, tui.KeyDown, 0)
		typeText(app, "e")
		typeText(app, " today")
		pressKey(app, tui.KeyEnter, 0)
		current := notesPreviewOf([]ChecklistItemView{
			notesStamped(notesLink(1), "Notes list design, frame 3", notesAlice, hours),
			notesStamped(notesTodo(3), "Answer the lead about the N key, by noon", notesAlice, minutes),
		}).Current
		current.Items[1].Item.Revision = 2
		notesRefused(app, key, &ChecklistError{Code: ChecklistConflict, Message: "stale", Current: &current})
	}
	return app
}

func notesSeedOf(app *boardApp, kind noteKind) notesSeed {
	at := uint64(1_000)
	return notesSeed{key: *app.conversationChecklistKey(), actor: app.view.meID, kind: kind, title: "review_the_build",
		reference: "https://example.com/review_the_build?ref=chat#jobs",
		source:    noteSource{kind: "final", author: "worker", atMS: &at, reference: "request aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}}
}

// notesAddCase is add_case: Add to checklist forms.
func notesAddCase(t *testing.T, scene string, look Look) *boardApp {
	app, key := notesReadWith(t, look, nil)
	app.view.home.workspace.SquadLooks = map[string]Look{}
	kind := noteTodo
	if scene == "notes-add-link" {
		kind = noteLink
	}
	seed := notesSeedOf(app, kind)
	at := nowMS() - 150_000
	seed.source.atMS = &at
	if scene != "notes-add-link" {
		seed.title, seed.reference = "Rerun P02 on the final head in a quiet window", ""
	}
	switch scene {
	case "notes-add-mixed":
		seed.source = noteSource{kind: "mixed"}
	case "notes-add-unavailable":
		seed.source = noteSource{}
	}
	// The form comes from the reader; its background holds the message the
	// Source line names.
	app.focus = 1
	app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "submittedAtMs", Num(at),
		"response", "Read [review_the_build](https://example.com/review_the_build?ref=chat#jobs) before shipping.\nRerun P02 on the final head in a quiet window.")}
	app.addToNotes(seed)
	if scene == "notes-add-conflict" {
		pressKey(app, tui.KeyEnter, 0)
		current := notesPreviewOf(nil).Current
		notesRefused(app, key, &ChecklistError{Code: ChecklistConflict, Message: "Changed elsewhere", Current: &current})
	}
	return app
}

// notesReferenceCase is reference_case: checklist references in Talk.
func notesReferenceCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	release := notesTodo(1)
	release.Item.ID, release.Item.Content.Title = "a72c3333-3333-4333-8333-333333333301", "Check release notes"
	pkg := notesTodo(2)
	pkg.Item.ID, pkg.Item.Content.Title = "d0413333-3333-4333-8333-333333333302", "Verify package"
	app, key := notesReadWith(t, look, []ChecklistItemView{release, pkg})
	app.view.home.workspace.SquadLooks = map[string]Look{}
	switch scene {
	case "notes-reference-completion":
		workReferencesFixture(t, app)
		pressKey(app, tui.KeyEnter, 0)
		typeText(app, "#")
	case "notes-reference-menu", "work-reference-menu":
		current := app.notes.preview(key).Current
		response := "Please review " + checklistReferenceText(current, current.Items[0]) + "."
		if scene == "work-reference-menu" {
			workReferencesFixture(t, app)
			response = "Please review #TUI-13."
		}
		app.view.replies = []*Object{Obj("recipientId", key.member, "requestId", "checklist-reference", "response", response)}
		app.focus = 1
		drawSized(app, width, height)
		pressKey(app, tui.KeyRight, 0)
		pressKey(app, tui.KeyEnter, 0)
	case "notes-reference-draft":
		pressKey(app, tui.KeyEnter, 0)
		typeText(app, "Please take a look.")
		app.key(tui.NewKeyEvent(tui.CharKey('l'), tui.KeyModControl))
		typeText(app, "#")
	}
	return app
}

// notesTodoCase is captures.rs case: global todo observations.
func notesTodoCase(t *testing.T, scene string, look Look) *boardApp {
	app := populatedBoard(t, look, 1, 2)
	zone, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	app.localZone = zone
	workspace := &app.view.home.workspace
	workspace.SquadLooks = map[string]Look{}
	keys := notesListKeys(app)
	for index, row := range app.rows() {
		if row.Target.Kind == TargetMember {
			app.workspaceSelect(index)
			break
		}
	}
	// A pending request must not replace the actual activity observation.
	for _, member := range workspace.Roster.Members {
		member.Waiting, member.Activity.Phase = true, PhaseWorking
	}
	workspace.ShellCounts = workspace.Roster.counts(nil)
	app.notes = notesState{reading: true}
	app.notes.reconcile(keys)
	now := time.Now()
	unavailable := "Conversation checklist unavailable."
	if scene != "todo-pending" {
		ordinal := 0
		for range keys {
			task, _ := app.notes.offerBackground(nil, now)
			mine := ordinal
			if task.key.member != "" {
				ordinal++
			}
			completed := notesCompleted{key: task.key, epoch: task.epoch, kind: notesCounts}
			switch {
			case scene == "todo-unavailable":
				completed.failure = &unavailable
			case task.key.member == "":
			case scene == "todo-partial" && mine == 1:
				completed.failure = &unavailable
			case scene == "todo-zero":
			default:
				completed.counts = checklistCounts{todo: mine + 1}
			}
			app.notes.finished(completed, now)
		}
	}
	if scene == "todo-done" {
		selected := *app.conversationChecklistKey()
		task, _ := app.notes.offer(&selected, now)
		app.notes.finished(notesReading(task, checklistCounts{todo: 1}, nil), now)
		item := notesTodo(1).Item.ID
		task, _ = app.notes.startWrite(selected, notesChange{kind: notesEdit, item: item, revision: 1, title: "changed"})
		revision := uint64(2)
		applied := ChecklistApplied{Current: notesPreviewOf([]ChecklistItemView{notesDone(1)}).Current, ItemID: &item, ItemRevision: &revision, Changed: true}
		app.notes.finished(notesCompleted{key: selected, epoch: task.epoch, kind: notesWrite, applied: &applied}, now)
	}
	return app
}

// roomCurrent is rooms.rs room_current: a room list of count links.
func roomCurrent(count int) ChecklistCurrent {
	var items []ChecklistItemView
	for n := 1; n <= count; n++ {
		items = append(items, notesView(n, ptr("https://example.com/item"), false, false))
	}
	current := notesPreviewOf(items).Current
	current.Member = nil
	id, revision := ChecklistID("99999999-9999-4999-8999-999999999999"), uint64(max(count, 1))
	current.ChecklistID, current.InventoryRevision = &id, &revision
	return current
}

// roomBoard is board_with_room_count: two squads, the last squad row
// selected, its room list counted.
func roomBoard(t *testing.T, look Look) (*boardApp, string) {
	app := populatedBoard(t, look, 2, 2)
	admitEmptyNotes(app)
	var room string
	index := -1
	for i, row := range app.rows() {
		if row.Target.Kind == TargetSquad {
			index, room = i, row.Target.Room
		}
	}
	current := roomCurrent(10)
	current.Room.ID = ChecklistID(room)
	app.notes.observeRoom(current, time.Now())
	app.workspaceSelect(index)
	return app, room
}

// notesRoomCase is rooms.rs capture_case.
func notesRoomCase(t *testing.T, scene string, look Look) *boardApp {
	app, room := roomBoard(t, look)
	zone, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	app.localZone = zone
	app.view.home.workspace.SquadLooks = map[string]Look{}
	now := time.Now()
	current := roomCurrent(10)
	current.Room.ID = ChecklistID(room)
	switch scene {
	case "room-todo-empty":
		current.Items = nil
		app.notes.observeRoom(current, now)
	case "room-todo-done":
		current.Items[0].Item.Complete = true
		current.Items[0].Item.Revision++
		revision := uint64(11)
		current.InventoryRevision = &revision
		app.notes.observeRoom(current, now)
	case "room-todo-pending", "room-todo-partial", "room-todo-unavailable":
		keys := notesListKeys(app)
		app.notes = notesState{reading: true}
		app.notes.reconcile(keys)
		if scene != "room-todo-pending" {
			failure := "Room checklist unavailable."
			for range keys {
				task, _ := app.notes.offerBackground(nil, now)
				completed := notesCompleted{key: task.key, epoch: task.epoch, kind: notesCounts}
				switch {
				case scene == "room-todo-unavailable" || scene == "room-todo-partial" && task.key.member == "" && task.key.room != room:
					completed.failure = &failure
				case task.key == checklistKey{room: room}:
					completed.counts = checklistCountsOf(current.Items)
				}
				app.notes.finished(completed, now)
			}
		}
	case "room-todo-unread":
		actor := *app.view.meID
		var member string
		for _, squad := range app.view.home.workspace.Roster.Squads {
			if squad.RoomID == room {
				member = squad.Members[0]
			}
		}
		testLeadResults(t, app, actor, Obj("items", []any{Obj("requestId", "room-count-unread", "kind", "request", "sender", Obj("identityId", actor),
			"recipientId", member, "final", Obj("status", "retained", "submittedAtMs", Num(100)), "responsePreview", "Exact answer",
			"recipientAcknowledged", true)}, "nextBefore", nil))
	}
	app.view.home.workspace.ShellCounts = app.view.home.workspace.Roster.counts(nil)
	return app
}

// notesActivityCase is activity_scenes.rs capture_case: acquired events
// through the conversation painter.
func notesActivityCase(t *testing.T, scene string, look Look) *boardApp {
	app := notesChipCase(t, "notes-counts", look)
	app.focus = 1
	key := *app.conversationChecklistKey()
	now := time.Now().Add(notesFresh)
	task, ok := app.notes.offer(&key, now)
	if !ok {
		t.Fatal("a fresh read is due")
	}
	preview := *app.notes.preview(key)
	preview.Current.Items = slices.Clone(preview.Current.Items)
	preview.Current.Items[0].Item.Content.Title = "Fix the startup test"
	preview.Current.Items[1].Item.Content.Title = "Review the lifecycle cleanup"
	actions := []string{"add", "complete", "edit", "reorder"}
	if scene == "checklist-activity-lifecycle" {
		actions = []string{"reopen", "assign", "unassign", "archive", "restore", "delete"}
	}
	var events []ChecklistEvent
	for index, action := range actions {
		var item *string
		switch action {
		case "reorder":
		case "delete":
			item = ptr("88888888-8888-4888-8888-888888888888")
		default:
			item = ptr(string(preview.Current.Items[index%2].Item.ID))
		}
		actor := notesAlice
		if action == "delete" {
			actor = notesStranger
		}
		member := key.member
		events = append(events, ChecklistEvent{ID: uint64(index + 1), RoomID: key.room, MemberID: &member, ChecklistID: string(*preview.Current.ChecklistID),
			ItemID: item, ActorID: actor, AtMS: nowMS() - 180_000 + uint64(index)*30_000, Action: action, Revision: 2})
	}
	page := ChecklistPage{Events: events, NextCursor: uint64(len(actions)), More: scene == "checklist-activity-pruned"}
	switch scene {
	case "checklist-activity-legacy":
		page.Gap = "legacy"
	case "checklist-activity-pruned":
		page.Gap = "pruned"
	}
	read := notesActivityRead{observed: true, pages: []ChecklistPage{page}}
	if scene != "checklist-activity-unresolved" {
		read.user = ptr(notesActor)
	}
	held := preview
	app.notes.finished(notesCompleted{key: key, epoch: task.epoch, kind: notesRead, preview: &held, activity: read}, now)
	if scene == "checklist-activity-failed" {
		later := now.Add(notesFresh)
		task, _ := app.notes.offer(&key, later)
		again := preview
		failure := "read failed"
		app.notes.finished(notesCompleted{key: key, epoch: task.epoch, kind: notesRead, preview: &again,
			activity: notesActivityRead{observed: true, user: ptr(notesActor), failure: &failure}}, later)
	}
	if scene == "checklist-activity-legacy" || scene == "checklist-activity-pruned" {
		drawSized(app, 100, 36)
		app.scrollPane(PaneReplies, scrollStep{top: true})
	}
	return app
}

// roomChecklistListCase is rooms.rs capture_case room-checklist-list: the
// exact room list opened and read.
func roomChecklistListCase(t *testing.T, look Look) *boardApp {
	app := notesRoomCase(t, "room-todo-known", look)
	room := app.workspace.Selected.Room
	app.openChecklist()
	c := app.roomChecklist
	if c == nil || c.pending == nil {
		t.Fatal("the exact room list is read")
	}
	current := roomCurrent(10)
	current.Room.ID, current.Room.Name = ChecklistID(room), ptr("squad-01")
	admitted := notesPreviewOf(nil)
	admitted.ActorID, admitted.Current = ChecklistID(*app.view.meID), current
	app.finishedRoomChecklist(roomLoaded{key: *c.pending, kind: roomJobRead, preview: admitted})
	return app
}
