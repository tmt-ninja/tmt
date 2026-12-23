package orchestration

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// jobCheck is a check in the public definition, where a budget is in dollars.
type jobCheck core.JobCheck

type jobCheckEvaluatorDocument struct {
	core.EvaluatorChoice
	MaxBudgetUSD *float64 `json:"maxBudgetUsd,omitempty"`
	TimeoutMs    int      `json:"timeoutMs"`
}

func (c jobCheck) MarshalJSON() ([]byte, error) {
	wire := struct {
		Probe     *core.JobCheckProbe        `json:"probe,omitzero"`
		Evaluator *jobCheckEvaluatorDocument `json:"evaluator,omitzero"`
		Fields    map[string]string          `json:"fields,omitempty"`
	}{Probe: c.Probe, Fields: c.Fields}
	if e := c.Evaluator; e != nil {
		wire.Evaluator = &jobCheckEvaluatorDocument{EvaluatorChoice: e.EvaluatorChoice, TimeoutMs: e.TimeoutMs}
		if e.MaxBudgetMicro != 0 {
			wire.Evaluator.MaxBudgetUSD = new(MicroUSD(e.MaxBudgetMicro))
		}
	}
	return json.Marshal(wire, json.Deterministic(true))
}

func decodeJobCheck(data jsontext.Value, readProbe func(string) ([]byte, error)) (*jobCheck, error) {
	var wire struct {
		Probe *struct {
			Lang      string   `json:"lang"`
			Code      *string  `json:"code"`
			File      *string  `json:"file"`
			Args      []string `json:"args"`
			Output    string   `json:"output"`
			TimeoutMs int      `json:"timeoutMs"`
		} `json:"probe"`
		Evaluator *jobCheckEvaluatorDocument `json:"evaluator"`
		Fields    map[string]string          `json:"fields"`
	}
	if _, err := candidateObject(data, "check.", "probe", "evaluator", "fields"); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &wire, json.RejectUnknownMembers(true)); err != nil {
		return nil, core.OrchFieldInvalid(checkFieldAt(err), "is not a known field here or has the wrong type")
	}
	check := &jobCheck{}
	if p := wire.Probe; p != nil {
		if (p.Code == nil) == (p.File == nil) {
			return nil, core.OrchFieldInvalid("check.probe", "needs either code or file")
		}
		check.Probe = &core.JobCheckProbe{Lang: p.Lang, TimeoutMs: p.TimeoutMs}
		if p.Output != "text" { // the default is not stored
			check.Probe.Output = p.Output
		}
		if len(p.Args) != 0 {
			check.Probe.Args = p.Args
		}
		if p.Code != nil {
			check.Probe.Code = *p.Code
		} else {
			if readProbe == nil {
				return nil, core.OrchFieldInvalid("check.probe.file", "works only in a job file; send code instead")
			}
			code, err := readProbe(*p.File)
			if err != nil {
				return nil, core.OrchFieldInvalid("check.probe.file", "must name a readable plain file; "+*p.File+" is not one")
			}
			check.Probe.Code = string(code)
		}
	}
	if e := wire.Evaluator; e != nil {
		check.Evaluator = &core.JobCheckEvaluator{EvaluatorChoice: e.EvaluatorChoice, TimeoutMs: e.TimeoutMs}
		if e.MaxBudgetUSD != nil {
			// A budget that is not a whole number of micro-dollars is refused by
			// validation rather than rounded up or down.
			check.Evaluator.MaxBudgetMicro = math.MaxUint64
			micros := *e.MaxBudgetUSD * 1_000_000
			if whole := math.Round(micros); whole > 0 && whole <= 1e12 && math.Abs(micros-whole) < 1e-6 {
				check.Evaluator.MaxBudgetMicro = uint64(whole)
			}
		}
	}
	if len(wire.Fields) != 0 {
		check.Fields = wire.Fields
	}
	return check, nil
}

// checkFieldAt is the member a decoding error stopped at.
func checkFieldAt(err error) string {
	var semantic *json.SemanticError
	if errors.As(err, &semantic) && semantic.JSONPointer != "" {
		return "check." + candidatePath(semantic.JSONPointer)
	}
	return "check"
}

func checkKind(check *core.JobCheck) core.OrchJobKind {
	if check == nil {
		return ""
	}
	return core.OrchJobChecks
}

func validateJobCheck(c JobCandidate) *core.RequestFailure {
	if c.Check == nil {
		return nil
	}
	if field, reason := core.InvalidJobCheck(c.Message, core.JobCheck(*c.Check)); field != "" {
		return invalidJobField(field, reason)
	}
	return nil
}

