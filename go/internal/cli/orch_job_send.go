package cli

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func registerJobSendGrammar(group *commandSpec) {
	send := group.child("send")
	send.summary = "Send a job once without resuming or consuming its held slot"
	send.operands = []operandSpec{required("job")}
	send.options = []string{"identity", "operation-id", "yes"}
}

func orchJobSendCommand(inv invocation) bool {
	return len(inv.path) == 3 && inv.path[1] == "job" && inv.path[2] == "send"
}

type orchJobSendReport struct {
	preview orchestration.JobRunPreview
	run     *orchestration.JobRunView
}

func (r orchJobSendReport) JSON() any {
	if r.run != nil {
		return r.run
	}
	return r.preview
}

func (orchJobSendReport) HumanStream() output.Stream { return output.Stdout }
func (orchJobSendReport) ExitStatus() int            { return 0 }

func (r orchJobSendReport) Human(w io.Writer) error {
	if r.run == nil {
		return nil
	}
	run := "null"
	if r.run.RunID != nil {
		run = strconv.FormatUint(*r.run.RunID, 10)
	}
	return clistyle.WriteDetail(w, outputTerminal(w), "Job accepted", []clistyle.DetailField{
		{Label: "operation", Value: string(r.preview.OperationID)}, {Label: "run", Value: run},
	})
}

func printOrchJobSendPreview(w io.Writer, preview orchestration.JobRunPreview) error {
	message, err := json.Marshal(preview.Message)
	if err != nil {
		return err
	}
	return clistyle.WriteDetail(w, outputTerminal(w), "Send job once", []clistyle.DetailField{
		{Label: "job", Value: preview.DisplayID}, {Label: "operation", Value: string(preview.OperationID)},
		{Label: "message", Value: string(message)},
	})
}

func (app application) runOrchJobSend(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	operation := core.DispatchOperationID(inv.options["operation-id"])
	if !inv.has("operation-id") {
		operation = core.DispatchOperationID(talkUUID())
	}
	if !operation.Valid() {
		failure := bindingFailure("ORCH_INPUT_INVALID", "Operation ID must be a non-nil UUID.", 1)
		return publish(stdout, stderr, failure, inv.json)
	}
	// Only a message that may have gone out has a receipt to look for.
	attempted := false
	report := withOrchDatabase(ctx, root, func(store *storage.Storage, now uint64) output.Report {
		settings, err := loadSettings(root)
		if err != nil {
			return bindingFailure("CONFIG_ERROR", "Could not read job settings.", 1)
		}
		query, failure := orchJobSelector(inv.operands[0], now)
		if failure != nil {
			return bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		preview, failure := orchestration.ReadJobRunPreview(ctx, store, query, operation)
		if failure != nil {
			return jobWriteCLIFailure(failure)
		}
		if preview.Check && inv.has("operation-id") {
			return talkUsage("--operation-id does not apply to a check job.")
		}
		// A check speaks for itself: only a message needs a sender.
		var originator core.Originator
		if !preview.Check {
			var selectionFailure *output.Failure
			if originator, selectionFailure = app.roomDispatchSender(ctx, store, inv); selectionFailure != nil {
				return selectionFailure
			}
		}
		var explicit *string
		if value, ok := inv.options["identity"]; ok {
			explicit = &value
		}
		actor, failure := app.jobActor(ctx, root, store, explicit)
		if failure != nil {
			return jobWriteCLIFailure(failure)
		}
		if err := store.CheckJobSend(ctx, preview.JobID, actor); err != nil {
			var refused *core.RequestFailure
			if !errors.As(err, &refused) {
				refused = &core.RequestFailure{Code: "ORCH_STORAGE_UNAVAILABLE", Message: "Could not read job storage.", Status: 1}
			}
			return jobWriteCLIFailure(refused)
		}
		if !inv.json {
			if err := printOrchJobSendPreview(stdout, preview); err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not print the send preview.", 1)
			}
		}
		result := orchJobSendReport{preview: preview}
		approved := inv.has("yes")
		if !approved && !inv.json {
			question := "Send this job once (its manual pause stays)"
			if preview.Check {
				question = "Run this check once now"
			}
			approved, err = askOrchWriteConsent(app.stdin, stderr, question, "Not sent.")
			if err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not read send consent.", 1)
			}
		}
		if !approved {
			return result
		}
		if preview.Check {
			return app.sendCheck(ctx, root, store, preview)
		}
		attempted = true
		slot := wallClock{}.NowMs()
		command := orchestration.JobRunRequest{JobID: preview.JobID, Revision: preview.Revision, SlotMs: slot, ManualOperationID: &operation}
		view, failure := app.executeOrchJob(ctx, root, store, command, originator, actor, settings)
		if failure != nil {
			return jobWriteCLIFailure(failure)
		}
		result.run = &view
		return result
	})
	if failure, ok := report.(*output.Failure); ok && attempted {
		report = jobSendRetry(failure, operation)
	}
	return publish(stdout, stderr, report, inv.json)
}

func jobSendRetry(failure *output.Failure, operation core.DispatchOperationID) *output.Failure {
	failure.Suggestion = fmt.Sprintf("The message may have been sent. Look at the job's last message before you send it again (operation %s).", operation)
	return failure
}

func (app application) jobAPIExecution(root home.Root) api.JobExecution {
	return func(ctx context.Context, store *storage.Storage, input orchestration.JobRunRequest, originator core.Originator, actor *core.JobActor) (orchestration.JobRunView, *core.RequestFailure) {
		settings, err := loadSettings(root)
		if err != nil {
			return orchestration.JobRunView{}, &core.RequestFailure{Code: "CONFIG_ERROR", Message: "Could not read job settings.", Status: 1}
		}
		return app.executeOrchJob(ctx, root, store, input, originator, actor, settings)
	}
}

func (app application) executeOrchJob(ctx context.Context, root home.Root, store *storage.Storage, input orchestration.JobRunRequest, originator core.Originator, actor *core.JobActor, settings resolvedConfig) (orchestration.JobRunView, *core.RequestFailure) {
	service := storage.NewRequestService(store, wallClock{})
	delay := time.Duration(min(settings["pasteEnterDelayMs"].value.(float64), 500) * float64(time.Millisecond))
	// A job run wakes its owner as native dispatch::wake_direct does: the same
	// one-shot wake as a direct request (the whole short request with its
	// reply command, else the pointer to it), so it shares the API's owner.
	wake := app.apiDispatchDelivery(root).Wake
	return orchestration.RunJob(ctx, service, input, originator, actor, settings["exchange.retentionDays"].value.(uint64),
		func(ctx context.Context, item core.DispatchItem, run core.OrchJobRunWake) core.WakeState {
			return wake(ctx, store, service, item, core.DirectDispatchWake{SenderName: run.SenderName, Message: run.Message},
				core.RequestDeliveryRequest, delay)
		})
}
