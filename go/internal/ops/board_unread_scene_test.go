package ops

import (
	"testing"
)

// answersOf is home_leads/tests.rs answers_of: the answers page a results
// page's finals make.
func answersOf(results *Object) *Object {
	items, _ := Arr(results.Get("items"))
	var answers []any
	for _, item := range items {
		at, ok := U64(Path(item, "final", "submittedAtMs"))
		if !ok {
			continue
		}
		answers = append(answers, Obj("requestId", Path(item, "requestId"), "kind", Path(item, "kind"), "sender", Path(item, "sender"),
			"recipientId", Path(item, "recipientId"), "answeredAtMs", Num(at), "answer", "final", "revision", Num(1), "acknowledged", false))
	}
	var next any
	if cursor := results.Get("nextBefore"); cursor != nil {
		next = Obj("answeredAtMs", Path(cursor, "submittedAtMs"), "requestId", Path(cursor, "requestId"))
	}
	return Obj("items", answers, "nextBefore", next)
}

// testLeadPages is home_leads/tests.rs test_pages: a results page and an
// answers page through the worker's read.
func testLeadPages(t *testing.T, app *boardApp, actor string, results, answers *Object) {
	t.Helper()
	app.leads.setSender(&actor)
	read := readLeadPages(func(input *Object) (any, *SquadError) {
		switch view, _ := Str(input.Get("view")); view {
		case "results":
			return results, nil
		case "answers":
			return answers, nil
		}
		t.Fatalf("unexpected read %v", input)
		return nil, nil
	}, &actor)
	if read.calls != 2 {
		t.Fatalf("one results and one answers read: %d", read.calls)
	}
	app.leads.replace(read)
}

func testLeadResults(t *testing.T, app *boardApp, actor string, results *Object) {
	testLeadPages(t, app, actor, results, answersOf(results))
}

// unreadScene is app/workspace/tests.rs capture_case's unread-* tail.
func unreadScene(t *testing.T, app *boardApp, scene string) {
	actor := *app.view.meID
	partial := scene == "unread-working" || scene == "unread-squads"
	count := 2
	if partial {
		count = 50
	}
	var items []any
	for index := 1; index <= count; index++ {
		items = append(items, Obj("requestId", "unread-"+itoa(index), "kind", "request", "sender", Obj("identityId", actor),
			"recipientId", sceneMember, "recipientAcknowledged", true, "final", Obj("status", "retained", "submittedAtMs", Num(100+index))))
	}
	var next any
	if partial {
		next = Obj("submittedAtMs", Num(101), "requestId", "unread-1")
	}
	if scene == "unread-turn" {
		// A direct send answered by a captured turn alone: no final reply exists.
		turn := Obj("requestId", "unread-turn", "kind", "request", "sender", Obj("identityId", actor), "recipientId", sceneMember,
			"answeredAtMs", Num(101), "answer", "turn", "revision", Num(1), "acknowledged", false)
		testLeadPages(t, app, actor, Obj("items", []any{}, "nextBefore", nil), Obj("items", []any{turn}, "nextBefore", nil))
	} else {
		testLeadResults(t, app, actor, Obj("items", items, "nextBefore", next))
	}
	if scene == "unread-core-final" || scene == "unread-core-conflict" {
		app.view.replies = []*Object{
			Obj("recipientId", sceneMember, "requestId", "unread-1", "submittedAtMs", Num(101), "response", "An acquired final stays read across views."),
			Obj("recipientId", sceneMember, "requestId", "unread-2", "submittedAtMs", Num(102), "response", "A newer answer remains unread until its body is seen."),
		}
		answer := *app.unreadPage().answer(sceneMember, "unread-1")
		outcome := ackOutcome{kind: ackAcknowledged}
		if scene == "unread-core-conflict" {
			outcome = ackOutcome{kind: ackConflict, current: 2}
		}
		app.finishedUnread(&ackCompleted{actor: actor, items: []ackItem{{answer: answer, outcome: outcome}}}, nil)
		app.focus = 1
	}
	switch scene {
	case "unread-chip-hover":
		app.composerUnreadHover = true
	case "unread-idle":
		snapshot := &app.view.home.workspace
		snapshot.Roster.Members[sceneMember].State = ptr("idle")
		state := snapshot.Roster.Squads[0].MemberStates[sceneMember]
		state.State = ptr("idle")
		snapshot.Roster.Squads[0].MemberStates[sceneMember] = state
		snapshot.Rows[*app.workspace.Selected].Set("state", "idle")
	case "unread-waiting":
		snapshot := &app.view.home.workspace
		snapshot.Roster.Members[sceneMember].Waiting = true
		for index := range snapshot.Roster.Squads {
			if state, ok := snapshot.Roster.Squads[index].MemberStates[sceneMember]; ok {
				state.Waiting = true
				snapshot.Roster.Squads[index].MemberStates[sceneMember] = state
			}
		}
		snapshot.ShellCounts = snapshot.Roster.counts(nil)
		app.tab = TabAgents
	case "unread-squads":
		app.tab = TabAgents
		app.view.home.workspace.Roster.Squads[0].Lead = ptr(sceneMember)
		squad := squadTarget(sceneRoom)
		app.workspace.Selected = &squad
	case "unread-cleared":
		completed := ackCompleted{actor: actor}
		for _, answer := range app.unreadPage().answers(sceneMember) {
			completed.items = append(completed.items, ackItem{answer: answer, outcome: ackOutcome{kind: ackAcknowledged}})
		}
		app.finishedUnread(&completed, nil)
	}
}

// unreadCoreCaptureCase is the answered chat whose reply Core counts as an
// unread captured turn.
func unreadCoreCaptureCase(t *testing.T, look Look) *boardApp {
	app := chatCase(t, "chat-answered", look)
	actor := *app.view.meID
	testLeadPages(t, app, actor, Obj("items", []any{}, "nextBefore", nil), Obj("items", []any{Obj("requestId", sentRequest, "kind", "request",
		"sender", Obj("identityId", actor), "recipientId", sceneMember, "answeredAtMs", Num(nowMS()-500), "answer", "turn", "revision", Num(2), "acknowledged", false)}, "nextBefore", nil))
	return app
}
