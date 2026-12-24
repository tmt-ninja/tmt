package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/exthooks"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const approveCommand = "approve"

// recordOwnPrograms lets TMT start the programs that come with it without a
// question: those of its installation, and those beside a TMT that is run from
// its build folder.
func recordOwnPrograms(ctx context.Context, root home.Root) {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	host.RefreshBuiltDrivers(ctx, root, process.Runner{}, executable, os.Environ())
	exthooks.RecordOwn(ctx, root, func(consent exthooks.Consent) bool {
		return install.OfficialExtension(root, executable, consent.Name, consent.Path, consent.Digest)
	})
}

// waitingPrograms is what TMT does not start until the user approves it.
type waitingPrograms struct {
	drivers []host.DriverInventoryEntry
	hooks   []exthooks.Consent
	changed []string // each needs its own command again
}

func readWaitingPrograms(ctx context.Context, root home.Root) (waiting waitingPrograms, failure *output.Failure) {
	entries, failure := driverInventory(ctx, root)
	if failure != nil {
		return waiting, failure
	}
	for _, entry := range entries {
		switch {
		case entry.Unapproved:
			waiting.drivers = append(waiting.drivers, entry)
		case entry.State == "changed":
			target := entry.Path
			if entry.FirstParty {
				target = entry.Name
			}
			waiting.changed = append(waiting.changed, "driver "+entry.Name+": "+flavor.Binary+" driver install "+core.CommandWord(target))
		}
	}
	hooks, changed, err := exthooks.Pending(root)
	if err != nil {
		var fault *exthooks.Fault
		if errors.As(err, &fault) {
			return waiting, bindingFailure(fault.Code, fault.Message, 1)
		}
		return waiting, bindingFailure("EXTENSION_HOOKS_UNAVAILABLE", err.Error(), 1)
	}
	waiting.hooks = hooks
	for _, consent := range changed {
		waiting.changed = append(waiting.changed, "hooks of "+consent.Name+": "+flavor.Binary+" extension hooks enable "+core.CommandWord(consent.Name))
	}
	return waiting, nil
}

// hintWaitingPrograms tells a person once a day that something waits.
func (app application) hintWaitingPrograms(ctx context.Context, root home.Root, stderr io.Writer) {
	file, _ := stderr.(*os.File)
	if clistyle.DetectInteraction(false, app.stdin, nil, file).Prompt() != clistyle.Interactive {
		return
	}
	if hooks, _, err := exthooks.Pending(root); len(hooks) == 0 && !host.HasUnapprovedDrivers(root) || err != nil {
		return
	}
	waiting, failure := readWaitingPrograms(ctx, root)
	count := len(waiting.drivers) + len(waiting.hooks)
	if failure != nil || count == 0 ||
		!runtime.HintDueToday(root.Dir, approveCommand, "programs", uint64(time.Now().Unix()/86400)) {
		return
	}
	_ = clistyle.WriteWarning(stderr, outputTerminal(stderr),
		fmt.Sprintf("TMT does not start %d driver or extension program(s) that you have not approved.", count),
		"review and approve them with: "+flavor.Binary+" "+approveCommand)
}

// runApprove shows everything that waits for the user and asks once.
func (app application) runApprove(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	if refused := app.requireHumanTerminal(ctx, inv, stdout, stderr); refused != nil {
		return publish(stdout, stderr, refused, inv.json)
	}
	report := withOrchDatabase(ctx, root, func(store *storage.Storage, now uint64) output.Report {
		waiting, failure := readWaitingPrograms(ctx, root)
		if failure != nil {
			return failure
		}
		path, dropped := approvedPath(invoke.Getenv("PATH"))
		checks, fields, failure := waitingChecks(ctx, store, now, path)
		if failure != nil {
			return failure
		}
		for _, text := range waiting.changed {
			fields = append(fields, clistyle.DetailField{Label: "changed", Value: text})
		}
		count := len(waiting.drivers) + len(waiting.hooks) + len(checks)
		if count == 0 {
			title := "Nothing waits for your approval"
			if len(fields) != 0 {
				title = "Nothing can be approved here"
			}
			return checkControlReport{title: title, fields: fields}
		}
		if err := writeWaiting(stdout, root, waiting, checks, path, dropped); err != nil {
			return bindingFailure("OUTPUT_ERROR", "Could not print what you are asked to approve.", 1)
		}
		confirmed, err := askTypedApproval(app.stdin, stderr, fmt.Sprintf("allow all of the above (%d)", count), "all")
		if err != nil {
			return bindingFailure("OUTPUT_ERROR", "Could not read the answer.", 1)
		}
		if !confirmed {
			return checkControlReport{title: "Nothing approved", fields: fields}
		}
		return approveWaiting(ctx, root, store, waiting, checks, path, fields)
	})
	return publish(stdout, stderr, report, inv.json)
}

