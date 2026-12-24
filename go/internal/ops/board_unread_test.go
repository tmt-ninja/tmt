package ops

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func unreadAnswerFor(request string, revision uint64) unreadAnswer {
	return unreadAnswer{request: request, member: sceneMember, answeredAtMS: 10, kind: answerFinal, revision: revision}
}

func TestAckResultsKeepIndependentOutcomesAndRejectWrongPairs(t *testing.T) {
	answers := []unreadAnswer{unreadAnswerFor("0", 1), unreadAnswerFor("1", 1), unreadAnswerFor("2", 1), unreadAnswerFor("3", 1)}
	document := func(revision uint64) *Object {
		return Obj("items", []any{
			Obj("requestId", "0", "revision", Num(revision), "status", "acknowledged"),
			Obj("requestId", "1", "revision", Num(1), "status", "already"),
			Obj("requestId", "2", "revision", Num(1), "status", "conflict", "current", Num(2)),
			Obj("requestId", "3", "revision", Num(1), "status", "notFound"),
		})
	}
	completed, failure := readAckCompleted("actor", answers, document(1))
	if failure != nil {
		t.Fatal(failure)
	}
	want := []ackOutcome{{kind: ackAcknowledged}, {kind: ackAcknowledged}, {kind: ackConflict, current: 2}, {kind: ackNotFound}}
	for index, item := range completed.items {
		if item.outcome != want[index] {
			t.Fatalf("item %d: %+v", index, item.outcome)
		}
	}
	if _, failure := readAckCompleted("actor", answers, document(2)); failure == nil {
		t.Fatal("a different revision is rejected")
	}
}

func TestWriterBatchesFiftyRequestsAndWaitsForTheBoardToSettle(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	writer := &app.unread.writer
	for request := 0; request < 51; request++ {
		writer.seen("actor", unreadAnswerFor(itoa(request), 1))
		writer.seen("actor", unreadAnswerFor(itoa(request), 1))
	}
	if _, ok := writer.offer(time.Now()); !ok {
		t.Fatal("the first page is offered")
	}
	if _, ok := writer.offer(time.Now()); ok {
		t.Fatal("the board has not settled the first page")
	}
	var first []unreadAnswer
	for request := 0; request < 51; request++ {
		if answer, ok := writer.updates[ackKey{"actor", itoa(request)}]; ok && len(first) < 50 {
			first = append(first, answer)
		}
	}
	completed := &ackCompleted{actor: "actor"}
	for _, answer := range first {
		completed.items = append(completed.items, ackItem{answer, ackOutcome{kind: ackAcknowledged}})
	}
	app.acknowledgmentsWritten("actor", first, completed, nil)
	if len(writer.updates) != 1 {
		t.Fatalf("one request remains: %d", len(writer.updates))
	}
	if _, ok := writer.offer(time.Now()); !ok {
		t.Fatal("the remaining request is offered")
	}
}

func TestAcknowledgedAnswersLeaveTheCountAndAFailureStaysPending(t *testing.T) {
	app := sceneCase(t, "unread-idle", boardLooks()[0].look)
	page := app.unreadPage()
	if count := page.count(sceneMember); count.total != 2 {
		t.Fatalf("count %+v", count)
	}
	answer := *page.answer(sceneMember, "unread-1")
	app.acknowledgmentsWritten(*app.view.meID, []unreadAnswer{answer}, &ackCompleted{actor: *app.view.meID, items: []ackItem{{answer, ackOutcome{kind: ackAcknowledged}}}}, nil)
	if count := app.unreadCount(sceneMember); count.total != 1 {
		t.Fatalf("count %+v", count)
	}
	// A write that failed stays pending and unread, without a word.
	other := *page.answer(sceneMember, "unread-2")
	app.unread.writer.seen(*app.view.meID, other)
	before := app.notice
	app.acknowledgmentsWritten(*app.view.meID, []unreadAnswer{other}, nil, unavailable("Core is offline."))
	if app.notice != before || app.unreadCount(sceneMember).total != 1 || len(app.unread.writer.updates) != 1 {
		t.Fatalf("notice %+v, pending %v", app.notice, app.unread.writer.updates)
	}
	// Core never takes a mark for an identity that is gone.
	app.acknowledgmentsWritten(*app.view.meID, []unreadAnswer{other}, nil, newError("NAME_NOT_FOUND", "Explicit originator identity was not found."))
	if len(app.unread.writer.updates) != 0 || app.notice == nil || app.notice.text != "Some messages were not marked as read. They stay unread." {
		t.Fatalf("notice %+v, pending %v", app.notice, app.unread.writer.updates)
	}
}

func TestLocalMarksPersistPerViewerAndAReadRemovesThem(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	actor := "33333333-3333-4333-8333-333333333333"
	answer := unreadAnswerFor("kept", 1)
	var local unreadLocal
	if err := local.mark(actor, answer); err != nil {
		t.Fatal(err)
	}
	id, changes, ok := local.offer(&actor)
	if !ok || id != actor {
		t.Fatal("the mark publishes")
	}
	marks, err := publishMarks(id, changes)
	if failure := local.settle(id, changes, marks, err); failure != "" {
		t.Fatal(failure)
	}
	var restarted unreadLocal
	restarted.started = true
	id, changes, ok = restarted.offer(&actor)
	if !ok || len(changes) != 0 {
		t.Fatal("a started board loads the viewer's marks")
	}
	marks, err = publishMarks(id, changes)
	restarted.settle(id, changes, marks, err)
	if !restarted.contains(actor, answer) {
		t.Fatal("the mark survives a restart")
	}
	restarted.readAfterAck(actor, answer)
	if err := restarted.completed(ackCompleted{actor: actor, items: []ackItem{{answer, ackOutcome{kind: ackAcknowledged}}}}); err != nil {
		t.Fatal(err)
	}
	if restarted.contains(actor, answer) {
		t.Fatal("an acknowledged explicit read removes the mark")
	}
	for index := 0; index < maxUnreadMarks; index++ {
		if err := restarted.mark(actor, unreadAnswerFor("cap-"+itoa(index), 1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := restarted.mark(actor, unreadAnswerFor("over", 1)); err == nil || err.Error() != "500 marks full; read one." {
		t.Fatalf("cap %v", err)
	}
}

func TestUnreadOverlayMarksReadAnswersUnreadAndAllReadOnConfirm(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	app := unreadOverlayCase(t, "unread-overlay-all", boardLooks()[0].look)
	// core-ops, outside the listed rows' order, is selected first.
	if count := app.unreadCount(otherMember); count.total != 1 {
		t.Fatalf("count %+v", count)
	}
	settleSelected(t, app)
	if count := app.unreadCount(otherMember); count.total != 0 {
		t.Fatalf("after read %+v", count)
	}
	app.key(tui.KeyEvent{Code: tui.CharKey('r'), Kind: tui.KeyPress})
	if count := app.unreadCount(otherMember); count.total != 1 {
		t.Fatalf("r marks it unread again: %+v", count)
	}
	app.key(tui.KeyEvent{Code: tui.CharKey('a'), Kind: tui.KeyPress})
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40)))
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}, Kind: tui.KeyPress})
	if len(app.unread.writer.updates) != 3 {
		t.Fatalf("Mark all read admits every shown answer: %d", len(app.unread.writer.updates))
	}
	pressKey(app, tui.KeyEsc, 0)
	if app.unreadOverlay != nil || app.unreadPlace == nil {
		t.Fatal("Esc closes and remembers the place")
	}
}
