package ops

import (
	"fmt"
	"strconv"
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
func conversationRefreshCase(t *testing.T, scene string, look Look, size [2]uint16) *boardApp {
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
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1])))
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

func TestReaderHomeRequestsTheRetainedAnswerCursor(t *testing.T) {
	app := answerPagingPage(t, "answer-truncated", boardLooks()[0].look)
	session := app.conversation.sessions[*app.conversation.active]
	if app.paneOutputPlan() != nil {
		t.Fatal("no older page requested before Home")
	}
	pressKey(app, tui.KeyHome, 0)
	if plan := app.paneOutputPlan(); plan == nil || plan.before == nil || plan.before.recent == nil || *plan.before.recent != 50 || session.follow {
		t.Fatalf("Home must leave follow and request cursor 50: %+v", plan)
	}
	pressKey(app, tui.KeyEnd, 0)
	if !session.follow {
		t.Fatal("End must resume follow")
	}
}

func answerPagingPage(t *testing.T, scene string, look Look) *boardApp {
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
	return app
}

// answerPagingCase is conversation/tests/answer_paging.rs capture_case.
func answerPagingCase(t *testing.T, scene string, look Look) *boardApp {
	app := answerPagingPage(t, scene, look)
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

const (
	timelineViewer   = "33333333-3333-4333-8333-333333333333"
	timelineOther    = "44444444-4444-4444-8444-444444444444"
	timelineQuestion = "Ben asks about CI and savings"
	timelineA        = "Answer A about CI and savings"
	timelineDigest   = "Core asks about the next fix"
	timelineB        = "Answer B about the next fix"
	oracleNow        = uint64(1_791_600_000_000)
)

func incidentInput(id, sender, name, text string) *Object {
	return Obj("entryId", id, "inputBatchId", "batch-g", "kind", "input", "requestId", id, "sender", Obj("identityId", sender, "name", name),
		"delivery", "delivered", "availability", "retained", "text", text, "truncated", false, "originalBytes", Num(len(text)))
}

func timelineFinalEntry(id, response, actor, request string, revision uint64) *Object {
	return Obj("entryId", id, "inputBatchId", "batch-g", "kind", "final", "responseId", response, "availability", "retained",
		"acknowledgements", []any{Obj("identityId", actor, "requestId", request, "revision", Num(revision))}, "acknowledgementsTruncated", false)
}

func timelineResponse(id, text string, ended uint64) *Object {
	return Obj("responseId", id, "text", text, "provider", "claude", "endedMs", Num(ended), "truncated", false, "originalBytes", Num(len(text)))
}

// timelineIncident is the committed page of the incident regression.
func timelineIncident() *Object {
	return Obj("identityId", sceneMember, "entries", []any{incidentInput("person", timelineViewer, "Ben", timelineQuestion),
		timelineFinalEntry("stop-z", "rsp_A", timelineViewer, "person", 7), incidentInput("digest", timelineOther, "core-1", timelineDigest),
		timelineFinalEntry("stop-a", "rsp_B", timelineOther, "digest", 8)},
		"responses", []any{timelineResponse("rsp_A", timelineA, oracleNow-1000), timelineResponse("rsp_B", timelineB, oracleNow-5000)},
		"coverage", Obj("olderDropped", false), "capture", Obj("enabled", true))
}

// timelineSetup is conversation/timeline/tests.rs setup without a live send.
func timelineSetup(t *testing.T, look Look, document *Object, live bool) *boardApp {
	app := sceneBoard(t, look)
	app.view.me = ptr("Ben")
	app.view.home.workspace.SquadLooks = nil
	app.view.home.workspace.Rows[*app.workspace.Selected].Set("name", "tmt-infra-lead")
	app.view.home.workspace.Roster.Members[sceneMember].Name = "tmt-infra-lead"
	if app.references.agents == nil {
		app.references.agents = map[string]inventoryAgent{}
	}
	app.references.agents[timelineOther] = inventoryAgent{name: "core-1", canonical: "core-1"}
	app.focus = 1
	drawTimeline(app)
	if live {
		ticket := beginSend(t, app, timelineQuestion, nowMS())
		result := delivered("person")
		app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: result}, what: "Message", to: "tmt-infra-lead"})
		app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEsc}})
		drawTimeline(app)
	}
	owner := app.conversationFinals()
	if owner == nil {
		t.Fatal("the painted conversation has an owner")
	}
	send, _ := Decode([]byte(fmt.Sprintf(`{"requestId":"person","preparedAtMs":%d,"text":%q,"truncated":false,"mode":"passthrough",
		"messageState":{"state":"delivered","reason":{"text":"delivered"}},
		"passthrough":{"state":"answered","boundAtMs":%d,"settledAtMs":%d,
			"answer":{"responseId":"rsp_A","text":%q,"truncated":false,"provider":"claude","endedMs":%d}}}`,
		oracleNow-10000, timelineQuestion, oracleNow-9000, oracleNow-900, timelineA, oracleNow-1000)))
	app.applySent(sentKey(*owner), []*Object{send.(*Object)}, nil)
	for _, session := range app.conversation.sessions {
		session.paneFresh = false
	}
	read := app.paneOutputPlan()
	timeline := parseTimeline(sceneMember, document)
	if read == nil || timeline == nil {
		t.Fatal("the timeline page is admitted")
	}
	app.applyAnswerRead(*read, paneObservation{kind: observationObserved, page: timelineObservation(timeline)})
	return app
}

