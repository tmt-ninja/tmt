//go:build darwin || linux

package claude

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/working"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// WorkingSource is the transcript directory and locator the usage sampler
// reads, under the same consent; "" when there is none.
func WorkingSource(_ context.Context, root home.Root, target core.RuntimeUsageTarget) (string, string) {
	if target.Driver != core.DriverClaude || target.Mode != "default" || target.Locator == nil || !usage.ValidLocator(*target.Locator) {
		return "", ""
	}
	location, consented := consentedClaudeUsage(root)
	if !consented {
		return "", ""
	}
	return location.projects, *target.Locator
}

// ParseWorking reads one Claude transcript line (#8040). Only main-chain
// lines count: a prompt starts a turn, an assistant text block is held until
// a tool starts after it, a tool_use starts a tool and its tool_result ends
// it. Any other or unknown line says nothing.
func ParseWorking(line []byte) []working.Event {
	var record struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		Sidechain bool   `json:"isSidechain"`
		UUID      string `json:"uuid"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &record) != nil || record.Sidechain {
		return nil
	}
	if record.Type == "system" && record.Subtype == "compact_boundary" {
		return []working.Event{{Kind: working.Preamble, ID: record.UUID, Text: working.Compacted, AtMs: working.TimeMs(record.Timestamp)}}
	}
	if record.Type != "user" && record.Type != "assistant" {
		return nil
	}
	at := working.TimeMs(record.Timestamp)
	var prompt string
	if json.Unmarshal(record.Message.Content, &prompt) == nil {
		if record.Type == "user" {
			return []working.Event{{Kind: working.TurnStart, AtMs: at}}
		}
		return nil
	}
	var blocks []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
	}
	if json.Unmarshal(record.Message.Content, &blocks) != nil {
		return nil
	}
	var events []working.Event
	prompted := false
	for index, block := range blocks {
		switch {
		case record.Type == "user" && block.Type == "tool_result":
			events = append(events, working.Event{Kind: working.ToolEnd, ID: block.ToolUseID, AtMs: at})
		case record.Type == "user" && block.Type == "text" && !prompted:
			prompted = true
			events = append(events, working.Event{Kind: working.TurnStart, AtMs: at})
		case record.Type == "assistant" && block.Type == "text" && record.UUID != "":
			events = append(events, working.Event{Kind: working.Text, ID: record.UUID + "#" + strconv.Itoa(index), Text: block.Text, AtMs: at})
		case record.Type == "assistant" && block.Type == "tool_use":
			events = append(events, working.Event{Kind: working.ToolStart, ID: block.ID, AtMs: at,
				Tool: working.Tool{Name: block.Name, Label: claudeToolLabel(block.Name, block.Input)}})
		}
	}
	return events
}

// claudeToolLabel builds the label through the shared redaction only.
func claudeToolLabel(name string, raw json.RawMessage) string {
	var input struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
		Notebook string `json:"notebook_path"`
		URL      string `json:"url"`
	}
	_ = json.Unmarshal(raw, &input)
	switch name {
	case "Bash":
		return working.ShellLabel(input.Command)
	case "Read", "Write", "Edit", "MultiEdit":
		return working.FileLabel(input.FilePath)
	case "NotebookEdit":
		return working.FileLabel(input.Notebook)
	case "WebFetch":
		return working.HostLabel(input.URL)
	}
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		if server, tool, ok := strings.Cut(rest, "__"); ok {
			return working.MCPLabel(server, tool)
		}
	}
	return ""
}
