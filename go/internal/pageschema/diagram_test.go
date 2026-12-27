package colabschema

import (
	"strings"
	"testing"
)

func TestDiagramChecksMatchTheNativeWriter(t *testing.T) {
	for source, want := range map[string]string{
		"flowchart LR\n  A --> B":                           "",
		"  \n%% note\nsequenceDiagram\n  A->>B: hi":         "",
		"gantt\n  dateFormat YYYY-MM-DD":                    "",
		"classDiagram\n  Animal <|-- Duck":                  "",
		"stateDiagram-v2\n  [*] --> A":                      "",
		"pie\n  \"A\": 1":                                   "diagram-kind",
		"%% only a note\n":                                  "diagram-empty",
		"%%{init: {}}%%\nflowchart LR":                      "diagram-directive",
		strings.Repeat("x", 16*1024+1):                      "diagram-size",
		"stateDiagram\n" + strings.Repeat("A --> B\n", 300): "diagram-lines",
		"stateDiagram\n" + strings.Repeat("A --> B\n", 299): "",
		"stateDiagram\n" + strings.Repeat("A --> B\n", 299) + "classDef red fill:red": "",
		"flowchart LR\n" + strings.Repeat("A --> B\n", 2000):                          "",
	} {
		if code, _, _ := checkDiagram(source); code != want {
			t.Errorf("%.40q: got %q, want %q", source, code, want)
		}
	}
	if _, line, _ := checkDiagram("\n\npie"); line != 3 {
		t.Fatal("kind line", line)
	}
}

func TestDiagramChangesJudgeTheFinalBlocks(t *testing.T) {
	before := fieldsMap{}
	after := fieldsMap{"d": fieldsMap{"type": "diagram", "text": fieldsMap{"s": "pie\n  \"A\": 1"}}, "ok": fieldsMap{"type": "diagram", "text": fieldsMap{"s": "flowchart LR"}}}
	ops := []any{fieldsMap{"op": "insert", "id": "ok"}, fieldsMap{"op": "insert", "id": "d"}}
	err := checkDiagramChanges(before, after, ops)
	refused, ok := err.(*DiagramRefused)
	if !ok || len(refused.Findings) != 1 || refused.Findings[0].Code != "diagram-kind" || refused.Findings[0].Operation != 2 || refused.Findings[0].ID != "d" {
		t.Fatal(err)
	}
	// An unchanged diagram is not judged again.
	if err := checkDiagramChanges(after, after, []any{fieldsMap{"op": "text", "id": "d"}}); err != nil {
		t.Fatal(err)
	}
}
