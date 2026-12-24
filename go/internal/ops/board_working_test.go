package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func workingAnswer(identity string, reset bool, tool any, items ...any) *Object {
	return Obj("identities", []any{Obj("identityId", identity, "available", true, "token", "t1", "reset", reset,
		"items", items, "dropped", false, "tool", tool)})
}

func workingEntry(id, batch, text string) *Object {
	item := Obj("itemId", id, "text", text, "truncated", false)
	if batch != "" {
		item.Set("inputBatchId", batch)
	}
	return item
}

func TestWorkingReadDecodesAndMerges(t *testing.T) {
	tool := Obj("name", "Bash", "label", "go test ./internal/ops", "startedAtMs", Num(1000))
	first := parseWorkingRead(workingAnswer(sceneMember, true, tool, workingEntry("w1", "batch-g", "I'll check the test first.")))
	if first == nil {
		t.Fatal("valid answer rejected")
	}
	view := &workingView{}
	view.merge(first[sceneMember])
	again := parseWorkingRead(workingAnswer(sceneMember, false, nil,
		workingEntry("w1", "batch-g", "I'll check the test first."), workingEntry("w2", "", "Now the fixture.")))
	view.merge(again[sceneMember])
	if len(view.items) != 2 || view.items[1].batch != nil || view.tool != nil {
		t.Fatalf("merge kept %+v", view)
	}
	view.merge(parseWorkingRead(workingAnswer(sceneMember, true, nil, workingEntry("w3", "", "Fresh.")))[sceneMember])
	if len(view.items) != 1 || view.items[0].id != "w3" {
		t.Fatalf("reset kept %+v", view.items)
	}
	for _, bad := range []*Object{
		workingAnswer("not-a-uuid", true, nil),
		workingAnswer(sceneMember, true, Obj("name", "", "startedAtMs", Num(1))),
		workingAnswer(sceneMember, true, Obj("name", "Bash", "label", strings.Repeat("x", 49), "startedAtMs", Num(1))),
		Obj("identities", []any{Obj("identityId", sceneMember, "available", false)}),
	} {
		if parseWorkingRead(bad) != nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestWorkingStatusText(t *testing.T) {
	tool := &workingTool{name: "Bash", label: "go test ./internal/ops", startedAtMS: 1_000}
	if got := workingStatusText(tool, nil, 13_000, false, 80); got != "⠹ Bash · go test ./internal/ops · 12s" {
		t.Fatalf("tool line %q", got)
	}
	turn := uint64(0)
	if got := workingStatusText(nil, &turn, 95_000, false, 80); got != "⠹ working · 1m35s" {
		t.Fatalf("between tools %q", got)
	}
	if workingStatusText(nil, nil, 1, false, 80) != "" {
		t.Fatal("idle turn shows a line")
	}
	if got := workingStatusText(tool, nil, 13_000, false, 16); len([]rune(got)) > 16 || !strings.HasSuffix(got, "…") {
		t.Fatalf("narrow line %q", got)
	}
}

// Working rows paint dim before their batch's final and stay after it; an
// unmatched row paints after the committed stream.
func TestWorkingRowsPaintBeforeTheirFinal(t *testing.T) {
	a := timelineSetup(t, boardLooks()[0].look, jumpDocument(1), false)
	s := a.conversation.sessions[*a.conversation.active]
	s.paneOutput = paneObservation{kind: observationObserved, page: timelineObservation(transcriptPage(t, 0, 1))}
	s.working = &workingView{available: true, items: []workingItem{
		{id: "w1", batch: ptr("batch-g"), text: "Checking the failing test first."},
		{id: "w2", text: "Unmatched note."},
	}}
	s.stale = true
	a.selected.managed = true
	if plan := a.conversationRead(); plan != nil {
		a.applyConversation(*plan, testProjection(plan, ""))
	}
	b := &BoardSession{app: a}
	rows := frameText(b.Draw(160, 50))
	find := func(text string) int {
		for index, row := range rows {
			if strings.Contains(row, text) {
				return index
			}
		}
		t.Fatalf("%q not painted:\n%s", text, strings.Join(rows, "\n"))
		return -1
	}
	note, answer, unmatched := find("Checking the failing test first."), find("Answer ask-00000"), find("Unmatched note.")
	if !(note < answer && answer < unmatched) {
		t.Fatalf("order note=%d answer=%d unmatched=%d", note, answer, unmatched)
	}
}

func workingScene(t *testing.T, tool *workingTool) (*boardApp, *BoardSession) {
	t.Helper()
	return workingSceneTurns(t, tool, 1)
}

func workingSceneTurns(t *testing.T, tool *workingTool, turns int) (*boardApp, *BoardSession) {
	t.Helper()
	return workingSceneLook(t, boardLooks()[0].look, tool, turns)
}

// workingCase is the HOME oracle's working scenes: a tool running for 12s,
// and the turn 1m35s in between tools.
func workingCase(t *testing.T, scene string, look Look) *boardApp {
	t.Helper()
	now := nowMS()
	var tool *workingTool
	if scene == "working-tool" {
		tool = &workingTool{name: "Bash", label: "go test ./internal/ops", startedAtMS: now - 12_400}
	}
	a, _ := workingSceneLook(t, look, tool, 1)
	if scene == "working-between" {
		since := now - 95_000
		a.snapshot().Roster.Members[sceneMember].Activity = ObservedActivity{Phase: PhaseWorking, SinceMS: &since}
	}
	return a
}

func workingSceneLook(t *testing.T, look Look, tool *workingTool, turns int) (*boardApp, *BoardSession) {
	t.Helper()
	a := timelineSetup(t, look, jumpDocument(1), false)
	s := a.conversation.sessions[*a.conversation.active]
	s.paneOutput = paneObservation{kind: observationObserved, page: timelineObservation(transcriptPage(t, 0, turns))}
	view := &workingView{available: true, token: "1.1", tool: tool,
		items: []workingItem{{id: "w1", batch: ptr("batch-g"), text: "Checking the failing test first."}}}
	a.working.views = map[string]*workingView{sceneMember: view}
	a.workingChanged(sceneMember, view, true)
	a.selected.managed = true
	if plan := a.conversationRead(); plan != nil {
		a.applyConversation(*plan, testProjection(plan, ""))
	}
	return a, &BoardSession{app: a}
}

// The bottom line names the running tool with its label and elapsed time.
func TestWorkingStatusLineShowsTheRunningTool(t *testing.T) {
	now := nowMS()
	_, b := workingScene(t, &workingTool{name: "Bash", label: "go test ./internal/ops", startedAtMS: now - 12_400})
	rows := frameText(b.Draw(160, 50))
	found := false
	for _, row := range rows {
		if strings.Contains(row, "Bash · go test ./internal/ops · 12s") || strings.Contains(row, "Bash · go test ./internal/ops · 13s") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no status line:\n%s", strings.Join(rows, "\n"))
	}
}

// Between tools a working agent's line shows the turn; an idle agent's none.
func TestWorkingStatusLineBetweenTools(t *testing.T) {
	a, b := workingScene(t, nil)
	member := a.snapshot().Roster.Members[sceneMember]
	since := nowMS() - 95_000
	member.Activity = ObservedActivity{Phase: PhaseWorking, SinceMS: &since}
	text := strings.Join(frameText(b.Draw(160, 50)), "\n")
	if !strings.Contains(text, "working · 1m3") {
		t.Fatalf("no between-tools line:\n%s", text)
	}
	member.Activity = ObservedActivity{Phase: PhaseIdle}
	a.conversation.sessions[*a.conversation.active].stale = true
	if text := strings.Join(frameText(b.Draw(160, 50)), "\n"); strings.Contains(text, "working · ") {
		t.Fatalf("an idle agent shows a status line:\n%s", text)
	}
}

func TestWorkingReadPaintsOnlyWithUpdates(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		paint, stop  bool
	}{
		{"malformed", `printf '{"name":"Owner"}'`, false, false},
		{"empty", `printf '{"identities":[]}'`, false, false},
		{"unsupported", `printf '{"error":{"code":"WORKING_SESSION_ONLY","message":"session required"}}'; exit 1`, false, true},
		{"update", `printf '%s' '` + Encode(workingAnswer(sceneMember, true, nil, workingEntry("new", "", "New item."))) + `'`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, board := workingScene(t, nil)
			job, ok := a.workingReadJob(time.Now())
			if !ok {
				t.Fatal("no working read")
			}
			event := job.RunRemembered(fakeTMT(t, tc.script), NewReadMemo(), nil)
			if painted := board.Apply(event); painted != tc.paint {
				t.Errorf("painted = %t, want %t", painted, tc.paint)
			}
			if a.working.reading || a.working.next.IsZero() || a.working.unsupported != tc.stop {
				t.Fatalf("working read did not finish correctly: %+v", a.working)
			}
			want := "w1"
			if tc.paint {
				want = "new"
			}
			if items := a.working.views[sceneMember].items; len(items) != 1 || items[0].id != want {
				t.Fatalf("held items = %+v, want %s", items, want)
			}
		})
	}
}

