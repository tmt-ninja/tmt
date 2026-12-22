package cli

import (
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// registerConfigWriteGrammar declares native grammar/orchestration.rs focus
// and leads set.
func registerConfigWriteGrammar(orch *commandSpec) {
	focus := orch.child("focus")
	focus.summary = "Preview personal focus above every plan, or clear it"
	focus.operands = []operandSpec{required("member-name"), required("focus-duration")}
	focus.options = []string{"yes"}
	leads := orch.child("leads")
	leads.summary = "Set who counts as a lead for sending rules and talk limits"
	set := leads.child("set")
	set.summary = "Preview replacing the leads list and save only with consent"
	set.operands = []operandSpec{optional("member-name")}
	set.variadic = true
	set.options = []string{"yes"}
}

func orchConfigWriteCommand(inv invocation) bool {
	return len(inv.path) == 2 && inv.path[1] == "focus" ||
		len(inv.path) == 3 && inv.path[1] == "leads" && inv.path[2] == "set" ||
		len(inv.path) == 3 && inv.path[1] == "plan" && slices.Contains([]string{"add", "set", "rm"}, inv.path[2])
}

// orchFocusDuration is native parser.rs focus_duration: off, or a positive
// whole-millisecond ms/s/m/h/d duration of at most 30 days.
func orchFocusDuration(text string) (ms uint64, off, ok bool) {
	if text == "off" {
		return 0, true, true
	}
	number, unit := text, uint64(1000)
	for _, suffix := range []struct {
		label string
		ms    uint64
	}{{"ms", 1}, {"s", 1000}, {"m", 60_000}, {"h", 3_600_000}, {"d", core.RetentionDayMs}} {
		if raw, found := strings.CutSuffix(text, suffix.label); found {
			number, unit = raw, suffix.ms
			break
		}
	}
	whole, fraction, point := strings.Cut(number, ".")
	if !decimalText(whole) || point && (!decimalText(fraction) || len(fraction) > 9) {
		return 0, false, false
	}
	count, err := strconv.ParseUint(whole, 10, 64)
	if err != nil || count > core.OrchMaxFocusMs/unit {
		return 0, false, false
	}
	ms = count * unit
	if point {
		digits, _ := strconv.ParseUint(fraction, 10, 64)
		scale := uint64(1)
		for range fraction {
			scale *= 10
		}
		if digits*unit%scale != 0 {
			return 0, false, false
		}
		ms += digits * unit / scale
	}
	return ms, false, ms > 0 && ms <= core.OrchMaxFocusMs
}

type configWriteReport struct {
	preview orchestration.ConfigPreview
	result  *orchestration.ConfigResult
}

func (r configWriteReport) JSON() any {
	if r.result != nil {
		return *r.result
	}
	return r.preview
}
func (r configWriteReport) HumanStream() output.Stream { return output.Stdout }
func (r configWriteReport) ExitStatus() int            { return 0 }
func (r configWriteReport) Human(w io.Writer) error {
	if r.result == nil {
		return nil
	}
	return clistyle.WriteDetail(w, outputTerminal(w), "Orchestration saved", []clistyle.DetailField{
		{Label: "configuration revision", Value: strconv.FormatUint(r.result.ConfigurationRevision, 10)},
	})
}

// runOrchConfigWrite is native orch_command/write.rs execute for focus and
// leads set: the mutation, its preview, consent, then the approved apply.
func (app application) runOrchConfigWrite(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	var focus struct {
		ms  uint64
		off bool
	}
	if inv.path[1] == "focus" {
		var ok bool
		focus.ms, focus.off, ok = orchFocusDuration(inv.operands[1])
		if !ok {
			return publish(stdout, stderr, talkUsage("Focus needs off or a positive ms/s/m/h/d duration of at most 30 days, in whole milliseconds."), inv.json)
		}
	}
	report := withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		var mutation orchestration.ConfigMutation
		if inv.path[1] == "plan" {
			var failure *output.Failure
			mutation, failure = orchPlanMutation(inv)
			if failure != nil {
				return failure
			}
		} else if inv.path[1] == "focus" {
			id, failure := orchMember(ctx, store, inv.operands[0])
			if failure != nil {
				return failure
			}
			if focus.off {
				mutation = orchestration.FocusClear{Kind: "focus.clear", IdentityID: id}
			} else {
				if now+focus.ms > core.MaxJSSafeInteger {
					return bindingFailure("ORCH_INPUT_INVALID", "Invalid orchestration input or calendar selection.", 1)
				}
				mutation = orchestration.FocusSet{Kind: "focus.set", IdentityID: id, StartMs: now, EndMs: now + focus.ms}
			}
		} else {
			app.store = store
			actor, _, failure := app.talkOriginator(ctx, nil, false)
			if failure != nil {
				return failure
			}
			ids := []core.IdentityID{}
			for _, name := range inv.operands {
				id, failure := orchMember(ctx, store, name)
				if failure != nil {
					return failure
				}
				ids = append(ids, id)
			}
			mutation = orchestration.LeadsSet{Kind: "leads.set", IdentityIDs: ids, ActorID: actor.IdentityID}
		}
		return saveOrchConfig(ctx, store, mutation, now, inv.has("yes"), inv.json, stdout, func() (bool, error) {
			return askOrchWriteConsent(app.stdin, stderr, "Save this orchestration change", "Not saved.")
		})
	})
	return publish(stdout, stderr, report, inv.json)
}

