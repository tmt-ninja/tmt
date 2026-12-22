package claude

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"regexp"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var evaluatorAuthMethod = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Evaluator judges with every tool, hook, plugin, skill, MCP server and memory
// file switched off, and only with the user's claude.ai account.
var Evaluator = drivers.Evaluator{
	MinVersion:  "2.1.354",
	TakesEffort: true, EnforcesBudget: true, ReportsCost: true,
	SignInArgs: []string{"auth", "status", "--json"},
	SignIn:     evaluatorSignIn,
	SignInHelp: "claude auth login",
	Command:    evaluatorCommand,
	Answer:     evaluatorAnswer,
}

func evaluatorSignIn(run ports.Bounded) (method string, ok bool) {
	var status struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if run.ExitCode != 0 || json.Unmarshal(run.Stdout, &status) != nil || !evaluatorAuthMethod.MatchString(status.AuthMethod) {
		return "", false
	}
	return status.AuthMethod, status.LoggedIn && status.AuthMethod == "claude.ai"
}

func evaluatorCommand(in drivers.EvaluatorRequest) drivers.EvaluatorCommand {
	return drivers.EvaluatorCommand{
		Args: []string{
			"-p", "--output-format", "json", "--json-schema", string(in.Schema),
			"--tools", "", "--safe-mode", "--restricted", "--setting-sources", "", "--strict-mcp-config",
			"--disable-slash-commands", "--no-session-persistence",
			"--model", in.Model, "--effort", in.Effort,
			"--max-budget-usd", fmt.Sprintf("%d.%06d", in.MaxBudgetMicroUSD/1_000_000, in.MaxBudgetMicroUSD%1_000_000),
			"--system-prompt", drivers.EvaluatorInstruction,
		},
		Env:   []string{"CLAUDE_CODE_MAX_OUTPUT_TOKENS=4096"},
		Stdin: in.Input,
	}
}

// evaluatorAnswer reads the CLI's result envelope. Its subtype says success on
// some failures, so the exit status and is_error decide.
func evaluatorAnswer(run ports.Bounded) (answer drivers.EvaluatorAnswer) {
	var envelope struct {
		IsError          bool           `json:"is_error"`
		Subtype          string         `json:"subtype"`
		StopReason       string         `json:"stop_reason"`
		TerminalReason   string         `json:"terminal_reason"`
		APIError         string         `json:"api_error"`
		APIErrorStatus   int            `json:"api_error_status"`
		TotalCostUSD     *float64       `json:"total_cost_usd"`
		StructuredOutput jsontext.Value `json:"structured_output"`
		ModelUsage       map[string]struct {
			Input         uint64 `json:"inputTokens"`
			Output        uint64 `json:"outputTokens"`
			CacheRead     uint64 `json:"cacheReadInputTokens"`
			CacheCreation uint64 `json:"cacheCreationInputTokens"`
		} `json:"modelUsage"`
	}
	if err := json.Unmarshal(run.Stdout, &envelope); err != nil {
		answer.Failure = drivers.EvaluatorFailed(core.CheckBadJSON, "Claude did not write one JSON result.")
		if run.ExitCode != 0 {
			answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, fmt.Sprintf("Claude exited with status %d.", run.ExitCode))
		}
		return answer
	}
	if cost := envelope.TotalCostUSD; cost != nil && *cost >= 0 && *cost < 1_000_000 {
		answer.CostMicroUSD = new(uint64(math.Ceil(*cost * 1_000_000)))
	}
	if len(envelope.ModelUsage) != 0 {
		var input, output uint64
		for _, usage := range envelope.ModelUsage {
			input += usage.Input + usage.CacheRead + usage.CacheCreation
			output += usage.Output
		}
		answer.InputTokens, answer.OutputTokens = &input, &output
	}
	switch {
	case envelope.Subtype == "error_max_budget_usd" || envelope.TerminalReason == "budget_exhausted":
		answer.Failure = drivers.EvaluatorFailed(core.CheckBudgetStop, "Claude stopped at the run's budget.")
	case envelope.APIError == "no_credential" || envelope.APIErrorStatus == 401:
		answer.Failure = drivers.EvaluatorFailed(core.CheckNotSignedIn, "Claude reports that no account is signed in.")
	case envelope.StopReason == "refusal":
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorRefused, "Claude refused to answer.")
	case envelope.APIErrorStatus != 0:
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, fmt.Sprintf("Claude's service answered with HTTP status %d.", envelope.APIErrorStatus))
	case run.ExitCode != 0 || envelope.IsError:
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, fmt.Sprintf("Claude exited with status %d.", run.ExitCode))
	case len(envelope.StructuredOutput) == 0 || envelope.StructuredOutput.Kind() == 'n':
		answer.Failure = drivers.EvaluatorFailed(core.CheckBadJSON, "Claude gave no structured answer.")
	default:
		answer.JSON = envelope.StructuredOutput
	}
	return answer
}
