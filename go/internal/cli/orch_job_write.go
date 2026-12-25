package cli

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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
			missing := orchestration.MissingJob(query)
			return mutation, bindingFailure(missing.Code, missing.Message, missing.Status)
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
	note := ""
	if job := r.saved.Job; job != nil && r.saved.Changed {
		note = "See it: " + flavor.Binary + " orch job show " + job.DisplayID
	}
	return writeSaved(w, r.saved.Changed, note)
}

// printOrchJobChange says which job changes and only the parts that change.
func printOrchJobChange(w io.Writer, command string, preview orchestration.JobWritePreview, names map[core.IdentityID]core.Name) error {
	var before, after *orchestration.JobCandidate
	line := "New job"
	if preview.Before != nil {
		before = &preview.Before.Definition
		verb := map[string]string{"edit": "Change", "pause": "Pause", "resume": "Resume", "rm": "Remove", "reassign": "Give a new owner to"}[command]
		line = verb + " " + preview.Before.DisplayID + " of " + jobOwnerName(before.OwnerID, names)
	}
	if preview.After != nil {
		after = &preview.After.JobCandidate
	} else {
		after = before // a removal is told in its line
	}
	if err := writeOrchLine(w, line+"."); err != nil {
		return err
	}
	old, err := jobFields(before, names)
	if err != nil {
		return err
	}
	fresh, err := jobFields(after, names)
	if err != nil {
		return err
	}
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnDetail)
	for _, name := range slices.Sorted(maps.Keys(fresh)) {
		if value, had := old[name]; !had {
			addOrchRow(table, name, fresh[name])
		} else if value != fresh[name] {
			addOrchRow(table, name, value+" → "+fresh[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(old)) {
		if _, kept := fresh[name]; !kept {
			addOrchRow(table, name, old[name]+" → none")
		}
	}
	return table.Write(w, outputTerminal(w))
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
			names, err := jobOwnerNames(ctx, store, preview)
			if err != nil {
				return bindingFailure("IDENTITY_ERROR", "Could not read identity storage.", 1)
			}
			if err := printOrchJobChange(stdout, inv.path[2], preview, names); err != nil {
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
	if stdin == nil || !ok || clistyle.DetectInteraction(false, stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
		_, err := io.WriteString(stderr, declined+" To do it, run the same command again with --yes.\n")
		return false, err
	}
	if err := process.WriteQuestion(stdin, stderr, question+"? [y/N] "); err != nil {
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

const answerLimit = 256

// readConsentAnswer reads one line, and takes an overlong one as a no.
func readConsentAnswer(input io.Reader, defaultYes bool) (bool, error) {
	answer, enter, err := readAnswerLine(input)
	if err != nil || len(answer) == answerLimit {
		return false, err
	}
	text := strings.ToLower(strings.TrimSpace(answer))
	return text == "y" || text == "yes" || (text == "" && defaultYes && enter), nil
}

// readAnswerLine consumes one bounded line and drains the rest of an overlong
// one. enter is false when the input ended before the line did.
func readAnswerLine(input io.Reader) (_ string, enter bool, _ error) {
	const drainLimit = 4096
	answer := make([]byte, 0, answerLimit)
	var token [1]byte
	for i := 0; i < answerLimit+drainLimit; i++ {
		if _, err := io.ReadFull(input, token[:]); err != nil {
			if !errors.Is(err, io.EOF) {
				return "", false, err
			}
			break
		}
		if token[0] == '\n' {
			enter = true
			break
		}
		if i < answerLimit {
			answer = append(answer, token[0])
		}
	}
	return string(answer), enter, nil
}
