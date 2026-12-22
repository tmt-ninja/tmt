package agy

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"regexp"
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

// evaluatorSignedIn finds the sign-in method. The line also holds the account's
// email, which must not leave this file.
var evaluatorSignedIn = regexp.MustCompile(`^Signed in as .* \(([A-Za-z0-9 ._-]{1,64})\)\.?$`)

// Evaluator judges with a private agent that inherits nothing from the user.
var Evaluator = drivers.Evaluator{
	MinVersion: "1.6.1",
	KeepsRuns:  true, // as a conversation in the user's agy folder; no flag stops it
	SignInArgs: []string{"login", "--status"},
	SignIn:     evaluatorSignIn,
	SignInHelp: "agy login",
	Command:    evaluatorCommand,
	Answer:     evaluatorAnswer,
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
			"--output-format", "json", "--json-schema", string(in.Schema),
			"--no-server", "--sandbox", "--disable-slash-commands", "-p", string(in.Input),
		},
		Env:   []string{"AGY_CLI_DISABLE_AUTO_UPDATE=1"},
		Files: map[string]string{".agents/agents/" + evaluatorAgent + ".md": evaluatorAgentFile},
	}
}

// evaluatorAnswer reads only structured_output: response mixes prose and JSON.
func evaluatorAnswer(run ports.Bounded) (answer drivers.EvaluatorAnswer) {
	var envelope struct {
		Status           string         `json:"status"`
		Turns            int            `json:"num_turns"`
		StructuredOutput jsontext.Value `json:"structured_output"`
		Usage            *struct {
			Input     uint64 `json:"input_tokens"`
			Output    uint64 `json:"output_tokens"`
			CacheRead uint64 `json:"cache_read_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(run.Stdout, &envelope); err != nil {
		answer.Failure = drivers.EvaluatorFailed(core.CheckBadJSON, "agy did not write one JSON result.")
		if run.ExitCode != 0 {
			answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, fmt.Sprintf("agy exited with status %d.", run.ExitCode))
		}
		return answer
	}
	if usage := envelope.Usage; usage != nil {
		input := usage.Input + usage.CacheRead
		answer.InputTokens, answer.OutputTokens = &input, &usage.Output
	}
	switch {
	case run.ExitCode != 0 || envelope.Status != "SUCCESS":
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, fmt.Sprintf("agy did not finish; it exited with status %d.", run.ExitCode))
	case envelope.Turns != 1:
		// finish ends the only turn. More turns mean that the agent file was not
		// followed. A version that does not find the agent exits on its own.
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, "agy did not answer in one step, so it may have used other tools.")
	case len(envelope.StructuredOutput) == 0 || envelope.StructuredOutput.Kind() == 'n':
		answer.Failure = drivers.EvaluatorFailed(core.CheckBadJSON, "agy gave no structured answer.")
	default:
		answer.JSON = envelope.StructuredOutput
	}
	return answer
}