func TestWorkingReadJobPacesAndStops(t *testing.T) {
	a, _ := workingScene(t, nil)
	now := time.Now()
	job, ok := a.workingReadJob(now)
	if !ok || job.result == nil {
		t.Fatal("no read for the open conversation")
	}
	if _, again := a.workingReadJob(now); again {
		t.Fatal("a second read while one is out")
	}
	a.working.reading, a.working.next = false, now.Add(workingReadEvery)
	if _, early := a.workingReadJob(now); early {
		t.Fatal("read before its pace")
	}
	a.working.unsupported = true
	if _, ok := a.workingReadJob(now.Add(time.Hour)); ok {
		t.Fatal("read after Core refused working.read")
	}
}

func TestAgentsRowNamesTheRunningTool(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	room := sceneRoom
	row := OpsTreeRow{Target: memberTarget(&room, sceneMember)}
	text := func() string {
		primary, _, _ := a.activityProjection(&row, activityLabel{state: "working", age: ptr("12s")}, 60)
		out := ""
		for _, span := range primary {
			out += span.Content
		}
		return out
	}
	if strings.Contains(text(), "Bash") {
		t.Fatal("tool shown without working state")
	}
	a.working.views = map[string]*workingView{sceneMember: {available: true, tool: &workingTool{name: "Bash"}}}
	if got := text(); !strings.Contains(got, "working 12s · Bash") {
		t.Fatalf("row %q", got)
	}
	primary, _, _ := a.activityProjection(&row, activityLabel{state: "working"}, 60)
	if got := primary[len(primary)-1].Content; !strings.Contains(got, "working · Bash") {
		t.Fatalf("row without age %q", got)
	}
}

