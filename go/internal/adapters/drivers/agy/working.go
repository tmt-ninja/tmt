//go:build darwin || linux

package agy

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/working"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// WorkingSource is the brain directory and transcript locator the usage
// sampler reads, under the same consent; "" when there is none.
func WorkingSource(_ context.Context, root home.Root, target core.RuntimeUsageTarget) (string, string) {
	if target.Driver != "agy" || target.Mode != "default" {
		return "", ""
	}
	brain, consented := agyUsageRoot(root)
	if !consented {
		return "", ""
	}
	locator := agySessionLocator(target.Session)
	if target.Locator != nil && usage.ValidLocator(*target.Locator) {
		locator = *target.Locator
	}
	if !usage.ValidLocator(locator) {
		return "", ""
	}
	return brain, locator
}

// ParseWorking reads one Antigravity transcript step (#8040): user input
// opens a turn; a planner step with text and tool calls is preamble and
// starts its first tool; a model step result ends it; a planner step with
// text only is the final answer.
func ParseWorking(line []byte) []working.Event {
	var step struct {
		Type      string `json:"type"`
		Source    string `json:"source"`
		Step      *int64 `json:"step_index"`
		CreatedAt string `json:"created_at"`
		Content   string `json:"content"`
		ToolCalls []struct {
			Name string                     `json:"name"`
			Args map[string]json.RawMessage `json:"args"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal(line, &step) != nil {
		return nil
	}
	at := working.TimeMs(step.CreatedAt)
	switch {
	case step.Type == "USER_INPUT":
		return []working.Event{{Kind: working.TurnStart, AtMs: at}}
	case step.Type == "PLANNER_RESPONSE" && step.Source == "MODEL" && step.Step != nil:
		id := "step:" + strconv.FormatInt(*step.Step, 10)
		if len(step.ToolCalls) == 0 {
			if step.Content == "" {
				return nil
			}
			return []working.Event{{Kind: working.TurnEnd, AtMs: at}}
		}
		var events []working.Event
		if step.Content != "" {
			events = append(events, working.Event{Kind: working.Preamble, ID: id, Text: step.Content, AtMs: at})
		}
		call := step.ToolCalls[0]
		return append(events, working.Event{Kind: working.ToolStart, ID: id, AtMs: at,
			Tool: working.Tool{Name: call.Name, Label: agyToolLabel(call.Name, call.Args)}})
	case step.Type == "GENERIC" && step.Source == "MODEL":
		return []working.Event{{Kind: working.ToolEnd, AtMs: at}}
	}
	return nil
}

func agyToolLabel(name string, args map[string]json.RawMessage) string {
	text := func(key string) string {
		var value string
		_ = json.Unmarshal(args[key], &value)
		return value
	}
	switch name {
	case "run_command":
		return working.ShellLabel(text("CommandLine"))
	case "read_file", "edit_file", "write_file":
		return working.FileLabel(text("Path"))
	case "view_file":
		return working.FileLabel(text("AbsolutePath"))
	case "write_to_file", "replace_file_content":
		return working.FileLabel(text("TargetFile"))
	}
	return ""
}
