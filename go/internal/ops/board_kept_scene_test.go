package ops

import (
	"os"
	"strings"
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
		if app.kept.collapsed || !app.kept.focused || app.conversation.sessions[*app.conversation.active].keptAnchor == nil {
			t.Fatal("the jump must find its reply and leave the list focused")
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
		app.finishedKeptAdd(member, "person", &keptSummary{key: "person", member: member, source: keptFromPassthrough, atMS: oracleNow - 1000, excerpt: timelineA}, nil)
	default:
		app.finishedKeptAdd(member, "person", nil, newError("KEEP_REPLY_LIMIT", "The person already keeps 64 replies."))
	}
	return app
}

func TestKeepDraftByKey(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.kept.supported = ptr(true)
	a.focusComposer()
	a.input.text = tui.NewEditor("Keep the answer")
	a.key(tui.KeyEvent{Code: tui.CharKey('k'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
	b := &BoardSession{app: a}
	if frame := b.Draw(160, 50); !a.input.keepReply || !bufferContains(frame, "^K") || !bufferContains(frame, "⚑") {
		t.Fatalf("missing draft flag, keep=%v", a.input.keepReply)
	}
	pressKey(a, tui.KeyEnter, 0)
	if len(a.composer.pending) != 1 || a.input.keepReply {
		t.Fatal("keep should travel only with this send")
	}
	for _, pending := range a.composer.pending {
		if !pending.draft.keepReply {
			t.Fatal("lost keep intent")
		}
	}
}

const keepSceneRequest = "req_12345678-1111-4111-8111-111111111111"

func keepInteractionScene(t *testing.T, look Look) *boardApp {
	t.Helper()
	const req = keepSceneRequest
	doc := jumpDocument(0)
	doc.Set("entries", []any{
		incidentInput("req_12345678-1111-4111-8111-222222222222", timelineViewer, "Ben", "Other message"),
		incidentInput(req, timelineViewer, "Ben", "Keep this question"),
		timelineFinalEntry("turn", "rsp_8", timelineViewer, req, 7),
	})
	doc.Set("responses", []any{timelineResponse("rsp_8", "Keep this answer", oracleNow-1000)})
	a := timelineSetup(t, look, doc, false)
	a.kept.supported, a.kept.addSupport = ptr(true), ptr(true)
	a.kept.clearForSwitch(ptr(sceneMember))
	return a
}

func TestKeepSelectedMessageAndAnswer(t *testing.T) {
	const req = keepSceneRequest
	const sent = "msg_" + req
	a := keepInteractionScene(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	draw := func() *tui.Buffer { return b.Draw(160, 50) }
	click := func(text string, button tui.MouseButton) {
		t.Helper()
		lines, _ := encodeFrame(draw())
		area := a.conversation.surface.area
		for y := area.Y; y < area.Bottom(); y++ {
			if strings.Contains(lines[y], text) {
				e := tui.MouseEvent{Kind: tui.MouseDown, Button: button, Column: area.X + 4, Row: y}
				a.mouse(e)
				e.Kind = tui.MouseUp
				a.mouse(e)
				return
			}
		}
		t.Fatalf("no transcript line for %s", text)
	}
	run := func(op, key string, response *Object) {
		t.Helper()
		if len(a.jobs) != 1 {
			t.Fatalf("expected one %s job, got %d, selection %q, notice %+v", op, len(a.jobs), a.selectedKeepKey(), a.notice)
		}
		job := a.jobs[0]
		a.jobs = nil
		core, path := recordingTMT(t, Encode(response))
		b.Apply(job.Run(core))
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), op) || !strings.Contains(string(data), `"key":"`+key+`"`) {
			t.Fatalf("wrong operation %s %v", data, err)
		}
	}
	item := func(key, source, text string, at uint64) *Object {
		return Obj("key", key, "memberId", sceneMember, "source", source, "excerpt", text, "atMs", Num(at))
	}
	a.jobs = nil
	click("Keep this question", tui.MouseLeft)
	if key := a.selectedKeepKey(); key != sent {
		t.Fatalf("selected %q", key)
	}
	a.key(tui.KeyEvent{Code: tui.CharKey('k'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
	question := item(sent, "sent", "Keep this question", oracleNow-2000)
	run("keptReplies.add", sent, question)
	if frame := draw(); !bufferContains(frame, "You ·") || !a.kept.holds(sent) {
		t.Fatalf("sent pin missing %+v", a.notice)
	}
	click("Keep this answer", tui.MouseRight)
	if a.menu == nil {
		t.Fatal("right click did not open Actions")
	}
	for a.menu.entries[a.menu.selected].label != "Keep message" {
		if a.menu.selected == len(a.menu.entries)-1 {
			t.Fatal("missing Keep message")
		}
		pressKey(a, tui.KeyDown, 0)
	}
	if !bufferContains(draw(), "Keep message") {
		t.Fatal("invisible Keep action")
	}
	pressKey(a, tui.KeyEnter, 0)
	answer := item(req, "passthrough", "Keep this answer", oracleNow-1000)
	run("keptReplies.add", "rsp_8", answer)
	if frame := draw(); !bufferContains(frame, "tmt-infra-lead ·") || !a.kept.holds(req) {
		t.Fatalf("answer pin missing %+v", a.notice)
	}
	if a.selectedKeepKey() != req {
		t.Fatalf("canonical answer selection lost: %q", a.selectedKeepKey())
	}
	r := a.activeRendered(*a.conversation.active)
	for _, key := range []string{sent, req} {
		span, ok := r.originals[key]
		if !ok || !strings.Contains(displayedLine(r, span[0]), "⚑") {
			t.Fatalf("missing marker %s %+v", key, span)
		}
	}
	if r.originals[sent][1] > r.originals[req][0] {
		t.Fatal("sent and answer spans overlap")
	}
	pressKey(a, tui.KeyUp, 0)
	pressKey(a, tui.KeyEnter, 0)
	draw()
	session := a.conversation.sessions[*a.conversation.active]
	if a.kept.collapsed || !a.kept.focused || session.keptAnchor == nil || session.keptAnchor.key != req {
		t.Fatalf("jump missed answer %+v", session.keptAnchor)
	}
	pressKey(a, tui.KeyEnter, 0)
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyEnter, 0)
	draw()
	if session.keptAnchor == nil || session.keptAnchor.key != sent {
		t.Fatalf("jump missed prompt %+v", session.keptAnchor)
	}
	pressKey(a, tui.KeyEnter, 0)
	a.key(plainKey(tui.CharKey('x')))
	run("keptReplies.remove", sent, Obj("key", sent, "removed", true))
	if frame := draw(); bufferContains(frame, "You ·") || !a.kept.holds(req) {
		t.Fatal("x removed wrong side")
	}
	click("Keep this answer", tui.MouseLeft)
	if !bufferContains(draw(), "Unkeep message") {
		t.Fatal("missing unkeep hint")
	}
	a.key(tui.KeyEvent{Code: tui.CharKey('k'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
	run("keptReplies.remove", req, Obj("key", req, "removed", true))
	if frame := draw(); len(a.kept.items) != 0 || bufferContains(frame, "⚑ Kept") {
		t.Fatal("answer still pinned")
	}
}

func TestKeptListOnFreshBoardReachesLastRow(t *testing.T) {
	a := timelineSetup(t, boardLooks()[0].look, timelineIncident(), false)
	owner := a.conversationFinals()
	plan := conversationPlan{key: *owner}
	var items []any
	for i := range 64 {
		items = append(items, Obj("key", "msg_req_"+itoa(i), "memberId", sceneMember, "source", "sent", "atMs", Num(oracleNow-uint64(i)*1000), "excerpt", "saved prompt "+itoa(i)))
	}
	core, path := recordingTMT(t, Encode(Obj("items", items)))
	var projection conversationProjection
	plan.readKept(core, func(op string, in *Object) any {
		if op != "capabilities" {
			t.Fatal(op)
		}
		return Obj("operations", []any{"keptReplies.list", "keptReplies.show", "keptReplies.remove", "keptReplies.add"})
	}, &projection)
	a.applyConversation(plan, projection)
	if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), `"limit":64`) {
		t.Fatalf("list request %s %v", raw, err)
	}
	b := &BoardSession{app: a}
	if frame := b.Draw(160, 50); !bufferContains(frame, "saved prompt 0") || !bufferContains(frame, "You ·") {
		t.Fatal("fresh board did not show the person's kept messages")
	}
	pressKey(a, tui.KeyHome, 0)
	pressKey(a, tui.KeyUp, 0)
	for range 63 {
		pressKey(a, tui.KeyDown, 0)
	}
	if frame := b.Draw(160, 50); !bufferContains(frame, "saved prompt 63") || a.kept.selectedItem() == nil || a.kept.selectedItem().key != "msg_req_63" {
		t.Fatal("last selection off-screen")
	}
}

func TestKeepHoverTracksMessagesAcrossPaints(t *testing.T) {
	a := keepInteractionScene(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	b.Draw(160, 50)
	move := func(key string, offset uint16) {
		t.Helper()
		for _, h := range a.kept.keepHits {
			if h.key == key {
				b.Input(tui.Event{Kind: tui.EventMouse, Mouse: tui.MouseEvent{Kind: tui.MouseMoved, Row: h.rows.Y, Column: h.rows.X + offset%h.rows.Width}})
				return
			}
		}
		t.Fatalf("missing message %s", key)
	}
	const sent = "msg_" + keepSceneRequest
	move(sent, 0)
	first := b.HoverTarget()
	b.DrawHover(160, 50)
	for i := range 100 {
		move(sent, uint16(i))
		if first.Message != sent || b.HoverTarget() != first {
			t.Fatalf("changed target within sent message on move %d", i)
		}
	}
	move("rsp_8", 0)
	if b.HoverTarget().Message != "rsp_8" {
		t.Fatal("failed to highlight reply")
	}
	b.DrawHover(160, 50)
	if len(a.jobs) != 0 {
		t.Fatalf("hover queued %d jobs", len(a.jobs))
	}
}

func TestKeepHoverAndMarker(t *testing.T) {
	for _, theme := range boardLooks() {
		for _, tc := range []struct{ key, source, text string }{
			{"msg_req_12345678-1111-4111-8111-222222222222", "sent", "Other message"},
			{"msg_" + keepSceneRequest, "sent", "Keep this question"},
			{"rsp_8", "terminal", "Keep this answer"},
		} {
			t.Run(theme.name+"/"+tc.key, func(t *testing.T) {
				a := keepInteractionScene(t, theme.look)
				b := &BoardSession{app: a}
				draw := func() *tui.Buffer { return b.Draw(160, 50) }
				hit := func() keepHit {
					t.Helper()
					for _, h := range a.kept.keepHits {
						if h.key == tc.key {
							return h
						}
					}
					t.Fatalf("missing target %s", tc.key)
					return keepHit{}
				}
				move := func(x, y uint16) {
					b.Input(tui.MouseInputEvent(tui.MouseEvent{Kind: tui.MouseMoved, Column: x, Row: y}))
				}
				click := func(x, y uint16) {
					for _, kind := range []tui.MouseEventKind{tui.MouseDown, tui.MouseUp} {
						b.Input(tui.MouseInputEvent(tui.MouseEvent{Kind: kind, Button: tui.MouseLeft, Column: x, Row: y}))
					}
				}
				apply := func(op string, answer *Object) {
					t.Helper()
					if len(a.jobs) != 1 {
						t.Fatalf("%s queued %d jobs", op, len(a.jobs))
					}
					core, path := recordingTMT(t, Encode(answer))
					b.Apply(a.jobs[0].Run(core))
					a.jobs = nil
					data, err := os.ReadFile(path)
					if err != nil || !strings.Contains(string(data), op) || !strings.Contains(string(data), `"key":"`+tc.key+`"`) {
						t.Fatalf("unexpected %s %v", data, err)
					}
				}
				idle := draw()
				rows := hit().rows
				x, y := rows.X+4, rows.Bottom()-1
				if button := hit().button; button == nil || button.Y != y || idle.At(button.X+1, y).Symbol == "⚑" {
					t.Fatal("expected hidden last-line Keep control")
				} else if a.keepClick(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: button.X, Row: button.Y}) {
					t.Fatal("hidden Keep intercepted a transcript click")
				}
				normal := *idle.At(x, y)
				move(x, y)
				hovered := draw()
				button := hit().button
				if button == nil || button.Y != y || hovered.At(button.X+1, y).Symbol != "⚑" || !bufferContains(hovered, tc.text) || *hovered.At(x, y) != normal {
					t.Fatal("expected last-line Keep with message text and style intact")
				}
				move(0, 0)
				if frame := draw(); frame.At(button.X+1, y).Symbol == "⚑" || *frame.At(x, y) != normal {
					t.Fatal("hover stuck after leaving")
				}
				move(x, y)
				draw()
				button = hit().button
				click(button.X, button.Y)
				apply("keptReplies.add", Obj("key", tc.key, "memberId", sceneMember, "source", tc.source, "excerpt", tc.text, "atMs", Num(oracleNow)))
				move(0, 0)
				pinned := draw()
				h := hit()
				if !h.unkeep || h.button == nil || h.button.Width != 1 || pinned.At(h.button.X, h.button.Y).Symbol != "⚑" {
					t.Fatal("pin must stay visible without hover")
				}
				click(h.button.X, h.button.Y)
				apply("keptReplies.remove", Obj("key", tc.key, "removed", true))
				draw()
				if hit().unkeep || a.kept.holds(tc.key) {
					t.Fatal("clicking the flag did not unkeep")
				}
			})
		}
	}
}

func TestHoverTargetIncludesAgentsToolbar(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	b := &BoardSession{app: a}
	b.Draw(160, 42)
	for _, r := range []tui.Rect{a.chart.controlHits["range"], a.chart.controlHits["each"], a.searchHit} {
		if r.IsEmpty() {
			t.Fatal("missing toolbar control")
		}
		move := func(x uint16) {
			b.Input(tui.MouseInputEvent(tui.MouseEvent{Kind: tui.MouseMoved, Column: x, Row: r.Y}))
		}
		before := b.HoverTarget()
		move(r.X)
		current := b.HoverTarget()
		if current == before || !b.DrawHover(160, 42).At(r.X, r.Y).Modifier.Contains(tui.ModifierUnderlined) {
			t.Fatalf("control %v did not repaint", r)
		}
		move(r.Right() - 1)
		if b.HoverTarget() != current {
			t.Fatalf("moving inside %v requested another frame", r)
		}
	}
}

func TestAgentsKeptNavigationUsesTheVisibleViewport(t *testing.T) {
	for _, width := range []uint16{188, 160, 100, 80, 60} {
		a := timelineSetup(t, studioLook(boardLooks()[0].look), jumpDocument(22), false)
		// The shared setup also supplies a newer legacy exchange. Make
		// the last page item the actual last reply in this conversation.
		a.applySent(sentKey(*a.conversationFinals()), nil, nil)
		a.kept.supported, a.kept.addSupport = ptr(true), ptr(true)
		a.kept.clearForSwitch(ptr(sceneMember))
		a.kept.publish(sceneMember, []keptSummary{
			{member: sceneMember, key: "ask-21", excerpt: "Answer 21"},
			{member: sceneMember, key: "ask-10", excerpt: "Answer 10"},
			{member: sceneMember, key: "ask-0", excerpt: "Answer 0"},
		})
		a.focus = 1
		a.kept.focus()
		draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, width, 42))) }
		draw()
		a.jobs = nil
		s := a.conversation.sessions[*a.conversation.active]
		for i, k := range []string{"ask-21", "ask-10", "ask-0", "ask-21"} {
			if i == 3 {
				pressKey(a, tui.KeyHome, 0)
			} else if i > 0 {
				pressKey(a, tui.KeyDown, 0)
			}
			pressKey(a, tui.KeyEnter, 0)
			draw()
			r := s.rendered
			v := a.scrollFrame.drawn[PaneReplies]
			span, ok := r.originals[k]
			first := a.scrollOffset(PaneReplies)
			if !ok || first > span[0] || span[0] >= first+v.viewport || first > v.limit || s.keptAnchor == nil || s.keptAnchor.key != k || a.kept.collapsed || !a.kept.focused || len(a.jobs) > 0 {
				t.Fatalf("width %d key %s span %v viewport %d+%d jobs %d anchor %+v", width, k, span, first, v.viewport, len(a.jobs), s.keptAnchor)
			}
			if i == 1 && v.viewport >= 9 && first >= span[0] {
				t.Fatal("lost preceding context")
			}
			if i == 0 && first != v.limit {
				t.Fatalf("width %d last message span=%v viewport=%+v first=%d", width, span, v, first)
			}
		}
	}
}

func TestAgentsKeptReaderPaginatesAndCancelsStaleLoads(t *testing.T) {
	a := keptHomeCase(t, "kept-reply-list", studioLook(boardLooks()[0].look))
	draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 38))) }
	draw()
	a.jobs = nil
	a.key(plainKey(tui.CharKey(' ')))
	if len(a.jobs) != 1 {
		t.Fatal("opening should read once")
	}
	late := a.jobs[0]
	a.jobs = nil
	pressKey(a, tui.KeyDown, 0)
	core, _ := recordingTMT(t, Encode(Obj("key", "k2", "memberId", sceneMember, "text", "old", "source", "sent", "atMs", Num(42))))
	a.Apply(late.Run(core))
	if a.kept.expandedKey != nil || a.kept.opening != nil {
		t.Fatal("a late reply took over another item")
	}
	detail := &keptDetail{key: "k1", member: sceneMember, text: strings.Repeat("Long message 中文\n\n", 70) + "Tail"}
	a.finishedKeptShow(sceneMember, detail, "")
	draw()
	p := &a.kept.preview
	if p.limit < 1 || p.area.IsEmpty() {
		t.Fatal("missing page")
	}
	first := &p.lines[0]
	pressKey(a, tui.KeyPageDown, 0)
	draw()
	if p.offset == 0 || first != &p.lines[0] {
		t.Fatal("did not reuse the wrapped text while paging")
	}
	pressKey(a, tui.KeyPageUp, 0)
	if p.offset != 0 {
		t.Fatal("page up did not return to the beginning")
	}
	a.mouse(tui.MouseEvent{Kind: tui.MouseScrollDown, Column: p.area.X, Row: p.area.Y})
	if p.offset == 0 {
		t.Fatal("wheel did not reach the expanded message")
	}
}

