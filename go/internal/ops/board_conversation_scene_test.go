package ops

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// testProjection is selected_conversation.rs test_projection: every due
// read answers, each unread body is text, and pane output is unavailable.
func testProjection(plan *conversationPlan, body string) conversationProjection {
	return testProjectionWithPane(plan, body, nil)
}

// testProjectionWithPane observes one pane output a minute old, when given.
func testProjectionWithPane(plan *conversationPlan, body string, pane *string) conversationProjection {
	var projection conversationProjection
	if plan.finals {
		empty := []*Object{}
		projection.finals, projection.finalsRan = &empty, true
	}
	if plan.sent {
		projection.sent, projection.sentRan = []*Object{}, true
	}
	for _, message := range plan.messages {
		if !message.acquired {
			projection.bodies = append(projection.bodies, projectedBody{key: message.key, body: body})
		}
	}
	if plan.pane != nil {
		projection.pane = &paneObservation{kind: observationUnavailable}
		if pane != nil {
			item := recentItem{text: *pane, provider: "codex", endedMS: nowMS() - 60_000, originalBytes: uint64(len(*pane))}
			projection.pane = &paneObservation{kind: observationObserved, page: &recentPage{items: []recentItem{item}}}
		}
	}
	return projection
}

// loadingConversation is conversation/tests.rs loading_workspace: one
// retained reply a minute old and a managed selected read.
func loadingConversation(t *testing.T, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "loaded-thread", "submittedAtMs", Num(nowMS()-60_000), "status", "retained")}
	app.selected.managed = true
	return app
}

// reportedMarkdownCase is markdown_packet.rs reported_case.
func reportedMarkdownCase(t *testing.T, scene string, look Look) *boardApp {
	app := loadingConversation(t, look)
	app.view.home.workspace.SquadLooks = nil
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)))
	plan := app.conversationRead()
	if plan == nil {
		t.Fatal("the painted conversation asks for its read")
	}
	app.applyConversation(*plan, testProjection(plan, reportedQuote))
	// Narrow layouts show one pane; keep the message visible.
	app.focus = 1
	return app
}

// conversationRefreshCase is conversation/tests/refresh.rs capture_case: a
// loading mark, or held content while a read refreshes it, or the one
// complete publication that follows.
func conversationRefreshCase(t *testing.T, scene string, look Look) *boardApp {
	app := loadingConversation(t, look)
	app.view.home.workspace.SquadLooks = nil
	if scene == "conversation-loading" {
		return app
	}
	read := func(body, pane string) {
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)))
		plan := app.conversationRead()
		if plan == nil {
			t.Fatal("the painted conversation asks for its read")
		}
		app.applyConversation(*plan, testProjectionWithPane(plan, body, &pane))
	}
	read("The retained conversation is available.\nThis exact source stays visible during refresh.", "Retained provider output.")
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, sceneSize[0], sceneSize[1])))
	app.rowDetails.sentStale = true
	for _, session := range app.conversation.sessions {
		session.paneFresh = false
	}
	switch scene {
	case "conversation-refreshing":
		// The read has outlasted the spinner delay at the oracle's clock.
		since := uint64(1_791_600_000_000 - 1_000)
		app.conversation.sessions[keyOf(app.view.meID, sceneMember)].refreshingMS = &since
	case "conversation-refreshed":
		// A new final appends to, rather than overwrites, the held conversation.
		app.view.replies = append(app.view.replies, Obj("recipientId", sceneMember, "requestId", "new-complete-final", "submittedAtMs", Num(nowMS()-1_000), "status", "retained"))
		read("The refreshed conversation arrived in one publication.\nAll of this source is available together.", "Fresh provider output.")
	}
	return app
}

// replyBody is conversation/tests.rs body: count lines with a trailing hard break.
func replyBody(prefix string, count int) string {
	var text strings.Builder
	for n := range count {
		fmt.Fprintf(&text, "%s line %03d  \n", prefix, n)
	}
	return text.String()
}

// conversationFixture is conversation/tests.rs workspace_fixture.
func conversationFixture(t *testing.T, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "req_44444444-4444-4444-8444-444444444444", "response", replyBody("worker", 90))}
	return app
}

func drawScene(app *boardApp) { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))) }

// answerPagingCase is conversation/tests/answer_paging.rs capture_case.
func answerPagingCase(t *testing.T, scene string, look Look) *boardApp {
	app := conversationFixture(t, look)
	app.focus = 1
	app.view.home.workspace.SquadLooks = nil
	app.view.replies[0].Set("response", "The stored reply stays distinct from pane answers.")
	app.view.replies[0].Set("submittedAtMs", Num(nowMS()-120_000))
	drawScene(app)
	read := app.paneOutputPlan()
	if read == nil {
		t.Fatal("the painted conversation asks for pane output")
	}
	capture, next := true, uint64(50)
	page := &recentPage{capture: &capture, nextBefore: &next}
	for index := range 2 {
		text := fmt.Sprintf("Retained answer %d\nThe exact answer remains readable.", index)
		page.items = append(page.items, recentItem{text: text, provider: "codex", endedMS: nowMS() - 60_000 + uint64(index)*10_000,
			originalBytes: uint64(len(text)), session: ptr("session")})
	}
	switch scene {
	case "answer-truncated":
		page.items[1].truncated, page.items[1].originalBytes = true, 20_000
	case "answer-dropped":
		through := nowMS() - 180_000
		page.nextBefore, page.coverage = nil, recentCoverage{olderDropped: true, droppedThroughMS: &through}
	case "answer-capture-disabled", "answer-capture-disabled-empty":
		disabled := false
		page.capture, page.nextBefore = &disabled, nil
		if scene == "answer-capture-disabled-empty" {
			page.items = nil
		}
	}
	app.applyAnswerRead(*read, paneObservation{kind: observationObserved, page: page})
	drawScene(app)
	app.scrollPane(PaneReplies, scrollStep{top: true})
	if scene == "answer-page-failed" {
		older := app.paneOutputPlan()
		if older == nil {
			t.Fatal("the top asks for older answers")
		}
		app.applyAnswerRead(*older, paneObservation{kind: observationUnavailable})
		drawScene(app)
		app.scrollPane(PaneReplies, scrollStep{top: true})
	}
	if scene == "answer-truncated" {
		app.scrollPane(PaneReplies, scrollStep{bottom: true})
	}
	return app
}