// timelineCase is conversation/timeline/tests.rs capture_case.
func timelineCase(t *testing.T, scene string, look Look) *boardApp {
	document := timelineIncident()
	entries := func() []any { list, _ := Arr(document.Get("entries")); return list }
	entry := func(index int) *Object { return entries()[index].(*Object) }
	switch scene {
	case "timeline-pruned":
		entry(1).Set("availability", "unavailable")
		responses, _ := Arr(document.Get("responses"))
		document.Set("responses", responses[1:])
	case "timeline-uncertain":
		entry(2).Set("delivery", "uncertain")
	case "timeline-failure":
		document.Set("entries", append(entries(), Obj("entryId", "failure", "inputBatchId", "batch-g", "kind", "failure", "failure", Obj("code", "budget_timeout"))))
	case "timeline-input-unavailable":
		input := entry(2)
		input.Set("availability", "unavailable")
		for _, field := range []string{"text", "truncated", "originalBytes"} {
			input.Remove(field)
		}
		input.Set("sender", Obj())
	case "timeline-mixed":
		list := entries()
		document.Set("entries", append([]any{list[0]}, list[2:]...))
		acks, _ := Arr(entry(2).Get("acknowledgements"))
		entry(2).Set("acknowledgements", append(acks, Obj("identityId", timelineViewer, "requestId", "person", "revision", Num(7))))
	case "timeline-page-start":
		document.Set("entries", entries()[1:])
		entry(0).Set("acknowledgements", []any{})
	}
	app := timelineSetup(t, look, document, scene == "timeline-incident-live")
	if scene == "timeline-page-start" {
		for _, session := range app.conversation.sessions {
			session.sent, session.stale = nil, true
		}
	}
	return app
}

// drawTimeline is conversation/timeline/tests.rs draw: 50 rows.
func drawTimeline(app *boardApp) { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 50))) }

// jumpDocument is turns question/answer turns of the Jump to latest scenes.
func jumpDocument(turns int) *Object {
	var entries, responses []any
	for index := range turns {
		request, answer := fmt.Sprintf("ask-%d", index), fmt.Sprintf("rsp-%d", index)
		entries = append(entries, incidentInput(request, timelineViewer, "Ben", fmt.Sprintf("Question %d about the release", index)),
			timelineFinalEntry(fmt.Sprintf("stop-%d", index), answer, timelineViewer, request, uint64(index)+1))
		responses = append(responses, timelineResponse(answer, fmt.Sprintf("Answer %d: the checks passed.\nNothing else changed.", index), oracleNow-60_000+uint64(index)*1_000))
	}
	return Obj("identityId", sceneMember, "entries", entries, "responses", responses,
		"coverage", Obj("olderDropped", false), "capture", Obj("enabled", true))
}

