package codex

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// evaluatorSchemaFile is relative to the run's private working directory.
const evaluatorSchemaFile = "schema.json"

// evaluatorOff removes everything a check must not have. A JavaScript tool with
// apply_patch stays; the read-only sandbox refuses its writes. The user's global
// instructions stay too: only another CODEX_HOME would leave them out.
var evaluatorOff = []string{
	"apps", "browser_use", "browser_use_external", "computer_use", "goals", "hooks", "image_generation",
	"in_app_browser", "model_catalog_lookup", "multi_agent", "plugins", "remote_plugin", "shell_snapshot",
	"shell_tool", "skill_mcp_dependency_install", "sleep_tool", "tool_suggest", "unified_exec", "view_image",
	"workspace_dependencies",
}

// Evaluator judges in an ephemeral, read-only session of the user's ChatGPT
// account. evaluate_proof_test.go shows what the flags leave in the request.
var Evaluator = drivers.Evaluator{
	MinVersion:  "0.179.0",
	TakesEffort: true,
	// apply_patch says whether a file holds a guessed line.
	ReadsFiles:            true,
	LoadsUserInstructions: true,
	SignInArgs:            []string{"login", "status"},
	SignIn:                evaluatorSignIn,
	SignInHelp:            "codex login",
	Command:               evaluatorCommand,
	Answer:                evaluatorAnswer,
}

func evaluatorSignIn(run ports.Bounded) (method string, ok bool) {
	text := strings.TrimSpace(string(run.Stdout) + string(run.Stderr))
	if run.ExitCode != 0 || text != "Logged in using ChatGPT" {
		return "", false
	}
	return "ChatGPT", true
}

func evaluatorCommand(in drivers.EvaluatorRequest) drivers.EvaluatorCommand {
	args := []string{
		"exec", "--json", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--skip-git-repo-check",
		"--sandbox", "read-only", "--no-subagents", "--output-schema", evaluatorSchemaFile, "--model", in.Model,
	}
	for _, setting := range []string{
		`approval_policy="never"`, `web_search="disabled"`, `project_doc_max_bytes=0`,
		`skills.include_instructions=false`, `include_permissions_instructions=false`, `include_apps_instructions=false`,
		`include_environment_context=false`, `include_collaboration_mode_instructions=false`,
		`model_reasoning_effort="` + in.Effort + `"`,
	} {
		args = append(args, "-c", setting)
	}
	for _, feature := range evaluatorOff {
		args = append(args, "--disable", feature)
	}
	return drivers.EvaluatorCommand{
		Args:  append(args, "-"),
		Stdin: []byte(drivers.EvaluatorInstruction + "\n\n" + string(in.Input)),
		Files: map[string]string{evaluatorSchemaFile: string(in.Schema)},
	}
}

// evaluatorAnswer reads the event stream. Only the last message counts, and only
// after the turn completed.
func evaluatorAnswer(run ports.Bounded) (answer drivers.EvaluatorAnswer) {
	var message *string
	completed := false
	for line := range bytes.Lines(run.Stdout) {
		var event struct {
			Type string `json:"type"`
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Usage *struct {
				Input  uint64 `json:"input_tokens"`
				Output uint64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if json.Unmarshal(line, &event) != nil {
			answer.Failure = drivers.EvaluatorFailed(core.CheckBadJSON, "Codex wrote an event that is not JSON.")
			break
		}
		switch {
		case event.Type == "item.completed" && event.Item.Type == "agent_message":
			message = &event.Item.Text
		case event.Type == "turn.completed":
			completed = true
			if event.Usage != nil {
				answer.InputTokens, answer.OutputTokens = &event.Usage.Input, &event.Usage.Output
			}
		}
	}
	switch {
	case run.ExitCode != 0:
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, fmt.Sprintf("Codex exited with status %d.", run.ExitCode))
	case answer.Failure != nil:
	case !completed || message == nil:
		answer.Failure = drivers.EvaluatorFailed(core.CheckBadJSON, "Codex gave no answer.")
	default:
		answer.JSON = []byte(*message)
	}
	return answer
}