func TestAgentsKeptCompactJumpAndShortcut(t *testing.T) {
	a := timelineSetup(t, studioLook(boardLooks()[0].look), jumpDocument(22), false)
	a.applySent(sentKey(*a.conversationFinals()), nil, nil)
	a.kept.supported, a.kept.addSupport = ptr(true), ptr(true)
	a.kept.clearForSwitch(ptr(sceneMember))
	a.kept.publish(sceneMember, []keptSummary{
		{member: sceneMember, key: "ask-21", excerpt: "Latest answer"},
		{member: sceneMember, key: "ask-10", excerpt: "Middle answer"},
	})
	a.focus = 1
	draw := func() string { return screenOf(a, 80, 24) }
	draw()
	a.jobs = nil
	a.kept.fold()
	draw()
	a.key(plainKey(tui.CharKey('B')))
	pressKey(a, tui.KeyDown, 0)
	screen := draw()
	if len(a.kept.hits) == 0 || !strings.Contains(screen, "Middle answer") || !a.kept.focused {
		t.Fatal(screen)
	}
	pressKey(a, tui.KeyEnter, 0)
	screen = draw()
	if !strings.Contains(screen, "Middle answer") || !strings.Contains(screen, "Answer 10:") || len(a.jobs) > 0 {
		t.Fatalf("missing original or unexpected read (%d)\n%s", len(a.jobs), screen)
	}
	if h := a.conversation.jumpHit; h == nil || h.Height != 1 || h.Y != a.conversation.responseArea.Bottom()-1 {
		t.Fatal("jump control covered the transcript")
	}
	pressKey(a, tui.KeyEsc, 0)
	if a.kept.focused || a.kept.collapsed {
		t.Fatal("Esc should leave the list open and return control to the transcript")
	}
	a.key(plainKey(tui.CharKey('B')))
	if !a.kept.focused || a.kept.selectedItem().key != "ask-10" {
		t.Fatal("B lost the previous selection")
	}
	a.key(plainKey(tui.CharKey('B')))
	draw()
	if h := a.kept.badge; h == nil {
		t.Fatal("missing kept badge")
	} else {
		clickAt(a, *h)
	}
	if !a.kept.focused || a.kept.collapsed {
		t.Fatal("kept badge didn't focus the list")
	}
	draw()
	clickAt(a, *a.conversation.jumpHit)
	draw()
	if a.kept.focused || a.conversation.jumpHit != nil || a.scrollOffset(PaneReplies) != a.scrollFrame.drawn[PaneReplies].limit {
		t.Fatal("latest did not return to chat")
	}

}

