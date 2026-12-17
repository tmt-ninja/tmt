package ops

import (
	"strings"
	"testing"
	"time"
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

func TestWorkingReadJobPacesAndStops(t *testing.T) {
	a, _ := workingScene(t, nil)
	now := time.Now()
	job, ok := a.workingReadJob(now)
	if !ok || job.work == nil {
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

// The status line is pinned to the transcript area's last row, right above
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
	if status < 0 || a.inputBand == nil || int(a.inputBand.Y) != status+2 {
		t.Fatalf("status row %d, composer band %+v", status, a.inputBand)
	}
	a.scrollPane(PaneReplies, scrollStep{pages: -1})
	if scrolled := statusRow(); scrolled != status {
		t.Fatalf("scrolling moved the status line from %d to %d", status, scrolled)
	}
}
