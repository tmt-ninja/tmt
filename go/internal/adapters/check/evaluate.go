// Package check runs, bounds and validates automated checks. It names no
// provider: a driver declares its evaluator, and a user can add any command.
package check

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	maxEvaluatorOutput = 256 * 1024
	probeTimeout       = 5 * time.Second
	// ReadyTimeout bounds the version and sign-in checks before each run.
	ReadyTimeout = 2 * probeTimeout
)

type Runner struct {
	Process ports.Process
	// Folder makes the empty private working directory of one run; done removes it.
	Folder func(context.Context) (path string, done func(), err error)
	// Getenv reads the few inherited variables a child may see.
	Getenv func(string) string
}

// Evaluator is a built-in one of a driver, or the user's own command.
type Evaluator struct {
	Name    string
	BuiltIn *drivers.Evaluator
	Argv    []string // a custom command; the first value is an absolute path
}

type State string

const (
	Ready        State = "ready"
	NotInstalled State = "not_installed"
	TooOld       State = "version_too_old"
	NotSignedIn  State = "not_signed_in"
	Unsupported  State = "unsupported"
)

// Readiness says whether an evaluator can run now. It is read, never stored.
type Readiness struct {
	State   State
	Detail  string
	Path    string // the executable, with links resolved
	bin     string // the PATH of a built-in evaluator
	Version string
	Method  string // how the CLI says it is signed in
	failure *core.CheckFailure
}

var printedVersion = regexp.MustCompile(`\b\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?\b`)

// Ready asks the CLI itself, without a model call.
func (r Runner) Ready(ctx context.Context, evaluator Evaluator, searchPath string) Readiness {
	builtIn := evaluator.BuiltIn
	if builtIn == nil {
		path := evaluator.Argv[0]
		if !filepath.IsAbs(path) || !invoke.IsExecutable(path) {
			return notReady(NotInstalled, core.CheckEvaluatorMissing, "The program "+path+" is not an executable file.")
		}
		return Readiness{State: Ready, Path: path}
	}
	if builtIn.Unsupported != "" {
		return notReady(Unsupported, core.CheckEvaluatorMissing, builtIn.Unsupported+".")
	}
	path, found := invoke.FindExecutable(evaluator.Name, searchPath)
	found = found && filepath.IsAbs(path)
	// A CLI that is a script finds its interpreter next to the link it was
	// installed as, so take that directory and nothing else of the approved PATH.
	bin := filepath.Dir(path) + ":/usr/bin:/bin"
	if found {
		// Record the installed version, not the link that an upgrade moves.
		resolved, err := filepath.EvalSymlinks(path)
		path, found = resolved, err == nil && filepath.IsAbs(resolved)
	}
	if !found {
		return notReady(NotInstalled, core.CheckEvaluatorMissing, "Could not find "+evaluator.Name+" in PATH.")
	}
	ask := func(args []string) (ports.Bounded, error) {
		return r.Process.Run(ctx, ports.ProcessSpec{Path: path, Args: args, Dir: "/", Env: r.environment(bin), MaxOut: 16 * 1024, Timeout: probeTimeout})
	}
	at := func(state Readiness) Readiness { state.Path = path; return state }
	run, err := ask([]string{"--version"})
	if failure := stopped(ctx, err); failure != nil {
		return at(Readiness{State: TooOld, Detail: failure.Message, failure: failure})
	}
	version := printedVersion.FindString(string(run.Stdout))
	have, haveErr := release.ParseSemanticVersion(version)
	need, needErr := release.ParseSemanticVersion(builtIn.MinVersion)
	if err != nil || run.ExitCode != 0 || haveErr != nil || needErr != nil || have.Precedence(need) < 0 {
		detail := "Could not read the version of " + evaluator.Name + "."
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			detail = fmt.Sprintf("%s did not state its version in %s.", evaluator.Name, probeTimeout)
		case errors.Is(err, process.ErrChildNotStarted):
			detail = "Could not start " + path + "."
		case err == nil && run.ExitCode != 0:
			detail = fmt.Sprintf("Could not run %s: --version exited with status %d.", evaluator.Name, run.ExitCode)
		case version != "":
			detail = evaluator.Name + " " + version + " is installed."
		}
		return at(notReady(TooOld, core.CheckEvaluatorVersion, detail+" A check needs "+builtIn.MinVersion+" or later."))
	}
	ready := Readiness{State: Ready, Path: path, bin: bin, Version: version, Method: "unknown"}
	if builtIn.SignInArgs == nil {
		return ready
	}
	run, err = ask(builtIn.SignInArgs)
	if failure := stopped(ctx, err); failure != nil {
		return at(Readiness{State: NotSignedIn, Detail: failure.Message, failure: failure})
	}
	method, signedIn := "", false
	if err == nil {
		method, signedIn = builtIn.SignIn(run)
	}
	if !signedIn {
		detail := "Could not confirm the sign-in of " + evaluator.Name + "."
		if method != "" {
			detail = evaluator.Name + " reports the sign-in method " + method + ", which a check cannot use."
		}
		refused := at(notReady(NotSignedIn, core.CheckNotSignedIn, detail+" To sign in, run: "+builtIn.SignInHelp))
		refused.Version, refused.Method = version, method
		return refused
	}
	ready.Method = method
	return ready
}