// The status line is pinned to the row between the transcript and
// the composer band, on a long transcript too, and stays while scrolled back.
func TestWorkingStatusLineIsPinnedAboveTheComposer(t *testing.T) {
	a, b := workingSceneTurns(t, &workingTool{name: "Bash", startedAtMS: nowMS()}, 25)
	a.focusComposer()
	statusRow := func() int {
		for index, row := range frameText(b.Draw(160, 40)) {
			if strings.Contains(row, " Bash · ") {
				return index
			}
		}
		return -1
	}
	status := statusRow()
	if status < 0 || a.inputBand == nil || int(a.inputBand.Y) != status+1 {
		t.Fatalf("status row %d, composer band %+v", status, a.inputBand)
	}
	a.scrollPane(PaneReplies, scrollStep{pages: -1})
	if scrolled := statusRow(); scrolled != status {
		t.Fatalf("scrolling moved the status line from %d to %d", status, scrolled)
	}
}

func TestWorkingUpdatesStayReadableAndLive(t *testing.T) {
	for _, w := range []uint16{60, 80, 120, 188} {
		a, b := workingSceneTurns(t, &workingTool{name: "Bash", label: "go test ./internal/ops", startedAtMS: nowMS() - 12000}, 1)
		s := a.conversation.sessions[*a.conversation.active]
		s.working.items = []workingItem{
			{id: "1", text: "First note."}, {id: "2", text: "Second note."}, {id: "3", text: "Third note."},
			{id: "4", text: "Fourth note."}, {id: "5", text: "Most recent."},
		}
		s.stale = true
		show := func() string { return strings.Join(frameText(b.Draw(w, 36)), "\n") }
		compact := show()
		if strings.Contains(compact, "First note.") || !strings.Contains(compact, "Most recent.") || !strings.Contains(compact, "latest 4 of 5") {
			t.Fatalf("compact at %d\n%s", w, compact)
		}
		if len(a.conversation.progressHit) == 0 {
			t.Fatal("missing click target")
		}
		clickAt(a, a.conversation.progressHit[0])
		if full := show(); !s.allUpdates || !strings.Contains(full, "First note.") || strings.Count(full, "Most recent.") != 1 {
			t.Fatalf("all at %d\n%s", w, full)
		}
		a.key(plainKey(tui.CharKey('U')))
		if s.allUpdates {
			t.Fatal("U did not fold")
		}
		a.focusComposer()
		show()
		a.key(plainKey(tui.CharKey('U')))
		if s.allUpdates || a.input == nil {
			t.Fatal("draft intercepted")
		}
		show()
		spin := a.pulse.spinner
		if spin.glyph == "" || b.AnimationDelay() <= 0 || b.AnimationDelay() > spinnerTick {
			t.Fatalf("no spinner scheduling while typing at %d", w)
		}
		start := a.nowMS
		for i := 0; i < 12; i++ {
			now := start + 80*uint64(i)
			frame := b.Animate(now)
			if frame == nil || frame.At(spin.at.X, spin.at.Y).Symbol != feedbackGlyph(now, true) {
				t.Fatalf("missed spinner phase %d", i)
			}
			if s.stale || len(tui.Diff(a.pulse.base, frame)) > 1 {
				t.Fatal("spinner repainted transcript")
			}
		}
		a.snapshot().Preferences.MotionOff = true
		show()
		if a.pulse.spinner.glyph != "" || b.AnimationDelay() != 0 {
			t.Fatal("reduced motion animates")
		}
	}
}

