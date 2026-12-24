package ops

import (
	"strconv"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Unread overlay scenes (unread_overlay/tests.rs capture_case).

const otherMember = "66666666-6666-4666-8666-666666666666"

// twoMemberBoard adds core-ops beside worker in the product squad.
func twoMemberBoard(t *testing.T, look Look) *boardApp {
	app := sceneBoard(t, look)
	roster := &app.view.home.workspace.Roster
	member := *roster.Members[sceneMember]
	member.ID, member.Name = otherMember, "core-ops"
	roster.Members[otherMember] = &member
	roster.Squads[0].Members = append(roster.Squads[0].Members, otherMember)
	return app
}

type answerFixture struct {
	member, request string
	at              uint64
	kind            string
}

func answersDocument(actor string, items []answerFixture) *Object {
	answers := []any{}
	for _, item := range items {
		answers = append(answers, Obj("requestId", item.request, "recipientId", item.member, "sender", Obj("identityId", actor),
			"kind", "request", "answeredAtMs", Num(item.at), "answer", item.kind, "revision", Num(1), "acknowledged", false))
	}
	return Obj("items", answers, "nextBefore", nil)
}

func installAnswers(t *testing.T, app *boardApp, items []answerFixture) {
	actor := *app.view.meID
	testLeadPages(t, app, actor, Obj("items", []any{}, "nextBefore", nil), answersDocument(actor, items))
}

// replyObservation is the member's loaded answers: one reply per request.
func replyObservation(t *testing.T, actor, member string, items [][2]string) paneObservation {
	entries := []any{}
	for _, item := range items {
		entries = append(entries, Obj("entryId", "entry-"+item[0], "inputBatchId", "batch", "kind", "reply", "requestId", item[0],
			"availability", "retained", "text", item[1], "truncated", false, "originalBytes", Num(uint64(len(item[1]))),
			"acknowledgements", []any{Obj("identityId", actor, "requestId", item[0], "revision", Num(1))}, "acknowledgementsTruncated", false))
	}
	return parsedTimeline(t, member, Obj("identityId", member, "entries", entries, "responses", []any{},
		"coverage", Obj("olderDropped", false), "capture", Obj("enabled", true)))
}

func parsedTimeline(t *testing.T, member string, document *Object) paneObservation {
	t.Helper()
	timeline := parseTimeline(member, document)
	if timeline == nil {
		t.Fatalf("timeline %v", document)
	}
	return paneObservation{kind: observationObserved, page: &recentPage{timeline: timeline}}
}

// unavailableObservation keeps a reply's and a final's metadata without text.
func unavailableObservation(t *testing.T, actor, member, reply, turn string) paneObservation {
	return parsedTimeline(t, member, Obj("identityId", member, "entries", []any{
		Obj("entryId", "reply-entry", "kind", "reply", "requestId", reply, "availability", "unavailable", "acknowledgements", []any{}, "acknowledgementsTruncated", false),
		Obj("entryId", "turn-entry", "kind", "final", "responseId", "rsp_unavailable", "availability", "unavailable",
			"acknowledgements", []any{Obj("identityId", actor, "requestId", turn, "revision", Num(1))}, "acknowledgementsTruncated", false),
	}, "responses", []any{}, "coverage", Obj("olderDropped", false), "capture", Obj("enabled", true)))
}

func arriveAnswers(app *boardApp, member string, observation paneObservation) {
	app.unreadOverlay.arrivedRead(member, observation)
}

func acknowledgeShown(app *boardApp) {
	completed := ackCompleted{actor: *app.view.meID}
	for _, key := range app.unreadOverlay.sortedKeys() {
		completed.items = append(completed.items, ackItem{app.unreadOverlay.items[key], ackOutcome{kind: ackAcknowledged}})
	}
	app.finishedUnread(&completed, nil)
}

// settleSelected acknowledges the selected answer, as the writer settles
// it before the board adopts the outcome.
func settleSelected(t *testing.T, app *boardApp) {
	answer := app.unreadOverlay.selectedAnswer()
	if answer == nil {
		t.Fatal("no selected answer")
	}
	completed := ackCompleted{actor: *app.view.meID, items: []ackItem{{*answer, ackOutcome{kind: ackAcknowledged}}}}
	if err := app.unread.local.completed(completed); err != nil {
		t.Fatal(err)
	}
	app.finishedUnread(&completed, nil)
}

func unreadOverlayCase(t *testing.T, scene string, look Look) *boardApp {
	now := nowMS()
	app := twoMemberBoard(t, look)
	zone, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	app.localZone = zone
	app.view.home.workspace.SquadLooks = nil
	actor := *app.view.meID
	newer := "final"
	if scene == "unread-overlay-unavailable" {
		newer = "turn"
	}
	installAnswers(t, app, []answerFixture{{sceneMember, "w-old", now - 2_000_000, "final"}, {sceneMember, "w-new", now - 600_000, newer},
		{otherMember, "c-one", now - 900_000, "final"}})
	scope := unreadScope{kind: unreadAll}
	if scene == "unread-overlay-agent" || len(scene) > len("unread-overlay-local-") && scene[:len("unread-overlay-local-")] == "unread-overlay-local-" {
		scope = unreadScope{kind: unreadMember, members: []string{sceneMember}}
	}
	app.openUnread(scope)
	worker := func() paneObservation {
		return replyObservation(t, actor, sceneMember, [][2]string{{"w-old", "Rebased the branch.\n\nThe checks are green."}, {"w-new", "Opened the pull request."}})
	}
	core := replyObservation(t, actor, otherMember, [][2]string{{"c-one", "The migration is in."}})
	switch scene {
	case "unread-overlay-unavailable":
		arriveAnswers(app, sceneMember, unavailableObservation(t, actor, sceneMember, "w-old", "w-new"))
		arriveAnswers(app, otherMember, replyObservation(t, actor, otherMember, nil))
	case "unread-overlay-older":
		acknowledgeShown(app)
		app.unreadOverlay.nextBefore = Obj("answeredAtMs", Num(now-2_000_000), "requestId", "w-old")
		read := app.unreadOverlay.nextPage(actor)
		if read == nil {
			t.Fatal("the continuation is due")
		}
		older := readUnreadPage(actor, answersDocument(actor, []answerFixture{{sceneMember, "older-answer", now - 3_000_000, "final"}}))
		app.unreadPageArrived(app.unreadOverlay.session, *read, older, "")
		arriveAnswers(app, sceneMember, replyObservation(t, actor, sceneMember, nil))
		arriveAnswers(app, otherMember, core)
	case "unread-overlay-loading":
	case "unread-overlay-failed":
		arriveAnswers(app, sceneMember, worker())
		arriveAnswers(app, otherMember, paneObservation{kind: observationUnavailable})
	case "unread-overlay-agent":
		arriveAnswers(app, sceneMember, worker())
	default:
		arriveAnswers(app, sceneMember, worker())
		arriveAnswers(app, otherMember, core)
	}
	switch scene {
	case "unread-overlay-detail":
		app.unreadOverlay.detailOpen = true
	case "unread-overlay-read":
		acknowledgeShown(app)
	case "unread-overlay-confirm":
		app.key(tui.KeyEvent{Code: tui.CharKey('a'), Kind: tui.KeyPress})
	case "unread-overlay-empty":
		installAnswers(t, app, nil)
		app.openUnread(unreadScope{kind: unreadAll})
	case "unread-overlay-hover":
		hover := 1
		app.unreadOverlay.hover = &hover
	case "unread-overlay-local-marked", "unread-overlay-local-reopened", "unread-overlay-local-cap":
		settleSelected(t, app)
		if scene == "unread-overlay-local-cap" {
			for index := 0; index < maxUnreadMarks; index++ {
				if err := app.unread.local.mark(actor, unreadAnswer{request: "manual-cap-" + strconv.Itoa(index), member: otherMember,
					answeredAtMS: now - 4_000_000, kind: answerFinal, revision: 1, acknowledged: true}); err != nil {
					t.Fatal(err)
				}
			}
		}
		app.key(tui.KeyEvent{Code: tui.CharKey('r'), Kind: tui.KeyPress})
		if scene == "unread-overlay-local-reopened" {
			pressKey(app, tui.KeyEsc, 0)
			app.openUnread(unreadScope{kind: unreadMember, members: []string{sceneMember}})
			arriveAnswers(app, sceneMember, worker())
		}
	}
	return app
}