func notReady(state State, code core.CheckErrorCode, detail string) Readiness {
	return Readiness{State: state, Detail: detail, failure: &core.CheckFailure{Code: code, Message: detail}}
}

// stopped says that TMT ended a child, or cannot confirm that it is gone.
func stopped(ctx context.Context, err error) *core.CheckFailure {
	switch {
	case errors.Is(err, process.ErrChildCleanupUnconfirmed):
		return &core.CheckFailure{Code: core.CheckCleanupUnconfirmed, Message: "Could not confirm that the evaluator's process stopped."}
	case err != nil && ctx.Err() != nil:
		return &core.CheckFailure{Code: core.CheckInterrupted, Message: "TMT stopped before the check finished. It is not run again."}
	}
	return nil
}

type Request struct {
	Instruction       string
	Facts             *string // nil when no script ran
	Fields            map[string]string
	Path              string // the approved PATH
	Model             string
	Effort            string
	MaxBudgetMicroUSD uint64
	Timeout           time.Duration
}

// Outcome is one validated judgement or one error, and what it used. A nil
// token count or cost is unknown.
type Outcome struct {
	Result       core.CheckResult
	Path         string
	Version      string
	Method       string
	Started      bool // a process that may have cost something was started
	InputTokens  *uint64
	OutputTokens *uint64
	CostMicroUSD *uint64
}

// Evaluate makes one bounded run. It never uses another evaluator instead.
func (r Runner) Evaluate(ctx context.Context, evaluator Evaluator, in Request) (out Outcome) {
	fail := func(code core.CheckErrorCode, message string) Outcome {
		out.Result = core.CheckFailed(code, message)
		return out
	}
	ready := r.Ready(ctx, evaluator, in.Path)
	out.Path, out.Version, out.Method = ready.Path, ready.Version, ready.Method
	if ready.failure != nil {
		return fail(ready.failure.Code, ready.failure.Message)
	}
	dir, done, err := r.Folder(ctx)
	if err != nil {
		return fail(core.CheckEvaluatorExit, "The evaluator was not started: "+noFolder(err))
	}
	defer done()
	command, err := prepare(evaluator, in)
	if errors.Is(err, errInputTooLong) {
		return fail(core.CheckProbeOutput, fmt.Sprintf("The instruction and the probe's output need more than %d bytes as JSON. Control characters take six bytes each.", maxEvaluatorInput))
	}
	if err == nil {
		err = writeFiles(dir, command.Files)
	}
	if err != nil {
		return fail(core.CheckEvaluatorExit, "Could not prepare the evaluator's input.")
	}
	path := ready.bin
	if evaluator.BuiltIn == nil {
		path = in.Path
	}
	run, err := r.Process.Run(ctx, ports.ProcessSpec{
		Path: ready.Path, Args: command.Args, Dir: dir, Env: append(r.environment(path), command.Env...),
		Stdin: command.Stdin, MaxOut: maxEvaluatorOutput, Timeout: in.Timeout,
	})
	out.Started = !errors.Is(err, process.ErrChildNotStarted)
	if failure := stopped(ctx, err); failure != nil {
		return fail(failure.Code, failure.Message)
	}
	switch {
	case !out.Started:
		return fail(core.CheckEvaluatorMissing, "Could not start "+ready.Path+".")
	case errors.Is(err, context.DeadlineExceeded):
		return fail(core.CheckEvaluatorTimeout, fmt.Sprintf("%s did not answer in %s.", evaluator.Name, in.Timeout))
	case err != nil:
		return fail(core.CheckEvaluatorExit, evaluator.Name+" failed or wrote too much output.")
	}
	answer := customAnswer(run)
	if evaluator.BuiltIn != nil {
		answer = evaluator.BuiltIn.Answer(run)
	}
	out.InputTokens, out.OutputTokens, out.CostMicroUSD = answer.InputTokens, answer.OutputTokens, answer.CostMicroUSD
	if answer.Failure != nil {
		return fail(answer.Failure.Code, answer.Failure.Message)
	}
	result, failure := core.ParseCheckResult(answer.JSON, in.Fields)
	if failure != nil {
		return fail(failure.Code, failure.Message)
	}
	out.Result = result
	if cost := out.CostMicroUSD; cost != nil && in.MaxBudgetMicroUSD != 0 && *cost > in.MaxBudgetMicroUSD {
		// Keep the answer as evidence. It is not delivered as a judgement.
		out.Result.Status = core.CheckError
		out.Result.Error = &core.CheckFailure{Code: core.CheckOverBudget, Message: fmt.Sprintf("The run cost %d micro-USD, more than its budget of %d.", *cost, in.MaxBudgetMicroUSD)}
	}
	return out
}