// applyTimeline is a newer read of the committed timeline.
func applyTimeline(t *testing.T, app *boardApp, document *Object) {
	for _, session := range app.conversation.sessions {
		session.paneFresh = false
	}
	read := app.paneOutputPlan()
	timeline := parseTimeline(sceneMember, document)
	if read == nil || timeline == nil {
		t.Fatal("the newer timeline page is admitted")
	}
	app.applyAnswerRead(*read, paneObservation{kind: observationObserved, page: timelineObservation(timeline)})
}

// jumpCase is conversation/timeline/tests.rs jump_capture.
func jumpCase(t *testing.T, scene string, look Look) *boardApp {
	app := timelineSetup(t, look, jumpDocument(8), false)
	drawTimeline(app)
	app.scrollPane(PaneReplies, scrollStep{top: true})
	if scene == "jump-latest-new" {
		applyTimeline(t, app, jumpDocument(9))
	}
	return app
}

const (
	sentQuestion = "Can you rerun the picker tests on main?"
	sentReply    = "Yes. All 14 picker tests pass on main 6899a9f2."
	sentRequest  = "req_55555555-5555-4555-8555-555555555555"
)

// beginSend is conversation/outgoing/tests.rs begin at the frozen clock at:
// Talk, paste, Enter, and the send's ticket.
func beginSend(t *testing.T, app *boardApp, text string, at uint64) sendTicket {
	t.Helper()
	held := frozenNowMS
	frozenNowMS = at
	defer func() { frozenNowMS = held }()
	app.perform(mustParseAction("talk"))
	if app.input == nil || app.input.compose != composeTalk {
		t.Fatal("Talk opens the composer")
	}
	app.paste(text)
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}})
	if len(app.jobs) == 0 {
		t.Fatalf("Enter sends: %+v", app.notice)
	}
	app.jobs = app.jobs[:len(app.jobs)-1]
	for _, session := range app.conversation.sessions {
		if count := len(session.outgoing); count > 0 {
			return session.outgoing[count-1].ticket
		}
	}
	t.Fatal("the send opened an outgoing entry")
	return sendTicket{}
}

func observeProvider(app *boardApp, phase Phase, since uint64) {
	app.view.home.workspace.Roster.Members[sceneMember].Activity = ObservedActivity{Phase: phase, SinceMS: &since, LastMS: &since}
}

// sentCase is outgoing/tests/captures.rs fixture for the six sent-* scenes.
func sentCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	name := "night-2"
	if scene == "sent-unknown" {
		name = "mkt-gemini"
	}
	app.view.me = ptr("you")
	app.view.home.workspace.SquadLooks = nil
	app.view.home.workspace.Rows[*app.workspace.Selected].Set("name", name)
	app.view.home.workspace.Roster.Members[sceneMember].Name = name
	sent := oracleNow - 180_000
	switch scene {
	case "sent-sending":
		sent = oracleNow - 1_000
	case "sent-earlier", "sent-working":
		sent = oracleNow - 42_000
	}
	ticket := beginSend(t, app, sentQuestion, sent)
	if scene != "sent-sending" {
		app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: &accepted{request: sentRequest, disposition: dispositionSent}},
			what: "Message", to: name})
		app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEsc}})
		if app.input != nil {
			t.Fatal("accepted-send captures use the idle input")
		}
		app.notice = nil
	}
	app.focus = 1
	switch scene {
	case "sent-working":
		observeProvider(app, PhaseWorking, oracleNow-42_000)
	case "sent-earlier":
		observeProvider(app, PhaseWorking, oracleNow-180_000)
	case "sent-replied":
		app.view.replies = append(app.view.replies, Obj("recipientId", sceneMember, "requestId", sentRequest, "submittedAtMs", Num(oracleNow), "response", sentReply))
	case "sent-finished":
		observeProvider(app, PhaseWorking, sent)
		held := frozenNowMS
		frozenNowMS = sent
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 148, 51)))
		frozenNowMS = held
		observeProvider(app, PhaseIdle, oracleNow-120_000)
	default:
		app.view.home.workspace.Roster.Members[sceneMember].Activity = ObservedActivity{}
	}
	return app
}

const sentUnboundReason = "session not bound · run: tmt resume -- night-2"

