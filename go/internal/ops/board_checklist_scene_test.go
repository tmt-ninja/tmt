package ops

import (
	"fmt"
	"testing"
	"time"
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