func TestAgentsJumpSurvivesReflowUntilManualScroll(t *testing.T) {
	a := timelineSetup(t, studioLook(boardLooks()[0].look), jumpDocument(22), false)
	a.applySent(sentKey(*a.conversationFinals()), nil, nil)
	a.kept.supported, a.kept.addSupport = ptr(true), ptr(true)
	a.kept.clearForSwitch(ptr(sceneMember))
	a.kept.publish(sceneMember, []keptSummary{{member: sceneMember, key: "ask-10", excerpt: "Middle"}})
	a.focus = 1
	a.kept.focus()
	screenOf(a, 188, 53)
	pressKey(a, tui.KeyEnter, 0)
	screenOf(a, 188, 53)
	s := a.conversation.sessions[*a.conversation.active]
	if s.keptAnchor == nil {
		t.Fatal("missing jump")
	}
	s.keptAnchor.untilMS = 0
	for _, width := range []uint16{80, 160, 60, 100} {
		frame := screenOf(a, width, 24)
		if !strings.Contains(frame, "Answer 10:") {
			t.Fatalf("lost jump when resized to %d\n%s", width, frame)
		}
	}
	a.workspace.Query = "infra"
	pressKey(a, tui.KeyEsc, 0)
	if a.kept.focused || a.workspace.Query != "infra" {
		t.Fatal("Escape cleared the search instead of leaving the kept list")
	}
	a.scrollPane(PaneReplies, scrollStep{bottom: true})
	if s.keptAnchor != nil || !strings.Contains(screenOf(a, 160, 36), "Answer 21:") {
		t.Fatal("manual navigation should release the reading anchor")
	}
}