func TestSpinnerUpdateMatchesReplayAndRespectsOwnership(t *testing.T) {
	a, b := workingSceneTurns(t, &workingTool{name: "Bash", label: "go test", startedAtMS: nowMS() - 12000}, 1)
	a.focusComposer()
	prev := b.Draw(160, 40)
	spin := a.pulse.spinner
	if spin.glyph == "" {
		t.Fatal("no spinner in the focused conversation")
	}
	now := a.nowMS + uint64(spinnerTick.Milliseconds())
	if _, ok := b.SpinnerUpdate(a.pulse.base, now); ok {
		t.Fatal("accepted an unpublished frame")
	}
	paint := a.pulse.base.At(spin.at.X, spin.at.Y)
	paint.Symbol = "X"
	if _, ok := b.SpinnerUpdate(prev, now); ok {
		t.Fatal("painted through an overlay")
	}
	paint.Symbol = spin.glyph
	u, ok := b.SpinnerUpdate(prev, now)
	if !ok || u.X != spin.at.X || u.Y != spin.at.Y {
		t.Fatalf("missing spinner update at %v", spin.at)
	}
	next := b.Animate(now)
	if changes := tui.Diff(prev, next); len(changes) != 1 || changes[0] != u {
		t.Fatalf("single-cell update disagrees with replay: %v", changes)
	}
	if _, ok := b.SpinnerUpdate(prev, now+80); ok {
		t.Fatal("updated an obsolete frame")
	}
	a.input = nil
	a.snapshot().Preferences.LiveBoardOff = false
	if !a.motionEnabled() {
		t.Fatal("setup must allow the rail to animate")
	}
	a.pulse.rail = pulseRail{start: now, duration: 60, area: tui.NewRect(0, 0, 5, 1)}
	if _, ok := b.SpinnerUpdate(next, now+80); ok {
		t.Fatal("skipped the final rail repaint")
	}
}

func TestWorkingWindowUpdatesAfterCap(t *testing.T) {
	v := workingView{available: true}
	for i := 0; i < workingMaxItems; i++ {
		v.items = append(v.items, workingItem{id: itoa(i)})
	}
	u := workingUpdate{view: workingView{available: true, items: []workingItem{{id: "next", text: "latest"}}}}
	if !v.merge(u) || len(v.items) != workingMaxItems || v.items[0].id != "1" || v.items[len(v.items)-1].text != "latest" || !v.dropped {
		t.Fatal("rolling update did not invalidate the transcript")
	}
	if v.merge(u) {
		t.Fatal("repeated note forced another paint")
	}
}

func TestWorkingUpdatesOnShortScreen(t *testing.T) {
	a, b := workingSceneTurns(t, &workingTool{name: "Read", startedAtMS: nowMS()}, 2)
	s := a.conversation.sessions[*a.conversation.active]
	for i := range 24 {
		s.working.items = append(s.working.items, workingItem{id: "note-" + itoa(i), text: "Update number " + itoa(i) + "."})
	}
	s.stale = true
	show := func() string { return strings.Join(frameText(b.Draw(80, 24)), "\n") }
	if !strings.Contains(show(), "Update number 23.") || !s.follow {
		t.Fatal("tail lost")
	}
	a.key(plainKey(tui.CharKey('U')))
	if text := show(); !strings.Contains(text, "Update number 0.") || s.follow {
		t.Fatalf("opening did not reveal earlier updates\n%s", text)
	}
	a.key(plainKey(tui.CharKey('U')))
	if !strings.Contains(show(), "Update number 23.") || !s.follow {
		t.Fatal("did not resume tail")
	}
}

