package ops

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The kept-reply scenes (kept_replies.rs home_scene and
// conversation/timeline/tests.rs keep_capture).

// composeAndSend types text into the focused composer and sends it.
func composeAndSend(t *testing.T, app *boardApp, text string, keep bool) {
	t.Helper()
	app.input.text, app.input.keepReply = tui.NewEditor(text), keep
	jobs := len(app.jobs)
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}, Kind: tui.KeyPress})
	if len(app.jobs) == jobs {
		t.Fatalf("Enter sends: %+v", app.notice)
	}
	app.jobs = app.jobs[:jobs]
	for sequence := range app.composer.pending {
		app.finishDraft(sequence, true)
	}
}

// setOutgoingRequest settles every held send as accepted under request.
func setOutgoingRequest(app *boardApp, request string) {
	for _, session := range app.conversation.sessions {
		for _, entry := range session.outgoing {
			entry.outcome = &sendOutcome{accepted: &accepted{request: request, disposition: dispositionSent}}
		}
	}
}

func keptHomeCase(t *testing.T, scene string, look Look) *boardApp {
	now := nowMS()
	app := sceneBoard(t, look)
	app.kept.supported = ptr(true)
	member, ok := app.conversationMemberID()
	if !ok {
		t.Fatal("the scene board selects a member")
	}
	switch scene {
	case "kept-reply-draft":
		app.focusComposer()
		composeAndSend(t, app, "Can you confirm the cap?", true)
		app.input.text, app.input.keepReply = tui.NewEditor("Check the protocol decision."), true
	case "kept-reply-list", "kept-reply-expanded", "kept-reply-unpin", "kept-reply-yield":
		app.loading, app.selected.managed = false, false
		app.focusComposer()
		composeAndSend(t, app, "Can you confirm the 64-entry cap?", false)
		setOutgoingRequest(app, "req-kept-scene-first")
		composeAndSend(t, app, "Also check the 100-column layout.", false)
		pressKey(app, tui.KeyEsc, 0)
		app.kept.clearForSwitch(&member)
		app.kept.publish(member, []keptSummary{
			{key: "k2", member: member, source: keptFromRequest, atMS: now - 120_000, excerpt: "Protocol decision: use 64-entry cap per person."},
			{key: "k1", member: member, source: keptFromPassthrough, atMS: now - 360_000, excerpt: "Tests pass on +1.97.0 with zero warnings."},
		})
		app.focus = 1
		app.kept.focus()
		switch scene {
		case "kept-reply-expanded":
			app.kept.expandedKey = ptr("k2")
			app.kept.reader = &keptDetail{key: "k2", member: member, source: keptFromRequest, atMS: now - 120_000,
				text: "Use the 64-entry cap per person.\n\n```sh\ntmt x list --json\n```"}
		case "kept-reply-unpin":
			app.kept.unpinFocused = true
		}
	case "kept-reply-jumped":
		request := "req_77777777-7777-4777-8777-777777777777"
		app.loading, app.selected.managed, app.focus = false, false, 1
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)))
		owner := app.conversationFinals()
		at := now - 120_000
		app.applySent(sentKey(*owner), []*Object{
			Obj("requestId", "req_66666666-6666-4666-8666-666666666666", "preparedAtMs", Num(at-60_000), "text", "Check the protocol decision."),
			Obj("requestId", request, "preparedAtMs", Num(at), "text", "Can you confirm the 64-entry cap?", "keepReply", "kept"),
		}, nil)
		app.kept.clearForSwitch(&member)
		app.kept.publish(member, []keptSummary{{key: request, member: member, source: keptFromRequest, atMS: at, excerpt: "Protocol decision: use 64-entry cap per person."}})
		app.kept.focus()
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)))
		pressKey(app, tui.KeyEnter, 0)
		if !app.kept.collapsed {
			t.Fatal("the jump found its reply and collapsed the list")
		}
	case "kept-reply-not-kept":
		app.loading, app.selected.managed = false, false
		app.focusComposer()
		composeAndSend(t, app, "Can you confirm the cap?", true)
		pressKey(app, tui.KeyEsc, 0)
		setOutgoingRequest(app, "req-unkept-1")
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)))
		if owner := app.conversationFinals(); owner != nil {
			app.applySent(sentKey(*owner), []*Object{Obj("requestId", "req-unkept-1", "preparedAtMs", Num(now), "text", "Can you confirm the cap?",
				"keepReply", "notKept", "passthrough", Obj("state", "no_answer", "folded", false))}, nil)
		}
	}
	return app
}

func keepCase(t *testing.T, scene string, look Look) *boardApp {
	document := timelineIncident()
	var kept []string
	if scene == "kept-reply-keep-picker" {
		document, kept = jumpDocument(4), []string{"ask-1"}
	}
	app := timelineSetup(t, look, document, false)
	// The recorded clock text is the same on every host.
	zone, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	app.localZone = zone
	app.kept.supported, app.kept.addSupport = ptr(true), ptr(true)
	member := sceneMember
	app.kept.clearForSwitch(&member)
	var items []keptSummary
	for _, key := range kept {
		items = append(items, keptSummary{key: key, member: member, source: keptFromRequest, atMS: oracleNow - 120_000, excerpt: "Answer 1: the checks passed."})
	}
	app.kept.publish(member, items)
	drawTimeline(app)
	switch scene {
	case "kept-reply-keep-hover":
		app.kept.hover = ptr("rsp_A")
	case "kept-reply-keep-picker":
		app.key(tui.KeyEvent{Code: tui.CharKey('K'), Modifiers: tui.KeyModShift, Kind: tui.KeyPress})
		if app.kept.picker == nil {
			t.Fatalf("K opens the picker: %+v", app.notice)
		}
	case "kept-reply-keep-done":
		app.finishedKeptAdd(member, &keptSummary{key: "person", member: member, source: keptFromPassthrough, atMS: oracleNow - 1000, excerpt: timelineA}, nil)
	default:
		app.finishedKeptAdd(member, nil, newError("KEEP_REPLY_LIMIT", "The person already keeps 64 replies."))
	}
	return app
}