// chatCase is outgoing/tests/captures.rs chat_fixture.
func chatCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.me = ptr("you")
	app.view.home.workspace.SquadLooks = nil
	app.view.home.workspace.Rows[*app.workspace.Selected].Set("name", "night-2")
	app.view.home.workspace.Roster.Members[sceneMember].Name = "night-2"
	at := oracleNow - 42_000
	if scene == "chat-bound" {
		at = oracleNow - 3_600_000
	}
	ticket := beginSend(t, app, sentQuestion, at)
	fallback := scene == "chat-fallback"
	result := &accepted{request: sentRequest, disposition: dispositionSent, passthrough: !fallback, working: scene == "chat-bound"}
	switch {
	case fallback:
		result.disposition = dispositionQueued
		result.messageState = &deliveryFeedback{state: feedbackWaiting, text: "queued, the agent could not be reached"}
		result.canSendNow = true
		result.fallback = "There is no live pane."
	case scene == "chat-bound":
		result.messageState = &deliveryFeedback{state: feedbackWorking, text: "the agent has started on it"}
	case scene == "chat-unbound":
		result.messageState = &deliveryFeedback{state: feedbackDelivered, text: sentUnboundReason}
	default:
		result.messageState = &deliveryFeedback{state: feedbackDelivered, text: "delivered"}
	}
	app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: result}, what: "Message", to: "night-2"})
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 148, 51)))
	if !fallback {
		if app.conversationFinals() == nil {
			t.Fatal("visible capture owner")
		}
		state := map[string]string{"chat-pending": "pending", "chat-unbound": "pending", "chat-bound": "bound", "chat-no-answer": "no_answer"}[scene]
		if state == "" {
			state = "answered"
		}
		messageState := `{"state":"delivered","reason":{"text":"delivered"}}`
		switch scene {
		case "chat-bound":
			messageState = `{"state":"working","reason":{"text":"the agent has started on it"}}`
		case "chat-unbound":
			messageState = fmt.Sprintf(`{"state":"delivered","reason":{"text":%q}}`, sentUnboundReason)
		case "chat-answered":
			messageState = `{"state":"answered","reason":{"code":"answered_by_turn","text":"answered, the agent's turn ended with this reply"}}`
		case "chat-no-answer":
			messageState = `{"state":"unconfirmed","reason":{"code":"turn_ended_without_answer","text":"no answer captured: the agent's turn ended without a final message"}}`
		}
		settled := "null"
		if state == "answered" {
			settled = fmt.Sprint(oracleNow - 500)
		}
		send, err := Decode([]byte(fmt.Sprintf(`{"requestId":%q,"preparedAtMs":%d,"text":%q,"truncated":false,"mode":"passthrough","messageState":%s,
			"passthrough":{"state":%q,"boundAtMs":%d,"settledAtMs":%s,"answer":{"text":%q,"truncated":%t,"provider":"codex","endedMs":%d}}}`,
			sentRequest, at, sentQuestion, messageState, state, at+1, settled, sentReply, scene == "chat-truncated", oracleNow-1000)))
		if err != nil {
			t.Fatal(err)
		}
		app.applySent(sentKey{ticket.sender, sceneMember}, []*Object{send.(*Object)}, nil)
	}
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEsc}})
	app.notice = nil
	app.focus = 1
	return app
}

func drawWide(app *boardApp) { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 51))) }

func sentPacket(t *testing.T, request, text string, prepared uint64) *Object {
	send, err := Decode([]byte(fmt.Sprintf(`{"requestId":%q,"preparedAtMs":%d,"text":%q,"truncated":false,
		"mode":"passthrough","messageState":{"state":"delivered","reason":{"text":"delivered"}},
		"passthrough":{"state":"answered","boundAtMs":%d,"settledAtMs":%d,
			"answer":{"responseId":"rsp_linked","text":%q,"truncated":false,"provider":"codex","endedMs":%d}}}`,
		request, prepared, text, oracleNow-40_000, oracleNow-1_000, sentReply, oracleNow-1_000)))
	if err != nil {
		t.Fatal(err)
	}
	return send.(*Object)
}

