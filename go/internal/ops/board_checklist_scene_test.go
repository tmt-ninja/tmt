package ops

import (
	"fmt"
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
