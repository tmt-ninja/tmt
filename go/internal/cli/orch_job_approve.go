package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func registerJobApproveGrammar(group *commandSpec) {
	approve := group.child("approve")
	approve.summary = "Review a check job and allow it to run (you, in your own terminal)"
	approve.operands = []operandSpec{required("job")}
	revoke := group.child("revoke")
	revoke.summary = "Stop a check job from running until you approve it again"
	revoke.operands = []operandSpec{required("job")}
	budget := group.child("budget")
	budget.summary = "Show or set how much all check jobs may use evaluators each day"
	budget.options = []string{"daily-runs", "daily-usd"}
	options = append(options,
		optionSpec{name: "daily-runs", value: true, help: "Evaluator runs each day for all check jobs; 0 stops them"},
		optionSpec{name: "daily-usd", value: true, help: "US dollars each day for evaluators that enforce a cost limit; 0 stops those"})
}

func orchJobApproveCommand(inv invocation) bool {
	return len(inv.path) == 3 && inv.path[1] == "job" && slices.Contains([]string{"approve", "revoke", "budget"}, inv.path[2])
}

func (app application) runOrchJobApprove(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	report := withOrchDatabase(ctx, root, func(store *storage.Storage, now uint64) output.Report {
		if inv.path[2] == "budget" {
			return app.checkBudget(ctx, store, inv, now, stdout, stderr)
		}
		query, failure := orchJobSelector(inv.operands[0], now)
		if failure != nil {
			return bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		view, failure := orchestration.ReadJob(ctx, store, query)
		if failure != nil {
			return jobWriteCLIFailure(failure)
		}
		state, err := store.ReadJobCheck(ctx, view.Job.JobID, now)
		if err != nil {
			return checkControlFailure(err)
		}
		if refused := app.requireHumanTerminal(ctx, inv, stdout, stderr); refused != nil {
			return refused
		}
		id := view.Job.DisplayID
		if inv.path[2] == "revoke" {
			changed, err := store.RevokeJobCheck(ctx, state.Job.ID)
			if err != nil {
				return checkControlFailure(err)
			}
			title := "Approval removed"
			if !changed {
				title = "Not approved before"
			}
			return checkControlReport{title: title, fields: []clistyle.DetailField{{Label: "job", Value: id}}}
		}
		if state.EvaluatorGone() {
			return bindingFailure("EVALUATOR_NOT_FOUND", "The evaluator "+state.Job.Check.Evaluator.Name+" was removed. Add it again or change the job.", 3)
		}
		path, dropped := approvedPath(invoke.Getenv("PATH"))
		if path == "" {
			return bindingFailure("ORCH_INPUT_INVALID", "Your PATH names no absolute directory, so the check could not find its programs.", 1)
		}
		if err := printCheckApproval(stdout, id, state, path, dropped); err != nil {
			return bindingFailure("OUTPUT_ERROR", "Could not print the check.", 1)
		}
		approved, err := askTypedApproval(app.stdin, stderr, "allow exactly this check", id)
		if err != nil {
			return bindingFailure("OUTPUT_ERROR", "Could not read the answer.", 1)
		}
		if !approved {
			return checkControlReport{title: "Not approved", fields: []clistyle.DetailField{{Label: "job", Value: id}}}
		}
		if err := store.ApproveJobCheck(ctx, state.Job.ID, core.JobCheckApproval{
			Digest: state.Digest(path), ProbePath: path, AtMs: uint64(time.Now().UnixMilli()),
		}); err != nil {
			return checkControlFailure(err)
		}
		fields := []clistyle.DetailField{{Label: "job", Value: id}}
		if e := state.Job.Check.Evaluator; e != nil {
			needs := ""
			if state.Limits.DailyRuns == 0 {
				needs = " --daily-runs N"
			}
			if e.Budget() != nil && state.Limits.DailyMicroUSD == 0 {
				needs += " --daily-usd X"
			}
			if needs != "" {
				fields = append(fields, clistyle.DetailField{Label: "note", Value: "A daily limit is 0, so the evaluator cannot run yet. Set it with: tmt orch job budget" + needs})
			}
		}
		return checkControlReport{title: "Approved", fields: fields}
	})
	return publish(stdout, stderr, report, inv.json)
}

func checkControlFailure(err error) *output.Failure {
	return jobWriteCLIFailure(orchestration.JobFailure(err))
}

// approvedPath keeps the absolute entries. A relative one would name another
// directory in each run.
func approvedPath(path string) (kept string, dropped int) {
	var entries []string
	for entry := range strings.SplitSeq(path, string(os.PathListSeparator)) {
		if filepath.IsAbs(entry) {
			entries = append(entries, entry)
		} else {
			dropped++
		}
	}
	return strings.Join(entries, string(os.PathListSeparator)), dropped
}

func printCheckApproval(w io.Writer, id string, state core.JobCheckState, path string, dropped int) error {
	check := state.Job.Check
	var b strings.Builder
	quote := func(label, text string) {
		b.WriteString(label + "\n")
		for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
			b.WriteString("  | " + approvalText(line) + "\n")
		}
	}
	name := id
	if state.Job.Title != nil {
		name += " · " + approvalText(*state.Job.Title)
	}
	b.WriteString("Check job " + name + "\n\n")
	if probe := check.Probe; probe != nil {
		quote(fmt.Sprintf("Script (%s, at most %s). It runs as you and is not sandboxed:", probe.Lang, checkSeconds(probe.TimeoutMs)), probe.Code)
		for _, arg := range probe.Args {
			b.WriteString("  argument: " + strconv.Quote(arg) + "\n")
		}
		if probe.Output == core.ProbeResult {
			b.WriteString("With exit 0 the script gives the check's result itself, and no evaluator is asked.\n")
		}
		b.WriteString("\n")
	}
	if e := check.Evaluator; e != nil {
		quote("Instruction for the evaluator:", state.Message)
		fmt.Fprintf(&b, "Evaluator: %s, at most %s for each run\n", approvalText(e.Name), checkSeconds(e.TimeoutMs))
		builtIn := builtInEvaluators[e.Name]
		if e.Custom() {
			builtIn = nil
			fmt.Fprintf(&b, "  runs as you, not sandboxed: %s\n", approvalText(quoteArgv(state.Argv)))
		} else {
			b.WriteString("  model: " + approvalText(e.Model) + "\n")
			if e.Effort != "" {
				b.WriteString("  effort: " + e.Effort + "\n")
			}
			if e.MaxBudgetMicro != 0 {
				fmt.Fprintf(&b, "  cost: at most $%g for each run\n", orchestration.MicroUSD(e.MaxBudgetMicro))
			} else {
				b.WriteString("  cost: it states none, so only the daily number of runs limits it\n")
			}
			b.WriteString("  It uses your normal " + approvalText(e.Name) + " sign-in.\n")
		}
		for _, limit := range evaluatorLimits(e.Name, builtIn) {
			b.WriteString("  " + limit + "\n")
		}
		if check.Probe != nil {
			b.WriteString("  When the script finds something, its output goes to this evaluator and its provider.\n")
		}
		for _, field := range slices.Sorted(maps.Keys(check.Fields)) {
			b.WriteString("  result field: " + approvalText(field) + " (" + check.Fields[field] + ")\n")
		}
	} else {
		quote("What the check is for:", state.Message)
	}
	b.WriteString("\n")
	b.WriteString("PATH for the programs above: " + approvalText(path) + "\n")
	if dropped > 0 {
		fmt.Fprintf(&b, "  %d relative PATH entries are left out.\n", dropped)
	}
	b.WriteString("\nYour approval covers exactly the text above. It does not cover the content of any program or\n" +
		"file that it names or starts: those can change without asking you again.\n\n")
	_, err := io.WriteString(w, b.String())
	return err
}

