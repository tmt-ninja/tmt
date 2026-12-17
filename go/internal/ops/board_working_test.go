package ops

import (
	"strings"
	"testing"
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
