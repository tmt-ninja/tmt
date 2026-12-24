package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// probeFinding is the exit status of a probe that found something to judge.
const probeFinding = 10

// Check is one approved check, ready to run.
type Check struct {
	Target      string // names a probe-only finding
	Instruction string
	Definition  core.JobCheck
	Evaluator   Evaluator // who judges, when the definition has an evaluator
	Path        string    // the approved PATH
}

// Run runs the probe and, when that leaves something to judge, the evaluator.
func (r Runner) Run(ctx context.Context, in Check) (out Outcome) {
	probe, evaluator := in.Definition.Probe, in.Definition.Evaluator
	out.CostMicroUSD = new(uint64(0))
	var facts *string
	if probe != nil {
		text, settled, failure := r.probe(ctx, in)
		switch {
		case failure != nil:
			out.Result = core.CheckFailed(failure.Code, failure.Message)
			return out
		case settled != nil:
			out.Result = *settled
			return out
		case evaluator == nil:
			out.Result = core.ProbeAlert(in.Target, text)
			return out
		}
		facts = &text
	}
	out = r.Evaluate(ctx, in.Evaluator, Request{Instruction: in.Instruction, Facts: facts, Fields: in.Definition.Fields, Path: in.Path,
		Model: evaluator.Model, Effort: evaluator.Effort, MaxBudgetMicroUSD: evaluator.MaxBudgetMicro, Timeout: time.Duration(evaluator.TimeoutMs) * time.Millisecond})
	if !out.Started {
		out.CostMicroUSD = new(uint64(0))
	}
	if facts != nil {
		out.Result.ProbeOutput = *facts
	}
	return out
}

// cutOff says that TMT stopped a child before it finished. A child that ended
// first keeps its result, and one that may still run keeps that error.
func cutOff(ctx context.Context, err error) bool {
	return err != nil && ctx.Err() != nil && !errors.Is(err, process.ErrChildCleanupUnconfirmed)
}

const cutOffMessage = "TMT stopped before the check finished. It is not run again."

// The script reaches its shell through a pipe, never as a file, so what runs is
// what was approved. probeStart moves that pipe away from standard input, which
// is empty for the script.
const (
	probeScript = "/dev/fd/3"
	probeStart  = `exec "$0" "$@" 3<&0 </dev/null`
)

// probe returns the text of a finding, or the result when the probe settled the
// check itself.
func (r Runner) probe(ctx context.Context, in Check) (text string, settled *core.CheckResult, failure *core.CheckFailure) {
	probe := in.Definition.Probe
	fail := func(code core.CheckErrorCode, message string) (string, *core.CheckResult, *core.CheckFailure) {
		return "", nil, &core.CheckFailure{Code: code, Message: message}
	}
	answers, limit := probe.Output == core.ProbeResult, core.MaxCheckProbeOutput
	if answers {
		limit = core.MaxCheckResultBytes
	}
	dir, done, err := r.Folder(ctx)
	if err != nil {
		return fail(core.CheckProbeExit, "The probe was not started: "+noFolder(err))
	}
	defer done()
	shell := []string{"/bin/sh"}
	if probe.Lang == "zsh" {
		shell = []string{"/bin/zsh", "-f"}
	}
	args := slices.Concat([]string{"-c", probeStart}, shell, []string{probeScript}, probe.Args)
	result, err := r.Process.Run(ctx, ports.ProcessSpec{
		Path: "/bin/sh", Args: args, Dir: dir, MaxOut: limit, Stdin: []byte(probe.Code),
		Env:     append(r.inherit("HOME", "LANG", "LC_ALL", "LC_CTYPE", "TMT_HOME"), "PATH="+in.Path),
		Timeout: time.Duration(probe.TimeoutMs) * time.Millisecond,
	})
	switch {
	case errors.Is(err, process.ErrChildCleanupUnconfirmed):
		return fail(core.CheckCleanupUnconfirmed, "Could not confirm that the probe stopped.")
	case cutOff(ctx, err):
		return fail(core.CheckInterrupted, cutOffMessage)
	case errors.Is(err, context.DeadlineExceeded):
		return fail(core.CheckProbeTimeout, fmt.Sprintf("The probe did not finish in %d ms.", probe.TimeoutMs))
	case errors.Is(err, process.ErrOutputLimit):
		return fail(core.CheckProbeOutput, fmt.Sprintf("The probe wrote more than %d bytes.", limit))
	case err != nil:
		return fail(core.CheckProbeExit, "Could not run the probe with "+shell[0]+".")
	}
	text = strings.TrimSpace(string(result.Stdout))
	valid := utf8.ValidString(text) && !strings.ContainsRune(text, 0)
	switch result.ExitCode {
	case 0:
		if answers {
			result, failure := core.ParseCheckResult(result.Stdout, in.Definition.Fields)
			if failure != nil {
				return "", nil, failure
			}
			return "", &result, nil
		}
		if valid && !strings.Contains(text, "\n") && (text == "ok" || strings.HasPrefix(text, "ok ")) {
			return "", &core.CheckResult{Status: core.CheckOK, Summary: core.CutText(text, 500), Items: []core.CheckItem{}}, nil
		}
		return fail(core.CheckProbeOutput, "The probe exited 0 without one line that starts with ok.")
	case probeFinding:
		if !valid || text == "" {
			return fail(core.CheckProbeOutput, "The probe exited 10 without readable text on stdout.")
		}
		if answers && in.Definition.Evaluator == nil {
			return fail(core.CheckProbeOutput, "The probe exited 10 to ask for a judgement, but this check has no evaluator.")
		}
		if len(text) > core.MaxCheckProbeOutput {
			return fail(core.CheckProbeOutput, fmt.Sprintf("The probe's finding has more than %d bytes.", core.MaxCheckProbeOutput))
		}
		return text, nil, nil
	}
	message := fmt.Sprintf("The probe exited with status %d.", result.ExitCode)
	if result.Signal != 0 {
		message = fmt.Sprintf("Signal %d ended the probe.", result.Signal)
	}
	if detail := strings.TrimSpace(strings.ToValidUTF8(string(result.Stderr), "?")); detail != "" {
		message += " " + core.CutText(detail, 300)
	}
	return fail(core.CheckProbeExit, message)
}

func noFolder(err error) string {
	return "TMT could not make its private working folder (" + core.CutText(err.Error(), 300) +
		"). Make that folder writable for you alone; the next run tries again."
}

func (r Runner) inherit(names ...string) []string {
	var env []string
	for _, name := range names {
		if value := r.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}