func checkSeconds(ms int) string { return (time.Duration(ms) * time.Millisecond).String() }

type checkBudgetView struct {
	SchemaVersion int     `json:"schemaVersion"`
	DailyRuns     uint64  `json:"dailyRuns"`
	RunsToday     uint64  `json:"runsToday"`
	DailyUSD      float64 `json:"dailyUsd"`
	SpentTodayUSD float64 `json:"spentTodayUsd"`
}

func (app application) checkBudget(ctx context.Context, store *storage.Storage, inv invocation, now uint64, stdout, stderr io.Writer) output.Report {
	title := "Daily limits for evaluators"
	var runs, micros *uint64
	if inv.has("daily-runs") {
		value, err := strconv.ParseUint(inv.options["daily-runs"], 10, 32)
		if err != nil || value > 10_000 {
			return talkUsage("--daily-runs must be a whole number from 0 to 10000.")
		}
		runs = &value
	}
	if inv.has("daily-usd") {
		dollars, err := strconv.ParseFloat(inv.options["daily-usd"], 64)
		value := math.Round(dollars * 1_000_000)
		if err != nil || !(dollars >= 0 && dollars <= 1000) || math.Abs(dollars*1_000_000-value) > 1e-6 {
			return talkUsage("--daily-usd must be a number of dollars from 0 to 1000 with at most 6 decimals.")
		}
		micros = new(uint64(value))
	}
	if runs != nil || micros != nil {
		if refused := app.requireHumanTerminal(ctx, inv, stdout, stderr); refused != nil {
			return refused
		}
		if err := store.SetCheckLimits(ctx, runs, micros); err != nil {
			return checkControlFailure(err)
		}
		title = "Daily limits saved"
	}
	limits, err := store.ReadCheckLimits(ctx, now)
	if err != nil {
		return checkControlFailure(err)
	}
	view := checkBudgetView{1, limits.DailyRuns, limits.Runs, orchestration.MicroUSD(limits.DailyMicroUSD), orchestration.MicroUSD(limits.SpentMicroUSD)}
	return checkControlReport{value: view, title: title, fields: []clistyle.DetailField{
		{Label: "runs", Value: fmt.Sprintf("%d of %d used today", view.RunsToday, view.DailyRuns)},
		{Label: "cost", Value: fmt.Sprintf("$%g of $%g spent or reserved today, where an evaluator states its cost", view.SpentTodayUSD, view.DailyUSD)},
	}}
}

