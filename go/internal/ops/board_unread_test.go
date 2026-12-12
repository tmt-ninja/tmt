package ops

import "testing"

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
	if failure != "" {
		t.Fatal(failure)
	}
	want := []ackOutcome{{kind: ackAcknowledged}, {kind: ackAcknowledged}, {kind: ackConflict, current: 2}, {kind: ackNotFound}}
	for index, item := range completed.items {
		if item.outcome != want[index] {
			t.Fatalf("item %d: %+v", index, item.outcome)
		}
	}
	if _, failure := readAckCompleted("actor", answers, document(2)); failure == "" {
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
	if _, ok := writer.offer(); !ok {
		t.Fatal("the first page is offered")
	}
	if _, ok := writer.offer(); ok {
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
	app.acknowledgmentsWritten("actor", first, completed, "")
	if len(writer.updates) != 1 {
		t.Fatalf("one request remains: %d", len(writer.updates))
	}
	if _, ok := writer.offer(); !ok {
		t.Fatal("the remaining request is offered")
	}
}

func TestAcknowledgedAnswersLeaveTheCountAndAFailureSaysHowToRetry(t *testing.T) {
	app := sceneCase(t, "unread-idle", boardLooks()[0].look)
	page := app.unreadPage()
	if count := page.count(sceneMember); count.total != 2 {
		t.Fatalf("count %+v", count)
	}
	answer := *page.answer(sceneMember, "unread-1")
	app.acknowledgmentsWritten(*app.view.meID, []unreadAnswer{answer}, &ackCompleted{actor: *app.view.meID, items: []ackItem{{answer, ackOutcome{kind: ackAcknowledged}}}}, "")
	if count := app.unreadCount(sceneMember); count.total != 1 {
		t.Fatalf("count %+v", count)
	}
	// An answer Core already shows acknowledged carries no failure.
	other := *page.answer(sceneMember, "unread-2")
	app.acknowledgmentsWritten(*app.view.meID, []unreadAnswer{other}, nil, "Core is offline.")
	if app.notice == nil || app.notice.text != "Unread update failed: Core is offline. Reopen the conversation or use Mark read to retry." ||
		app.unread.writer.failure() != "Core is offline." {
		t.Fatalf("notice %+v", app.notice)
	}
}
