package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// testProjection is selected_conversation.rs test_projection: every due
// read answers, each unread body is text, and pane output is unavailable.
func testProjection(plan *conversationPlan, body string) conversationProjection {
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