// windowCaptureCase is captures.rs window_capture_fixture: an answered
// chat whose final Core linked as rsp_linked; restored drops the local sends.
func windowCaptureCase(t *testing.T, restored bool, look Look) *boardApp {
	app := chatCase(t, "chat-answered", look)
	drawWide(app)
	owner := app.conversationFinals()
	if owner == nil {
		t.Fatal("visible capture owner")
	}
	app.applySent(sentKey(*owner), []*Object{sentPacket(t, sentRequest, sentQuestion, oracleNow-42_000)}, nil)
	drawWide(app)
	if restored {
		for _, session := range app.conversation.sessions {
			session.outgoing, session.stale = nil, true
			break
		}
	}
	return app
}

func windowItem() recentItem {
	return recentItem{responseID: ptr("rsp_linked"), text: sentReply, provider: "codex", endedMS: oracleNow - 1_007, originalBytes: uint64(len(sentReply))}
}

// observePane is captures.rs observe_pane.
func observePane(t *testing.T, app *boardApp, items []recentItem) {
	for _, session := range app.conversation.sessions {
		session.paneFresh = false
	}
	read := app.paneOutputPlan()
	if read == nil {
		t.Fatal("the pane output read is due")
	}
	for index := range items {
		if items[index].originalBytes == 0 {
			items[index].originalBytes = uint64(len(items[index].text))
		}
	}
	app.applyAnswerRead(*read, paneObservation{kind: observationObserved, page: &recentPage{items: items}})
}

// chatWindowCase is the window-capture chat scenes of captures.rs fixture.
func chatWindowCase(t *testing.T, scene string, look Look) *boardApp {
	switch scene {
	case "chat-reconciled", "chat-reconciled-restored":
		app := windowCaptureCase(t, scene == "chat-reconciled-restored", look)
		observePane(t, app, []recentItem{windowItem()})
		return app
	case "chat-joined-answer":
		app := windowCaptureCase(t, true, look)
		owner := app.conversationFinals()
		app.applySent(sentKey(*owner), []*Object{sentPacket(t, sentRequest, sentQuestion, oracleNow-42_000),
			sentPacket(t, "joined-request", "Another message in the same turn", oracleNow-42_000+1)}, nil)
		observePane(t, app, []recentItem{windowItem()})
		return app
	}
	app := windowCaptureCase(t, true, look)
	item := windowItem()
	switch scene {
	case "chat-linked-different-text":
		item.text, item.truncated, item.originalBytes = "The pane retained a different-length copy of this same final.", true, 0
		item.endedMS -= 90_000
	case "chat-unlinked-identical":
		item.responseID = nil
	case "chat-distinct-identical":
		item.responseID = ptr("rsp_independent")
	}
	items := []recentItem{item}
	if scene == "chat-pruned-final" {
		items = nil
	}
	observePane(t, app, items)
	return app
}

var (
	turnRequests = []string{"req_61111111-1111-4111-8111-111111111111", "req_62222222-2222-4222-8222-222222222222", "req_63333333-3333-4333-8333-333333333333"}
	turnTexts    = []string{"first question about cpu", "second question about the night", "third question about the gui seat"}
)

const turnAnswer = "One answer to all three questions."

func drawTall(app *boardApp) { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 60))) }

// sendSpec is one direct send of captures.rs sends_scene.
type sendSpec struct {
	text        string
	atMS        uint64
	failed      bool
	passthrough string
	state       [2]string
}

func newSendSpec(text string, at uint64, passthrough string) sendSpec {
	return sendSpec{text: text, atMS: at, passthrough: passthrough, state: [2]string{"delivered", "delivered"}}
}

func delivered(request string) *accepted {
	return &accepted{request: request, disposition: dispositionSent, passthrough: true,
		messageState: &deliveryFeedback{state: feedbackDelivered, text: "delivered"}}
}