// maxEvaluatorInput keeps the input below the 128 KiB that Linux allows for one
// argument. The longest instruction fits alone, whatever it holds, so only a
// probe's output can go over it.
const maxEvaluatorInput = 112 * 1024

var errInputTooLong = errors.New("the evaluator's input is too long")

func prepare(evaluator Evaluator, in Request) (command drivers.EvaluatorCommand, err error) {
	schema := core.CheckResultSchema(in.Fields)
	if evaluator.BuiltIn != nil {
		input, err := json.Marshal(struct {
			Instruction string  `json:"instruction"`
			Facts       *string `json:"facts"`
		}{in.Instruction, in.Facts})
		if err != nil {
			return command, err
		}
		if len(input) > maxEvaluatorInput {
			return command, errInputTooLong
		}
		return evaluator.BuiltIn.Command(drivers.EvaluatorRequest{Input: input, Schema: schema, Model: in.Model, Effort: in.Effort, MaxBudgetMicroUSD: in.MaxBudgetMicroUSD}), nil
	}
	facts := ""
	if in.Facts != nil {
		facts = *in.Facts
	}
	command.Args = evaluator.Argv[1:]
	command.Files = map[string]string{"instruction.txt": in.Instruction, "facts.txt": facts, "schema.json": string(schema)}
	command.Stdin, err = json.Marshal(struct {
		Version     int            `json:"version"`
		Instruction string         `json:"instruction"`
		Facts       *string        `json:"facts"`
		Schema      jsontext.Value `json:"schema"`
	}{1, in.Instruction, in.Facts, schema})
	return command, err
}

func writeFiles(dir string, files map[string]string) error {
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			return err
		}
	}
	return nil
}

// customAnswer takes the whole output of the user's command as the answer.
func customAnswer(run ports.Bounded) (answer drivers.EvaluatorAnswer) {
	answer.JSON = run.Stdout
	if run.ExitCode != 0 {
		message := fmt.Sprintf("The command exited with status %d.", run.ExitCode)
		if detail := strings.TrimSpace(strings.ToValidUTF8(string(run.Stderr), "?")); detail != "" {
			message += " " + core.CutText(detail, 300)
		}
		answer.Failure = drivers.EvaluatorFailed(core.CheckEvaluatorExit, message)
	}
	return answer
}

// environment is an allowlist: no key, token, provider switch or configuration
// directory of the caller can select another account.
func (r Runner) environment(path string) []string {
	env := []string{"PATH=" + path}
	for _, name := range []string{"HOME", "USER", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE"} {
		if value := r.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}
