package cli

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func registerJobWriteGrammar(group *commandSpec) {
	for _, form := range []struct {
		name, summary string
		operands      []operandSpec
		file          bool
	}{
		{"add", "Preview and add a job from a definition file", nil, true},
		{"edit", "Preview replacement of a job definition", []operandSpec{required("job")}, true},
		{"pause", "Manually pause a job until explicitly resumed", []operandSpec{required("job")}, false},
		{"resume", "Explicitly clear a job's manual pause", []operandSpec{required("job")}, false},
		{"rm", "Preview removal without reusing the job ID", []operandSpec{required("job")}, false},
		{"reassign", "Change the stored owner without implicitly resuming", []operandSpec{required("job"), required("member-name")}, false},
	} {
		command := group.child(form.name)
		command.summary, command.operands = form.summary, form.operands
		command.options = []string{"identity", "yes"}
		if form.file {
			command.options = append(command.options, "file")
		}
	}
	options = append(options, optionSpec{name: "yes", help: "Apply the previewed operation without asking"})
}

func orchJobWriteCommand(inv invocation) bool {
	if len(inv.path) != 3 || inv.path[1] != "job" {
		return false
	}
	switch inv.path[2] {
	case "add", "edit", "pause", "resume", "rm", "reassign":
		return true
	default:
		return false
	}
}

func makeOrchJobMutation(ctx context.Context, store orchStore, inv invocation, now uint64) (orchestration.JobMutation, *output.Failure) {
	command := inv.path[2]
	mutation := orchestration.JobMutation{}
	if command != "add" {
		query, failure := orchJobSelector(inv.operands[0], now)
		if failure != nil {
			return mutation, bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		page, err := store.ReadJobs(ctx, query)
		if err != nil {
			var problem *core.RequestFailure
			if errors.As(err, &problem) {
				return mutation, bindingFailure(problem.Code, problem.Message, problem.Status)
			}
			return mutation, bindingFailure("ORCH_STORAGE_UNAVAILABLE", "Could not read or change job storage.", 1)
		}
		if len(page.Items) != 1 || page.FullMessage == nil {
			return mutation, bindingFailure("ORCH_JOB_NOT_FOUND", "Job was not found.", 3)
		}
		job := page.Items[0]
		mutation.JobID, mutation.Revision = job.ID, job.Revision
		if command == "reassign" {
			var owner *core.Identity
			err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				owner, err = core.ResolveIdentity(tx.Identities(), inv.operands[1])
				return err
			})
			if err != nil {
				return mutation, bindingFailure("IDENTITY_ERROR", "Could not read identity storage.", 1)
			}
			if owner == nil {
				return mutation, identityMissing(inv.operands[1])
			}
			candidate := orchestration.JobCandidateFor(job, *page.FullMessage)
			candidate.OwnerID = &owner.ID
			mutation.Kind, mutation.Candidate = orchestration.JobSet, &candidate
		}
	}
	switch command {
	case "add", "edit":
		candidate, failure := orchestration.ReadJobCandidateFile(inv.options["file"], api.InputLimit)
		if failure != nil {
			return mutation, bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		mutation.Kind, mutation.Candidate = orchestration.JobAdd, &candidate
		if command == "edit" {
			mutation.Kind = orchestration.JobSet
		}
	case "pause":
		mutation.Kind, mutation.By = orchestration.JobPause, "manual"
	case "resume":
		mutation.Kind = orchestration.JobResume
	case "rm":
		mutation.Kind = orchestration.JobRemove
	}
	return mutation, nil
}

type orchJobWriteCLIReport struct {
	preview orchestration.JobWritePreview
	saved   *orchestration.JobWriteReport
}

func (r orchJobWriteCLIReport) JSON() any {
	if r.saved != nil {
		return r.saved
	}
	return r.preview
}

func (r orchJobWriteCLIReport) HumanStream() output.Stream { return output.Stdout }
func (r orchJobWriteCLIReport) ExitStatus() int            { return 0 }

func (r orchJobWriteCLIReport) Human(w io.Writer) error {
	if r.saved == nil {
		return nil
	}
	fields := []clistyle.DetailField{
		{Label: "configuration revision", Value: strconv.FormatUint(r.saved.ConfigurationRevision, 10)},
	}
	if r.saved.Job != nil {
		fields = append(fields,
			clistyle.DetailField{Label: "job", Value: r.saved.Job.DisplayID},
			clistyle.DetailField{Label: "revision", Value: strconv.FormatUint(r.saved.Job.Revision, 10)},
		)
	}
	return clistyle.WriteDetail(w, outputTerminal(w), "Orchestration saved", fields)
}