// saveOrchConfig previews mutation and applies that preview once approved. A
// human preview prints first, then ask decides unless approval came with it.
func saveOrchConfig(ctx context.Context, store orchStore, mutation orchestration.ConfigMutation, now uint64,
	approved, asJSON bool, stdout io.Writer, ask func() (bool, error)) output.Report {
	preview, problem := orchestration.PreviewConfig(ctx, store, mutation, now)
	if problem != nil {
		return orchInputFailure(problem)
	}
	if !asJSON {
		// Native write_human: the preview detail, each change, then the
		// overview after the change.
		human := previewReport{view: orchestration.PreviewView{Changes: preview.Changes, After: preview.After}}
		if err := human.Human(stdout); err != nil {
			return bindingFailure("OUTPUT_ERROR", "Could not print orchestration preview.", 1)
		}
		if !approved {
			var err error
			approved, err = ask()
			if err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not read orchestration consent.", 1)
			}
		}
	}
	result := configWriteReport{preview: preview}
	if approved {
		applied, problem := orchestration.ApplyConfig(ctx, store, mutation, preview.Approval(),
			func() uint64 { return uint64(time.Now().UnixMilli()) })
		if problem != nil {
			return bindingFailure(problem.Code, problem.Message, problem.Status)
		}
		result.result = &applied
	}
	return result
}

// orchMember is native write.rs member: identity_context::resolve of an
// explicit name.
func orchMember(ctx context.Context, store ports.Store, name string) (core.IdentityID, *output.Failure) {
	var id core.IdentityID
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		member, err := resolveSelectedIdentity(tx, identitySelection{explicit: &name})
		if err == nil {
			id = member.ID
		}
		return err
	})
	if err != nil {
		var typed *output.Failure
		if errors.As(err, &typed) {
			return "", typed
		}
		return "", bindingFailure("ORCH_STORAGE_UNAVAILABLE", "Could not read orchestration storage.", 1)
	}
	return id, nil
}

// orchInputFailure presents a refused plan with the field or position at fault.
func orchInputFailure(problem *core.RequestFailure) *output.Failure {
	failure := bindingFailure(problem.Code, problem.Message, problem.Status)
	failure.Reason, failure.Suggestion = problem.Reason, problem.Suggestion
	if at := problem.Input; at != nil {
		failure.Input = &output.InputFailure{Field: at.Field}
		if at.Position != nil {
			failure.Input.Position = &output.InputPosition{Line: at.Position.Line, Column: at.Position.Column}
		}
	}
	return failure
}

// orchPlanMutation is native write.rs mutation for plan add, set and rm: a
// candidate from orch_candidate_file, read after storage opens.
func orchPlanMutation(inv invocation) (orchestration.ConfigMutation, *output.Failure) {
	if inv.path[2] == "rm" {
		return orchestration.PlanRemove{Kind: "plan.rm", Plan: inv.operands[0]}, nil
	}
	var plan core.OrchPlan
	var problem *core.RequestFailure
	if inv.path[2] == "add" {
		// One ID serves this command's preview and its approved write.
		plan, problem = orchestration.ReadNewPlanFile(inv.options["file"], talkUUID())
	} else {
		plan, problem = orchestration.ReadCandidateFile(inv.options["file"])
	}
	if problem != nil {
		return nil, orchInputFailure(problem)
	}
	var mutation orchestration.ConfigMutation
	var err error
	if inv.path[2] == "add" {
		mutation, err = orchestration.NewPlanAdd(plan)
	} else {
		mutation, err = orchestration.NewPlanSet(inv.operands[0], plan)
	}
	if err != nil {
		return nil, bindingFailure("ORCH_INPUT_INVALID", "Invalid orchestration input or calendar selection.", 1)
	}
	return mutation, nil
}
