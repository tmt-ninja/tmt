//go:build darwin || linux

package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/working"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// WorkingSource is the rollout directory and locator the usage sampler
// reads, under the same consent; "" when there is none. Without a recorded
// locator it runs the sampler's bounded exact-session search, so a caller
// keeps the answer instead of asking again.
func WorkingSource(ctx context.Context, root home.Root, target core.RuntimeUsageTarget) (string, string) {
	if target.Driver != core.DriverCodex || target.Mode != core.ResumeRuntimeEmbedded && target.Mode != core.ResumeRuntimeShared {
		return "", ""
	}
	paths, err := currentProviderPaths()
	if err != nil || !codexUsageConsented(root, paths) {
		return "", ""
	}
	sessions := filepath.Join(paths.home, "sessions")
	if target.Locator != nil && usage.ValidLocator(*target.Locator) {
		return sessions, *target.Locator
	}
	dir, err := os.OpenRoot(sessions)
	if err != nil {
		return "", ""
	}
	defer dir.Close()
	if name := findUsageRollout(ctx, dir, target.Session); usage.ValidLocator(name) {
		return sessions, name
	}
	return "", ""
}

// ParseWorking reads one Codex rollout line (#8040): a started task opens a
// turn, a commentary message is preamble, a final answer or completed task
// ends the turn, and tool calls pair with their outputs by call_id.
func ParseWorking(line []byte) []working.Event {
	var record struct {
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Payload   struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Phase   string `json:"phase"`
			Name    string `json:"name"`
			CallID  string `json:"call_id"`
			Input   string `json:"input"`
			Args    string `json:"arguments"`
			Summary []struct {
				Text string `json:"text"`
			} `json:"summary"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &record) != nil {
		return nil
	}
	at, payload := working.TimeMs(record.Timestamp), record.Payload
	switch {
	case record.Type == "event_msg" && (payload.Type == "task_started" || payload.Type == "turn_started"):
		return []working.Event{{Kind: working.TurnStart, AtMs: at}}
	case record.Type == "event_msg" && (payload.Type == "task_complete" || payload.Type == "turn_aborted"):
		return []working.Event{{Kind: working.TurnEnd, AtMs: at}}
	case record.Type == "compacted":
		return []working.Event{{Kind: working.Preamble, ID: record.Timestamp + "#compacted", Text: working.Compacted, AtMs: at}}
	case record.Type != "response_item":
		return nil
	case payload.Type == "message" && payload.Role == "assistant" && payload.Phase == "final_answer":
		return []working.Event{{Kind: working.TurnEnd, AtMs: at}}
	case payload.Type == "message" && payload.Role == "assistant" && (payload.Phase == "commentary" || payload.Phase == ""):
		// Without a phase only a tool that follows proves it was no answer.
		kind := working.Preamble
		if payload.Phase == "" {
			kind = working.Text
		}
		var events []working.Event
		for index, part := range payload.Content {
			if part.Type == "output_text" {
				// Rollout items carry no id; a line is read once per cursor.
				events = append(events, working.Event{Kind: kind, AtMs: at, Text: part.Text,
					ID: record.Timestamp + "#" + strconv.Itoa(index) + "#" + strconv.Itoa(len(part.Text))})
			}
		}
		return events
	case payload.Type == "reasoning":
		var events []working.Event
		for index, part := range payload.Summary {
			events = append(events, working.Event{Kind: working.Preamble, AtMs: at, Text: part.Text,
				ID: record.Timestamp + "#thought" + strconv.Itoa(index)})
		}
		return events
	case payload.Type == "function_call" && payload.CallID != "":
		name, label := payload.Name, ""
		if name == "exec_command" || name == "shell" {
			label = working.ShellLabel(commandArgument(payload.Args))
		}
		return []working.Event{{Kind: working.ToolStart, ID: payload.CallID, AtMs: at, Tool: working.Tool{Name: name, Label: label}}}
	case payload.Type == "custom_tool_call" && payload.CallID != "":
		name, label := payload.Name, ""
		if name == "exec" {
			name, label = codeModeTool(payload.Input)
		}
		return []working.Event{{Kind: working.ToolStart, ID: payload.CallID, AtMs: at, Tool: working.Tool{Name: name, Label: label}}}
	case (payload.Type == "function_call_output" || payload.Type == "custom_tool_call_output") && payload.CallID != "":
		return []working.Event{{Kind: working.ToolEnd, ID: payload.CallID, AtMs: at}}
	}
	return nil
}

// commandArgument is a function call's cmd/command, a string or an argv.
func commandArgument(arguments string) string {
	var args struct {
		Cmd     json.RawMessage `json:"cmd"`
		Command json.RawMessage `json:"command"`
	}
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	for _, raw := range []json.RawMessage{args.Cmd, args.Command} {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return text
		}
		var argv []string
		if json.Unmarshal(raw, &argv) == nil && len(argv) > 0 {
			if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
				return argv[2]
			}
			out := ""
			for index, word := range argv {
				if index > 0 {
					out += " "
				}
				out += word
			}
			return out
		}
	}
	return ""
}

var (
	codeModeCallee = regexp.MustCompile(`\btools\.([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	codeModeCmd    = regexp.MustCompile(`\btools\.exec_command\s*\(\s*\{\s*cmd\s*:\s*("(?:[^"\\\n]|\\.)*")`)
)

// codeModeTool names Codex's code-mode exec call after the first tool its
// program calls. Only a plain double-quoted exec_command cmd literal yields
// a label; a template, variable or anything else shows no label.
func codeModeTool(program string) (string, string) {
	callee := codeModeCallee.FindStringSubmatch(program)
	if callee == nil {
		return "exec", ""
	}
	if callee[1] != "exec_command" {
		return callee[1], ""
	}
	literal := codeModeCmd.FindStringSubmatch(program)
	if literal == nil {
		return callee[1], ""
	}
	var command string
	if json.Unmarshal([]byte(literal[1]), &command) != nil {
		return callee[1], ""
	}
	return callee[1], working.ShellLabel(command)
}