// EvaluatorResolver completes the evaluator that a job names, or takes the
// user's default. It refuses a setting that does not apply to the evaluator.
type EvaluatorResolver func(context.Context, core.JobCheckEvaluator) (core.JobCheckEvaluator, *core.RequestFailure)

// resolveJobEvaluator makes a new definition name exactly who judges. The
// candidate is a copy, so the caller's mutation keeps what the user wrote.
func resolveJobEvaluator(ctx context.Context, resolve EvaluatorResolver, candidate *JobCandidate) *core.RequestFailure {
	if candidate.Check == nil || candidate.Check.Evaluator == nil {
		return nil
	}
	if resolve == nil {
		return &core.RequestFailure{Code: "EVALUATOR_UNAVAILABLE", Message: "This program cannot decide on an evaluator, so the job was not saved.", Status: 1}
	}
	evaluator, failure := resolve(ctx, *candidate.Check.Evaluator)
	if failure != nil {
		return failure
	}
	check := *candidate.Check
	check.Evaluator = &evaluator
	candidate.Check = &check
	return validateJobCheck(*candidate)
}

// InvalidEvaluatorField refuses one setting of a job's evaluator.
func InvalidEvaluatorField(field, reason string) *core.RequestFailure {
	return invalidJobField("check.evaluator."+field, reason)
}

func invalidJobField(field, reason string) *core.RequestFailure {
	input := &core.OrchInputError{Field: field, Reason: "invalid", Detail: reason, Cause: core.ErrOrchInput}
	return &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Message: "Invalid job definition: " + input.Error(), Status: 1, Input: input}
}

// jobCheckRun is one run of a check. A list keeps the outcome, summary and
// error code and what an evaluator used; reading one job gives everything.
type jobCheckRun struct {
	Outcome         core.OrchCheckOutcome `json:"outcome"`
	WithoutApproval bool                  `json:"withoutApproval,omitzero"` // it had no valid approval when it ran
	Summary         string                `json:"summary,omitempty"`
	ErrorCode       core.CheckErrorCode   `json:"errorCode,omitempty"`
	FinishedAtMs    *uint64               `json:"finishedAtMs"`
	MissedThroughMs *int64                `json:"missedThroughMs,omitzero"`
	Result          *core.CheckResult     `json:"result,omitzero"`
	Evaluator       *jobEvaluatorRun      `json:"evaluator,omitzero"`
}

// jobEvaluatorRun is present when a run could ask an evaluator. Null tokens or
// cost are unknown; an unknown cost counts as the whole reservation.
type jobEvaluatorRun struct {
	core.EvaluatorChoice
	Started      bool     `json:"started"`
	Path         string   `json:"path,omitempty"`
	Version      string   `json:"version,omitempty"`
	AuthMethod   string   `json:"authMethod,omitempty"`
	InputTokens  *uint64  `json:"inputTokens"`
	OutputTokens *uint64  `json:"outputTokens"`
	ReservedUSD  *float64 `json:"reservedUsd"`
	CostUSD      *float64 `json:"costUsd"`
}

func projectCheckRun(run core.OrchCheckRun, full bool) *jobCheckRun {
	view := &jobCheckRun{Outcome: run.Outcome, WithoutApproval: run.WithoutApproval, FinishedAtMs: run.FinishedMs, MissedThroughMs: run.MissedThroughMs}
	if run.Result != nil {
		view.Summary = run.Result.Summary
		if run.Result.Error != nil {
			view.ErrorCode = run.Result.Error.Code
		}
	}
	if run.Evaluator != nil {
		view.Evaluator = &jobEvaluatorRun{EvaluatorChoice: *run.Evaluator, Started: run.Started, Path: run.Path, Version: run.Version, AuthMethod: run.AuthMethod,
			InputTokens: run.InputTokens, OutputTokens: run.OutputTokens, ReservedUSD: optionalUSD(run.ReservedMicroUSD), CostUSD: optionalUSD(run.CostMicroUSD)}
	}
	if full {
		view.Result = run.Result
	} else if e := view.Evaluator; e != nil {
		e.Path, e.Version, e.AuthMethod = "", "", ""
	}
	return view
}

// MicroUSD turns stored micro-dollars into dollars for output.
func MicroUSD(value uint64) float64 { return float64(value) / 1_000_000 }

func optionalUSD(value *uint64) *float64 {
	if value == nil {
		return nil
	}
	return new(MicroUSD(*value))
}