// sendsScene is captures.rs sends_scene: each spec sent and answered, then
// Core's sends list.
func sendsScene(t *testing.T, look Look, restored bool, specs []sendSpec, requests []string) *boardApp {
	app := sceneBoard(t, look)
	app.view.me = ptr("you")
	app.view.home.workspace.SquadLooks = nil
	for index, each := range specs {
		ticket := beginSend(t, app, each.text, each.atMS)
		outcome := sendOutcome{accepted: delivered(requests[index])}
		if each.failed {
			outcome = sendOutcome{err: newError("SEND_FAILED", "not delivered")}
		}
		app.finishedSend(sendCompleted{ticket: &ticket, outcome: outcome, what: "Message", to: "worker"})
		if each.failed {
			// The kept draft is cleared, as a person would.
			app.input.text.Clear()
		}
		app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEsc}})
		app.notice = nil
	}
	drawTall(app)
	owner := app.conversationFinals()
	if owner == nil {
		t.Fatal("visible capture owner")
	}
	var sent []*Object
	for index, each := range specs {
		if each.failed {
			continue
		}
		send, err := Decode([]byte(fmt.Sprintf(`{"requestId":%q,"preparedAtMs":%d,"text":%q,"truncated":false,"mode":"passthrough",
			"messageState":{"state":%q,"reason":{"text":%q}},"passthrough":%s}`, requests[index], each.atMS, each.text, each.state[0], each.state[1], each.passthrough)))
		if err != nil {
			t.Fatal(err)
		}
		sent = append(sent, send.(*Object))
	}
	app.applySent(sentKey(*owner), sent, nil)
	if restored {
		for _, session := range app.conversation.sessions {
			session.outgoing, session.stale = nil, true
			break
		}
	}
	return app
}

// committedTimeline is captures.rs committed_inputs: the committed timeline
// of these inputs and, when given, their one final.
func committedTimeline(t *testing.T, app *boardApp, texts, requests []string, response *[3]string) {
	read := app.paneOutputPlan()
	if read == nil {
		for _, session := range app.conversation.sessions {
			session.paneFresh = false
		}
		read = app.paneOutputPlan()
	}
	if read == nil {
		t.Fatal("the pane output read is due")
	}
	viewer := *app.view.meID
	var entries, responses []any
	for index, text := range texts {
		entries = append(entries, Obj("entryId", requests[index], "inputBatchId", "explicit-batch", "kind", "input", "requestId", requests[index],
			"sender", Obj("identityId", viewer, "name", "you"), "delivery", "delivered", "availability", "retained", "text", text, "truncated", false, "originalBytes", Num(len(text))))
	}
	if response != nil {
		entries = append(entries, Obj("entryId", "explicit-final", "inputBatchId", "explicit-batch", "kind", "final", "responseId", response[0], "availability", "retained",
			"acknowledgements", []any{}, "acknowledgementsTruncated", false))
		ended, _ := strconv.ParseUint(response[2], 10, 64)
		responses = append(responses, timelineResponse(response[0], response[1], ended))
	}
	value := Obj("identityId", read.key.agent, "entries", entries, "responses", responses, "coverage", Obj("olderDropped", false), "capture", Obj("enabled", true))
	timeline := parseTimeline(read.key.agent, value)
	if timeline == nil {
		t.Fatal("the committed timeline parses")
	}
	app.applyAnswerRead(*read, paneObservation{kind: observationObserved, page: &recentPage{timeline: timeline}})
}

