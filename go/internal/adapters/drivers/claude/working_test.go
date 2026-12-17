//go:build darwin || linux

package claude

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/working"
)

func TestParseWorkingMainChainOnly(t *testing.T) {
	side := `{"type":"assistant","isSidechain":true,"uuid":"u1","message":{"content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"ls"}}]}}`
	if events := ParseWorking([]byte(side)); len(events) != 0 {
		t.Fatalf("a subagent line counts: %+v", events)
	}
	main := `{"type":"assistant","uuid":"u2","timestamp":"2026-12-18T01:00:00Z","message":{"content":[{"type":"text","text":"Checking."},{"type":"tool_use","id":"t2","name":"mcp__github__create_issue","input":{"title":"x"}}]}}`
	events := ParseWorking([]byte(main))
	if len(events) != 2 || events[0].Kind != working.Text || events[1].Kind != working.ToolStart ||
		events[1].Tool.Label != "github.create_issue" || events[1].AtMs != 1797555600000 {
		t.Fatalf("main line %+v", events)
	}
	prompt := `{"type":"user","message":{"content":[{"type":"text","text":"hi"}]}}`
	if events := ParseWorking([]byte(prompt)); len(events) != 1 || events[0].Kind != working.TurnStart {
		t.Fatalf("prompt %+v", events)
	}
}
