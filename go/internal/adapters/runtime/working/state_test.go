package working

import (
	"strings"
	"testing"
)

func TestStateFoldsEvents(t *testing.T) {
	var s State
	s.Apply(&Appended{Reset: true, Next: Cursor{Offset: 10}}, []Event{
		{Kind: TurnStart},
		{Kind: Preamble, ID: "a", Text: "  Checking the test first.\n"},
		{Kind: ToolStart, ID: "c1", Tool: Tool{Name: "Bash", Label: "go test"}, AtMs: 5},
	})
	if len(s.Items) != 1 || s.Items[0].Text != "Checking the test first." || s.Items[0].Turn != 1 {
		t.Fatalf("items %+v", s.Items)
	}
	if s.Tool == nil || s.Tool.Name != "Bash" || s.Tool.StartedAtMs != 5 {
		t.Fatalf("tool %+v", s.Tool)
	}
	generation := s.Generation
	s.Apply(&Appended{Next: Cursor{Offset: 20}}, []Event{
		{Kind: Preamble, ID: "a", Text: "Checking the test first."},
		{Kind: ToolEnd, ID: "other"},
	})
	if len(s.Items) != 1 || s.Tool == nil || s.Generation != generation {
		t.Fatalf("repeat or foreign end changed state: %+v %+v", s.Items, s.Tool)
	}
	s.Apply(&Appended{Next: Cursor{Offset: 30}}, []Event{{Kind: ToolEnd, ID: "c1"}, {Kind: TurnEnd}})
	if s.Tool != nil || len(s.Since(0)) != 1 || len(s.Since(1)) != 0 {
		t.Fatalf("after end %+v", s)
	}
	s.Apply(&Appended{Reset: true}, nil)
	if len(s.Items) != 0 || s.Generation == generation {
		t.Fatal("reset keeps state")
	}
}

func TestStateBounds(t *testing.T) {
	var s State
	var events []Event
	for i := range 100 {
		events = append(events, Event{Kind: Preamble, ID: string(rune('A'+i%26)) + strings.Repeat("x", i), Text: strings.Repeat("é", 1500)})
	}
	s.Apply(&Appended{Reset: true}, events)
	if len(s.Items) > MaxItems || s.itemBytes() > MaxItemBytes || !s.Dropped {
		t.Fatalf("held %d items, %d bytes, dropped %v", len(s.Items), s.itemBytes(), s.Dropped)
	}
	for _, item := range s.Items {
		if len(item.Text) > MaxItemText || !item.Truncated {
			t.Fatalf("item %d bytes truncated=%v", len(item.Text), item.Truncated)
		}
	}
	s.Apply(&Appended{}, []Event{{Kind: ToolStart, Tool: Tool{Name: strings.Repeat("n", MaxToolName+1)}}})
	if s.Tool != nil {
		t.Fatal("an over-long tool name is shown")
	}
}

func TestTextBecomesPreambleOnlyBeforeATool(t *testing.T) {
	var s State
	s.Apply(&Appended{Reset: true}, []Event{{Kind: TurnStart}, {Kind: Text, ID: "t1", Text: "Looking first."}})
	if len(s.Items) != 0 {
		t.Fatal("text without a following tool is not yet preamble")
	}
	s.Apply(&Appended{}, []Event{{Kind: ToolStart, ID: "c", Tool: Tool{Name: "Read"}}, {Kind: ToolEnd, ID: "c"}, {Kind: Text, ID: "t2", Text: "Final answer."}, {Kind: TurnStart}})
	if len(s.Items) != 1 || s.Items[0].ID != "t1" {
		t.Fatalf("items %+v", s.Items)
	}
}

func TestStepsCountTheToolsOfOneTurn(t *testing.T) {
	var state State
	state.Apply(&Appended{Reset: true}, []Event{{Kind: TurnStart}, {Kind: ToolStart, ID: "a", Tool: Tool{Name: "Bash"}}, {Kind: ToolEnd, ID: "a"}, {Kind: ToolStart, ID: "b", Tool: Tool{Name: "Read"}}})
	if state.Steps != 2 {
		t.Fatalf("steps = %d", state.Steps)
	}
	state.Apply(&Appended{}, []Event{{Kind: TurnStart}})
	if state.Steps != 0 {
		t.Fatalf("a new turn starts again: %d", state.Steps)
	}
}