// Neither grouping consecutive inputs by sender nor acknowledging a send
// may move it above an update the reader had already seen.
func TestWorkingInterleavesObservedInputs(t *testing.T) {
	for _, mode := range []string{"other-client", "local", "delayed-ack"} {
		t.Run(mode, func(t *testing.T) {
			doc := jumpDocument(0)
			entries := []any{incidentInput("person", timelineViewer, "Ben", "first question")}
			doc.Set("entries", entries)
			a := timelineSetup(t, boardLooks()[0].look, doc, false)
			a.selected.managed = true
			b := &BoardSession{app: a}
			view := &workingView{available: true, items: []workingItem{{id: "p1", text: "reading evidence", batch: ptr("batch-g")}}}
			a.workingChanged(sceneMember, view, true)
			if plan := a.conversationRead(); plan != nil {
				a.applyConversation(*plan, testProjection(plan, ""))
			}
			assertOrder := func(width int, want ...string) {
				t.Helper()
				screen := strings.Join(frameText(b.Draw(uint16(width), 48)), "\n")
				pos := -1
				for _, word := range want {
					idx := strings.Index(screen, word)
					if idx <= pos || strings.Count(screen, word) != 1 {
						t.Fatalf("want %v once in order at %d:\n%s", want, width, screen)
					}
					pos = idx
				}
			}
			assertOrder(160, "first question", "reading evidence")
			var ticket sendTicket
			ack := func() {
				a.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: delivered("later")}, what: "Message", to: "tmt-infra-lead"})
			}
			if mode != "other-client" {
				ticket = beginSend(t, a, "great news", nowMS())
				assertOrder(160, "first question", "reading evidence", "great news")
				if mode == "local" {
					ack()
				}
			}
			entries = append(entries, incidentInput("later", timelineViewer, "Ben", "great news"))
			doc.Set("entries", entries)
			applyTimeline(t, a, doc)
			view.items = append(view.items, workingItem{id: "p2", text: "checking results", batch: ptr("batch-g")})
			a.workingChanged(sceneMember, view, true)
			assertOrder(160, "first question", "reading evidence", "great news", "checking results")
			if mode == "delayed-ack" {
				ack()
			}
			assertOrder(100, "first question", "reading evidence", "great news", "checking results")
			doc.Set("entries", append(entries, timelineFinalEntry("done", "rsp_new", timelineViewer, "later", 1)))
			doc.Set("responses", []any{timelineResponse("rsp_new", "delivered answer", nowMS())})
			applyTimeline(t, a, doc)
			assertOrder(160, "first question", "reading evidence", "great news", "checking results", "delivered answer")
		})
	}
}

func TestWorkingBoundariesRespectResetsAndUnrelatedPages(t *testing.T) {
	a, b := workingScene(t, nil)
	s := a.conversation.sessions[*a.conversation.active]
	v := s.working
	v.items = []workingItem{{id: "step", text: "starting"}}
	s.stale = true
	b.Draw(160, 48)
	doc := jumpDocument(0)
	doc.Set("entries", []any{incidentInput("unrelated", timelineViewer, "Ben", "other")})
	applyTimeline(t, a, doc)
	if len(s.beforeInput) > 0 {
		t.Fatal("a page with no overlap invented an order")
	}
	s.splitUpdates(workingBoundary{sequence: 3}, nil)
	if s.beforeInput["step"].sequence != 3 {
		t.Fatal("missing boundary")
	}
	s.resolveUpdateSplit(&outgoingEntry{ticket: sendTicket{sequence: 3}, outcome: &sendOutcome{}})
	if len(s.beforeInput) > 0 {
		t.Fatal("failed send retained a split")
	}
	s.splitUpdates(workingBoundary{sequence: 5}, nil)
	v.items = nil
	a.workingChanged(sceneMember, v, true)
	if len(s.beforeInput) > 0 {
		t.Fatal("evicted update retained a split")
	}
}