func waitingChecks(ctx context.Context, store *storage.Storage, now uint64, path string) (checks []core.JobCheckState, notes []clistyle.DetailField, failure *output.Failure) {
	approval, err := store.ReadCheckApproval(ctx)
	if err != nil {
		return nil, nil, checkControlFailure(err)
	}
	if approval.Off != nil {
		return nil, nil, nil // every check runs already
	}
	for _, id := range approval.Unapproved {
		query, refused := orchJobSelector(id, now)
		if refused != nil {
			return nil, nil, bindingFailure(refused.Code, refused.Message, refused.Status)
		}
		view, refused := orchestration.ReadJob(ctx, store, query)
		if refused != nil {
			return nil, nil, jobWriteCLIFailure(refused)
		}
		state, err := store.ReadJobCheck(ctx, view.Job.JobID, now)
		switch {
		case err != nil:
			return nil, nil, checkControlFailure(err)
		case state.EvaluatorGone():
			notes = append(notes, clistyle.DetailField{Label: "left out", Value: "check " + id + ": its evaluator " + state.Job.Check.Evaluator.Name + " was removed. Add it again or change the job."})
		case path == "":
			notes = append(notes, clistyle.DetailField{Label: "left out", Value: "check " + id + ": your PATH names no absolute directory."})
		default:
			checks = append(checks, state)
		}
	}
	return checks, notes, nil
}

func writeWaiting(w io.Writer, root home.Root, waiting waitingPrograms, checks []core.JobCheckState, path string, dropped int) error {
	for _, entry := range waiting.drivers {
		if err := writeDriverPreview(w, root, entry); err != nil {
			return err
		}
		if _, err := io.WriteString(w, "\n"); err != nil {
			return err
		}
	}
	for _, consent := range waiting.hooks {
		if err := writeApprovalDetail(w, "Extension hooks "+consent.Name, []clistyle.DetailField{
			{Label: "executable", Value: consent.Path}, {Label: "sha256", Value: consent.Digest},
			{Label: "capabilities", Value: strings.Join(consent.Capabilities, ", ")},
		}); err != nil {
			return err
		}
		if _, err := io.WriteString(w, "TMT will run this program in the background when identities and rooms change, and to describe an agent's context.\n\n"); err != nil {
			return err
		}
	}
	for _, state := range checks {
		if err := printCheckApproval(w, fmt.Sprintf("j%d", state.Job.Number), state, path, dropped); err != nil {
			return err
		}
	}
	return nil
}

func approveWaiting(ctx context.Context, root home.Root, store *storage.Storage, waiting waitingPrograms, checks []core.JobCheckState,
	path string, fields []clistyle.DetailField,
) output.Report {
	var programs []userstate.Program
	var names []string
	for _, entry := range waiting.drivers {
		programs, names = append(programs, entry.Program()), append(names, "driver "+entry.Name)
	}
	for _, consent := range waiting.hooks {
		programs, names = append(programs, consent.Program()), append(names, "hooks of "+consent.Name)
	}
	if len(programs) != 0 {
		if err := userstate.ApprovePrograms(ctx, root, programs...); err != nil {
			return bindingFailure("APPROVAL_NOT_SAVED", "Nothing was approved. "+err.Error()+". Correct that, then run: "+flavor.Binary+" "+approveCommand, 1)
		}
	}
	for _, state := range checks {
		id := fmt.Sprintf("j%d", state.Job.Number)
		if err := store.ApproveJobCheck(ctx, state.Job.ID, core.JobCheckApproval{
			Digest: state.Digest(path), ProbePath: path, AtMs: uint64(time.Now().UnixMilli()),
		}); err != nil {
			failure := checkControlFailure(err)
			done := "nothing"
			if len(names) != 0 {
				done = strings.Join(names, ", ")
			}
			return bindingFailure(failure.Code, "Check "+id+" and those after it were not approved. Approved before it: "+done+". "+failure.Message, failure.Status)
		}
		names = append(names, "check "+id)
	}
	return checkControlReport{title: "Approved", fields: append([]clistyle.DetailField{{Label: "approved", Value: strings.Join(names, ", ")}}, fields...)}
}