func TestAgentsKeptWriteWaitsForConfirmation(t *testing.T) {
	a := keptHomeCase(t, "kept-reply-list", studioLook(boardLooks()[0].look))
	screenOf(a, 160, 38)
	key := a.kept.selectedItem().key
	a.jobs = nil
	for range 3 {
		a.key(plainKey(tui.CharKey('x')))
	}
	if len(a.jobs) != 1 || !a.kept.holds(key) || !strings.Contains(screenOf(a, 160, 38), "Pending") {
		t.Fatal("repeat should still be waiting for one write")
	}
	a.finishedKeptRemove(sceneMember, key, "offline")
	if !a.kept.holds(key) || a.kept.writes[key] {
		t.Fatal("failed removal lost the message or blocked retry")
	}
	a.jobs = nil
	a.key(plainKey(tui.CharKey('x')))
	if len(a.jobs) != 1 {
		t.Fatal("missing retry")
	}
	a.finishedKeptRemove(sceneMember, key, "")
	if a.kept.holds(key) || a.kept.writes[key] {
		t.Fatal("confirmed removal did not settle")
	}
}

func TestAgentsKeptFilterAndReading(t *testing.T) {
	for _, width := range []uint16{60, 80, 100, 160, 188} {
		a := timelineSetup(t, studioLook(boardLooks()[0].look), jumpDocument(25), false)
		a.applySent(sentKey(*a.conversationFinals()), nil, nil)
		a.kept.supported, a.kept.addSupport = ptr(true), ptr(true)
		a.kept.clearForSwitch(ptr(sceneMember))
		items := []keptSummary{
			{member: sceneMember, key: "ask-24", excerpt: "Newest item"},
			{member: sceneMember, key: "ask-12", excerpt: "Xv3 release notes"},
			{member: sceneMember, key: "ask-5", excerpt: "Xv3 patch details"},
		}
		a.kept.publish(sceneMember, items)
		a.focus = 1
		a.kept.focus()
		draw := func() string { return screenOf(a, width, 36) }
		ch := func(c rune) { a.key(plainKey(tui.CharKey(c))) }
		draw()
		a.jobs = nil
		ch('/')
		for _, c := range "xv3" {
			ch(c)
		}
		if a.flow.open || a.conversation.screenMode || a.searching || len(a.kept.visibleItems()) != 2 || len(a.jobs) != 0 {
			t.Fatal("search leaked hotkeys or read history")
		}
		draw()
		pressKey(a, tui.KeyDown, 0)
		pressKey(a, tui.KeyEnter, 0)
		draw()
		session := a.conversation.sessions[*a.conversation.active]
		if session.keptAnchor == nil || session.keptAnchor.key != "ask-5" || !a.kept.focused || len(a.kept.hits) == 0 || len(a.jobs) > 0 {
			t.Fatal("filtered jump missed")
		}
		pressKey(a, tui.KeyEsc, 0)
		if a.kept.filter != nil || a.kept.selectedItem().key != "ask-5" {
			t.Fatal("clearing changed selection")
		}
		for i := 2; i >= 1; i-- {
			if !a.kept.readHit.IsEmpty() {
				clickAt(a, a.kept.readHit)
			} else {
				ch('r')
			}
			if !a.kept.full || len(a.jobs) != 1 {
				t.Fatalf("reader at %d", width)
			}
			a.kept.opening = nil
			a.finishedKeptShow(sceneMember, &keptDetail{key: items[i].key, member: sceneMember, text: strings.Repeat("## Review\n\nThis is a saved sentence.\n", 80)}, "")
			a.jobs = nil
			draw()
			if a.inputBand != nil || a.conversation.responseArea != nil || a.kept.preview.page < 6 {
				t.Fatalf("reader competing with transcript at %d, got page %d", width, a.kept.preview.page)
			}
			pressKey(a, tui.KeyPageDown, 0)
			draw()
			if a.kept.preview.offset <= 0 {
				t.Fatal("page did not move")
			}
			pressKey(a, tui.KeyEsc, 0)
			if i == 2 {
				pressKey(a, tui.KeyUp, 0)
				draw()
			}
		}
		pressKey(a, tui.KeyDown, 0)
		draw()
		ch('r')
		draw()
		if len(a.jobs) != 0 || !a.kept.full || a.kept.reader.key != "ask-5" {
			t.Fatal("reread confirmed copy")
		}
		updated := append([]keptSummary{}, items...)
		updated[2].excerpt = "replacement"
		a.kept.publish(sceneMember, updated)
		if a.kept.reader != nil || a.kept.full || len(a.kept.copies) != 1 {
			t.Fatal("stale reader after changed summary")
		}
		a.kept.publish(sceneMember, items)
		ch('r')
		pressKey(a, tui.KeyEsc, 0)
		ch('/')
		a.paste("missing")
		draw()
		if len(a.kept.hits) != 0 || a.kept.selectedItem() != nil {
			t.Fatal("wrong no-match hit")
		}
		pressKey(a, tui.KeyEsc, 0)
		a.kept.publish(sceneMember, items[:1])
		if len(a.kept.copies) > 0 || a.kept.reader != nil {
			t.Fatal("kept copy survived removal")
		}
	}
}