// oneTurnCase is captures.rs one_turn_scene.
func oneTurnCase(t *testing.T, scene string, look Look) *boardApp {
	now := oracleNow
	request := func(index int) string { return fmt.Sprintf("req_7%07d-1111-4111-8111-111111111111", index) }
	blockRequests := []string{request(0), request(1), request(2)}
	const working = `{"state":"bound"}`
	var app *boardApp
	switch scene {
	case "chat-block-working":
		first := newSendSpec("first message", now-30_000, working)
		first.state = [2]string{"working", "working…"}
		app = sendsScene(t, look, false, []sendSpec{first, newSendSpec("second message", now-20_000, `{"state":"pending"}`),
			newSendSpec("third message", now-10_000, `{"state":"pending"}`)}, blockRequests)
	case "chat-block-paragraphs":
		app = sendsScene(t, look, false, []sendSpec{
			newSendSpec("short opener", now-120_000, fmt.Sprintf(`{"state":"answered","boundAtMs":%d,"settledAtMs":%d,"answer":{"text":%q,"truncated":false,"provider":"claude","endedMs":%d}}`,
				now-119_000, now-1_000, turnAnswer, now-1_000)),
			newSendSpec("paragraph one of the long message\n\nparagraph two of the long message\n\nparagraph three of the long message", now-90_000, `{"state":"no_answer"}`),
			newSendSpec("short closer", now-70_000, `{"state":"no_answer"}`)}, blockRequests)
	case "chat-block-failed":
		failed := newSendSpec("broken message", now-20_000, "null")
		failed.failed = true
		app = sendsScene(t, look, false, []sendSpec{newSendSpec("first message", now-30_000, working), failed,
			newSendSpec("third message", now-10_000, `{"state":"pending"}`)}, blockRequests)
	default:
		answered := fmt.Sprintf(`{"state":"answered","boundAtMs":%d,"settledAtMs":%d,"answer":{"responseId":"rsp_explicit","text":%q,"truncated":false,"provider":"claude","endedMs":%d}}`,
			now-119_000, now-1_000, turnAnswer, now-1_000)
		app = sendsScene(t, look, scene == "chat-one-turn-restored", []sendSpec{newSendSpec(turnTexts[0], now-120_000, answered),
			newSendSpec(turnTexts[1], now-90_000, `{"state":"no_answer"}`), newSendSpec(turnTexts[2], now-70_000, `{"state":"no_answer"}`)}, turnRequests)
		committedTimeline(t, app, turnTexts, turnRequests, &[3]string{"rsp_explicit", turnAnswer, fmt.Sprint(now - 1_000)})
	}
	drawTall(app)
	return app
}

func TestRunResultKeepsReadingPosition(t *testing.T) {
	a := conversationFixture(t, boardLooks()[0].look)
	drawScene(a)
	a.scrollPane(PaneReplies, scrollStep{lines: -12})
	drawScene(a)
	key := *a.conversation.active
	s := a.conversation.sessions[key]
	before := a.scrollOffset(PaneReplies)
	if s.follow || before == 0 {
		t.Fatal("expected a paused reader")
	}
	draft := &boardInput{draftKey: &draftKey{sender: key.viewer, recipient: key.agent}, target: a.workspace.Selected, text: tui.NewEditor("! pwd"), to: "worker", squad: "product", compose: composeTalk}
	run := uint64(1)
	a.beginOutgoingRun(draft, "result", &run)
	drawScene(a)
	if s.follow || a.scrollOffset(PaneReplies) != before {
		t.Fatalf("result moved reader from %d to %d, follow=%v", before, a.scrollOffset(PaneReplies), s.follow)
	}
	a.beginOutgoingRun(draft, "message", nil)
	if !s.follow {
		t.Fatal("sending a message must resume follow")
	}
}

func TestChatScrollAcrossCodeBlocks(t *testing.T) {
	a := commandReaderCase(t, boardLooks()[0].look, strings.Repeat("before\n\n```sh\necho one\n```\n\nafter\n\n", 14))
	drawScene(a)
	s := a.conversation.sessions[*a.conversation.active]
	at := -1
	for i, links := range s.rendered.mapped.mentions {
		for _, link := range links {
			if link.target.kind == linkFenceRun {
				at = i + 1
				break
			}
		}
		if at >= 0 {
			break
		}
	}
	if at < 0 {
		t.Fatal("missing first block")
	}
	a.scrollPane(PaneReplies, scrollStep{top: true})
	a.scrollPane(PaneReplies, scrollStep{lines: at})
	drawScene(a)
	if a.scrollOffset(PaneReplies) != at || s.follow {
		t.Fatal("could not scroll to first block")
	}
	s.stale = true
	drawScene(a)
	if got := a.scrollOffset(PaneReplies); got != at {
		t.Fatalf("refresh jumped from row %d to %d", at, got)
	}
}