type checkSendReport struct {
	SchemaVersion int              `json:"schemaVersion"`
	JobID         string           `json:"jobId"`
	RunID         uint64           `json:"runId"`
	Result        core.CheckResult `json:"result"`
	RequestID     *core.RequestID  `json:"requestId"` // null when nothing was sent
	display       string
}

func (r checkSendReport) JSON() any                { return r }
func (checkSendReport) HumanStream() output.Stream { return output.Stdout }
func (r checkSendReport) ExitStatus() int {
	if r.Result.Status == core.CheckError {
		return 1
	}
	return 0
}

func (r checkSendReport) Human(w io.Writer) error {
	fields := []clistyle.DetailField{{Label: "job", Value: r.display}, {Label: "result", Value: string(r.Result.Status)}, {Label: "summary", Value: r.Result.Summary}}
	if r.Result.Error != nil {
		fields = append(fields, clistyle.DetailField{Label: "error", Value: string(r.Result.Error.Code)})
	}
	sent := "nothing"
	if r.RequestID != nil {
		sent = string(*r.RequestID)
	}
	return clistyle.WriteDetail(w, outputTerminal(w), "Check finished", append(fields, clistyle.DetailField{Label: "sent", Value: sent}))
}

// sendCheck runs an approved check once, now. It uses no scheduled slot.
func (app application) sendCheck(ctx context.Context, root home.Root, store *storage.Storage, preview orchestration.JobRunPreview) output.Report {
	// The probe has its own process group: stop it before this command ends.
	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	claim, settled, err := app.checkRuns(root, store).execute(ctx, core.CheckClaimInput{
		JobID: preview.JobID, Revision: preview.Revision, SlotMs: wallClock{}.NowMs(), Manual: true})
	if err != nil {
		return checkControlFailure(err)
	}
	if settled == nil {
		return bindingFailure("ORCH_CHECK_BUSY", "This check, or too many others, are running now ("+string(claim.Outcome)+"). Try again in a minute.", 5)
	}
	report := checkSendReport{SchemaVersion: 1, JobID: preview.JobID, RunID: settled.RunID, Result: settled.Result, display: preview.DisplayID}
	if accepted := settled.Acceptance; accepted != nil && len(accepted.Receipt.Items) == 1 {
		report.RequestID = &accepted.Receipt.Items[0].RequestID
	}
	return report
}