func printOrchJobWritePreview(w io.Writer, preview orchestration.JobWritePreview) error {
	job := "null"
	if preview.Before != nil {
		job = preview.Before.DisplayID
	}
	fields := []clistyle.DetailField{
		{Label: "operation", Value: string(preview.Mutation.Kind)},
		{Label: "job", Value: job},
	}
	for _, document := range []struct {
		label string
		value any
	}{{"before", preview.Before}, {"after", preview.After}} {
		raw, err := json.Marshal(document.value)
		if err != nil {
			return err
		}
		fields = append(fields, clistyle.DetailField{Label: document.label, Value: string(raw)})
	}
	fields = append(fields, clistyle.DetailField{Label: "saved", Value: "false"})
	return clistyle.WriteDetail(w, outputTerminal(w), "Job preview", fields)
}

func (app application) runOrchJobWrite(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	report := withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		mutation, failure := makeOrchJobMutation(ctx, store, inv, now)
		if failure != nil {
			return failure
		}
		var explicit *string
		if value, ok := inv.options["identity"]; ok {
			explicit = &value
		}
		actor, problem := app.jobActor(ctx, root, store, explicit)
		if problem != nil {
			return jobWriteCLIFailure(problem)
		}
		preview, problem := orchestration.PreviewJobWrite(ctx, store, jobEvaluators(store), mutation, actor, now)
		if problem != nil {
			return jobWriteCLIFailure(problem)
		}
		if !inv.json {
			if err := printOrchJobWritePreview(stdout, preview); err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not print orchestration preview.", 1)
			}
		}
		result := orchJobWriteCLIReport{preview: preview}
		approved := inv.has("yes")
		if !approved && !inv.json {
			var err error
			approved, err = askOrchWriteConsent(app.stdin, stderr, "Save this orchestration change", "Not saved.")
			if err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not read orchestration consent.", 1)
			}
		}
		if !approved {
			return result
		}
		saved, problem := orchestration.ApplyJobWrite(ctx, store, jobEvaluators(store), mutation, preview.Approval(), actor, uint64(time.Now().UnixMilli()))
		if problem != nil {
			return jobWriteCLIFailure(problem)
		}
		result.saved = &saved
		return result
	})
	return publish(stdout, stderr, report, inv.json)
}

func jobWriteCLIFailure(failure *core.RequestFailure) *output.Failure {
	if failure.Code == "ORCH_STORAGE_UNAVAILABLE" {
		return bindingFailure(failure.Code, "Could not publish job configuration.", failure.Status)
	}
	return bindingFailure(failure.Code, failure.Message, failure.Status)
}

func askOrchWriteConsent(stdin *os.File, stderr io.Writer, question, declined string) (bool, error) {
	diagnostic, ok := stderr.(*os.File)
	if stdin == nil || !ok {
		return false, nil
	}
	if clistyle.DetectInteraction(false, stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
		return false, nil
	}
	if _, err := io.WriteString(stderr, question+"? [y/N] "); err != nil {
		return false, err
	}
	approved, err := readOrchWriteAnswer(stdin)
	if err != nil || approved {
		return approved, err
	}
	_, err = io.WriteString(stderr, declined+"\n")
	return false, err
}

func readOrchWriteAnswer(input io.Reader) (bool, error) {
	return readConsentAnswer(input, false)
}

// readConsentAnswer consumes one bounded line and drains a rejected overlong line.
func readConsentAnswer(input io.Reader, defaultYes bool) (bool, error) {
	const answerLimit = 256
	const drainLimit = 4096
	answer := make([]byte, 0, answerLimit)
	var token [1]byte
	var enter bool
	for i := 0; i < answerLimit+drainLimit; i++ {
		if _, err := io.ReadFull(input, token[:]); err != nil {
			if !errors.Is(err, io.EOF) {
				return false, err
			}
			break
		}
		if token[0] == '\n' {
			enter = i < answerLimit
			break
		}
		if i < answerLimit {
			answer = append(answer, token[0])
		}
	}
	if len(answer) == answerLimit {
		return false, nil
	}
	text := strings.ToLower(strings.TrimSpace(string(answer)))
	return text == "y" || text == "yes" || (text == "" && defaultYes && enter), nil
}