func TestChatScrollAndJumpInput(t *testing.T) {
	a := conversationFixture(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	var trace BoardTrace
	draw := func() string {
		frame := b.Draw(160, 36)
		lines, _ := encodeFrame(frame)
		return strings.Join(lines, "\n")
	}
	send := func(raw string) string {
		e, n, ok := tui.DecodeInputEvent([]byte(raw))
		if !ok || n != len(raw) {
			t.Fatalf("decode %q", raw)
		}
		trace.Input(b, e)
		return draw()
	}
	tail := draw()
	body := a.scrollFrame.drawn[PaneReplies].area
	end := a.scrollOffset(PaneReplies)
	if end < 10 || !strings.Contains(tail, "worker line 089") {
		t.Fatal(tail)
	}
	wheel := func(code int) string { return send(fmt.Sprintf("\x1b[<%d;%d;%dM", code, body.X+2, body.Y+2)) }
	earlier := wheel(64)
	if earlier == tail || a.scrollOffset(PaneReplies) != end-3 || !strings.Contains(earlier, "Jump to latest") || a.focused() != PaneRows {
		t.Fatal(earlier)
	}
	if frame := wheel(65); !strings.Contains(frame, "worker line 089") || a.conversation.jumpHit != nil {
		t.Fatal(frame)
	}
	wheel(64)
	hit := a.conversation.jumpHit
	if frame := send(fmt.Sprintf("\x1b[<0;%d;%dM", hit.X+1, hit.Y+1)); !strings.Contains(frame, "worker line 089") || a.conversation.jumpHit != nil {
		t.Fatal(frame)
	}
	prev := send("\t")
	if a.focused() != PaneReplies {
		t.Fatal(prev)
	}
	page := a.pageLines(PaneReplies)
	for _, tc := range []struct {
		key    string
		offset int
	}{{"A", end - 1}, {"B", end}, {"5~", end - page}, {"6~", end}, {"H", 0}, {"F", end}} {
		frame := send("\x1b[" + tc.key)
		if frame == prev || a.scrollOffset(PaneReplies) != tc.offset || (a.conversation.jumpHit == nil) != (tc.offset == end) {
			t.Fatalf("key %s offset %d want %d\n%s", tc.key, a.scrollOffset(PaneReplies), tc.offset, frame)
		}
		prev = frame
	}
}

func TestTranscriptReusesUnchangedMarkdown(t *testing.T) {
	a := timelineSetup(t, boardLooks()[0].look, jumpDocument(2), false)
	drawTimeline(a)
	const body = "Question 0 about the release"
	var session *convSession
	for _, s := range a.conversation.sessions {
		if s.rendered != nil && s.rendered.bodiesByText[body] != nil {
			session = s
			break
		}
	}
	if session == nil {
		t.Fatal("initial question missing")
	}
	first := session.rendered.bodiesByText[body]
	applyTimeline(t, a, jumpDocument(3))
	drawTimeline(a)
	if session.rendered.bodiesByText[body] != first || session.rendered.bodiesByText["Question 2 about the release"] == nil {
		t.Fatal("new answer should preserve earlier Markdown and add the new turn")
	}
	a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 126, 50)))
	if resized := session.rendered.bodiesByText[body]; resized == nil || resized == first {
		t.Fatal("width change did not rewrap the original question")
	}
}

func TestIndexedMentionBoundaries(t *testing.T) {
	row := func(id, name string) any { return Obj("id", id, "name", name, "canonicalName", name) }
	inventory := inventoryFromListed(Obj("identities", []any{
		row("one", "alpha"), row("two", "alpha.beta-1"), row("three", "dup"), row("four", "dup"), row("five", "團隊-5"),
	}))
	found := resolveMentions("alpha @alpha.beta-1 @dup #tmt:one 團隊-5。 @alpha2 @alpha", &inventory)
	if len(found) != 4 || found[0].identity != "two" || found[1].name != "alpha" || found[2].identity != "five" || found[3].identity != "one" {
		t.Fatalf("ambiguous, legacy or longest name resolved incorrectly: %+v", found)
	}
}

func TestConversationDrawAllocations(t *testing.T) {
	a := conversationFixture(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	if !bufferContains(b.Draw(200, 60), "worker line 089") {
		t.Fatal("expected an open conversation")
	}
	var frame *tui.Buffer
	allocs := testing.AllocsPerRun(10, func() {
		frame = b.Draw(200, 60)
	})
	t.Logf("200x60 conversation allocations per Draw: %.0f", allocs)
	if allocs > 2600 {
		t.Fatalf("steady conversation Draw allocated %.0f times", allocs)
	}
	if !bufferContains(frame, "worker line 089") {
		t.Fatal("conversation lost on repeated Draw")
	}
}
