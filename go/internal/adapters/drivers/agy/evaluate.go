package agy

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const evaluatorAgent = "tmt-evaluator"

// The agent keeps only finish, which hands in the structured answer: an empty
// list removes that too. Without inheritMcp, agy starts the user's MCP servers
// even though the agent cannot call them.
const evaluatorAgentFile = "---\nname: " + evaluatorAgent + `
description: Judges one automated check.
mainAgent: true
subagent: false
tools: [finish]
inheritCustomizations: false
inheritMcp: false
---
` + drivers.EvaluatorInstruction + "\n"

// evaluatorSettings are for this session only and never saved. They refuse every
// tool even when a later agy ignores the agent's list. Hooks and the start of
// MCP servers are not covered: only the agent file stops those.
const evaluatorSettings = `{"permissions":{"allow":[],"ask":[],"deny":["read_file(*)","write_file(*)","read_url(*)","execute_url(*)","download_url(*)","command(*)","mcp(*)"]},"toolPermission":"strict"}`

// evaluatorSignedIn finds the sign-in method. The line also holds the account's
// email, which must not leave this file.
var evaluatorSignedIn = regexp.MustCompile(`^Signed in as .* \(([A-Za-z0-9 ._-]{1,64})\)\.?$`)

// Evaluator judges with a private agent that inherits nothing from the user.
var Evaluator = drivers.Evaluator{
	MinVersion: "1.6.1",
	KeepsRuns:  true, // as a conversation in the user's agy folder; no flag stops it
	// It lists every tool at the start, also those the agent file removes.
	ToolsSeenAfter: true,
	ShowsInput:     true, // the proven form
	SignInArgs:     []string{"login", "--status"},
	SignIn:         evaluatorSignIn,
	SignInHelp:     "agy login",
	Command:        evaluatorCommand,
	Answer:         evaluatorAnswer,
}

func evaluatorSignIn(run ports.Bounded) (method string, ok bool) {
	match := evaluatorSignedIn.FindStringSubmatch(strings.TrimSpace(string(run.Stdout)))
	if run.ExitCode != 0 || match == nil {
		return "", false
	}
	return match[1], match[1] == "Google OAuth"
}

func evaluatorCommand(in drivers.EvaluatorRequest) drivers.EvaluatorCommand {
	return drivers.EvaluatorCommand{
		Args: []string{
			"--agent", evaluatorAgent, "--model", in.Model,
			"--output-format", "stream-json", "--json-schema", string(in.Schema), "--settings", evaluatorSettings,
			"--no-server", "--sandbox", "--disable-slash-commands", "-p", string(in.Input),
		},
		Env:   []string{"AGY_CLI_DISABLE_AUTO_UPDATE=1"},
		Files: map[string]string{".agents/agents/" + evaluatorAgent + ".md": evaluatorAgentFile},
	}
}

// evaluatorAnswer reads only structured_output: response mixes prose and JSON.
// The number of turns does not show tool use, so it looks at every step.
func evaluatorAnswer(run ports.Bounded) (answer drivers.EvaluatorAnswer) {
	type step struct {
		Type string `json:"step_type"`
	}
	type result struct {
		Status           string         `json:"status"`
		StructuredOutput jsontext.Value `json:"structured_output"`
		Usage            *struct {
			Input     uint64 `json:"input_tokens"`
			Output    uint64 `json:"output_tokens"`
			CacheRead uint64 `json:"cache_read_tokens"`
		} `json:"usage"`
	}
	var last *result
	otherTool, badEvent := false, false
	for line := range bytes.Lines(run.Stdout) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var event struct {
			Step   *step   `json:"step_update"`
			Result *result `json:"result"`
		}
		if json.Unmarshal(line, &event) != nil {
			badEvent = true
			break
		}
		// A tool call has the type "tool"; finish has its own. A type that this
		// version does not know can be a tool as well.
		if event.Step != nil && !slices.Contains([]string{"user_input", "agent_response", "finish"}, event.Step.Type) {
			otherTool = true
		}
		if event.Result != nil {
			last = event.Result
		}
	}
	if last != nil && last.Usage != nil {
		input := last.Usage.Input + last.Usage.CacheRead
		answer.InputTokens, answer.OutputTokens = &input, &last.Usage.Output
	}
	switch {
	case otherTool:
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, "agy used a tool that a check must not have, so its answer is refused.")
	case run.ExitCode != 0:
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, fmt.Sprintf("agy exited with status %d.", run.ExitCode))
	case badEvent:
		answer.Failure = drivers.EvaluatorFailed(core.CheckBadJSON, "agy wrote an event that is not JSON.")
	case last == nil || last.Status != "SUCCESS":
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, "agy did not finish.")
	case len(last.StructuredOutput) == 0 || last.StructuredOutput.Kind() == 'n':
		answer.Failure = drivers.EvaluatorFailed(core.CheckBadJSON, "agy gave no structured answer.")
	default:
		answer.JSON = last.StructuredOutput
	}
	return answer
}
