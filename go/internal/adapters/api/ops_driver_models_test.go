package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// The board offers the present Claude models first and keeps the older ones.
func TestDriverModelsOfferPresentClaudeModelsFirst(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	answer, fault := respondOpsDriverModels()
	if fault != nil {
		t.Fatal(fault)
	}
	wire, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	var document struct{ Drivers []opsDriverChoices }
	if err := json.Unmarshal(wire, &document); err != nil {
		t.Fatal(err)
	}
	claude := document.Drivers[slices.IndexFunc(document.Drivers, func(d opsDriverChoices) bool { return d.Driver == "claude" })]
	want := "fable opus sonnet haiku claude-fable-5-2 claude-opus-5-6 claude-sonnet-5-6 claude-haiku-5-5 " +
		"claude-fable-5-1 claude-opus-5-5 claude-sonnet-5-5"
	if got := strings.Join(claude.Models, " "); got != want {
		t.Fatalf("models = %s", got)
	}
}
