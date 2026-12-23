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
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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
	leads.summary = "Show who counts as a lead for sending rules and talk limits"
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
	leads   bool
}

func (r configWriteReport) JSON() any {
	if r.result != nil {
		return *r.result
	}
	return r.preview
}
func (r configWriteReport) HumanStream() output.Stream { return output.Stdout }

// ExitStatus fails a leads change that nobody approved: a script must not read
// "not saved" as done.
func (r configWriteReport) ExitStatus() int {
	if r.leads && r.result == nil {
		return 1
	}
	return 0
}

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
		leads, warning := inv.path[1] == "leads", ""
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
			actor, failure := app.orchActor(ctx, root, store)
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
			mutation = orchestration.LeadsSet{Kind: "leads.set", IdentityIDs: ids, ActorID: actor}
			loses, failure := squadsLosingLead(ctx, store, ids, now)
			if failure != nil {
				return failure
			}
			warning = loses
		}
		preview, problem := orchestration.PreviewConfig(ctx, store, mutation, now)
		if problem != nil {
			return orchInputFailure(problem)
		}
		if warning != "" {
			if err := warn(stderr, warning); err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not print orchestration preview.", 1)
			}
		}
		approved := inv.has("yes")
		if !inv.json {
			// Native write_human: the preview detail, each change, then the
			// overview after the change.
			human := previewReport{view: orchestration.PreviewView{Changes: preview.Changes, After: preview.After}}
			if err := human.Human(stdout); err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not print orchestration preview.", 1)
			}
			if !approved {
				var err error
				approved, err = askOrchWriteConsent(app.stdin, stderr, "Save this orchestration change", "Not saved.")
				if err != nil {
					return bindingFailure("OUTPUT_ERROR", "Could not read orchestration consent.", 1)
				}
			}
		}
		if leads && !approved {
			command := clistyle.ShellLine(append(append([]string{flavor.Binary, "orch", "leads", "set"}, inv.operands...), "--yes"))
			if _, err := io.WriteString(stderr, "Not changed yet. To do it: "+command+"\n"); err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not print orchestration preview.", 1)
			}
		}
		result := configWriteReport{preview: preview, leads: leads}
		if approved {
			applied, problem := orchestration.ApplyConfig(ctx, store, mutation, preview.Approval(),
				func() uint64 { return uint64(time.Now().UnixMilli()) })
			if problem != nil {
				return orchInputFailure(problem)
			}
			result.result = &applied
		}
		return result
	})
	return publish(stdout, stderr, report, inv.json)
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

// orchPlanMutation is native write.rs mutation for plan add, set and rm: a
// candidate from orch_candidate_file, read after storage opens. The ID made
// here for a new plan lives in the mutation, so the preview and the approved
// write share it.
func orchPlanMutation(inv invocation) (orchestration.ConfigMutation, *output.Failure) {
	if inv.path[2] == "rm" {
		return orchestration.PlanRemove{Kind: "plan.rm", Plan: inv.operands[0]}, nil
	}
	var mutation orchestration.ConfigMutation
	var plan core.OrchPlan
	var problem *core.RequestFailure
	var err error
	if inv.path[2] == "add" {
		if plan, problem = orchestration.ReadNewPlanFile(inv.options["file"], talkUUID()); problem == nil {
			mutation, err = orchestration.NewPlanAdd(plan)
		}
	} else if plan, problem = orchestration.ReadCandidateFile(inv.options["file"]); problem == nil {
		mutation, err = orchestration.NewPlanSet(inv.operands[0], plan)
	}
	if problem != nil {
		return nil, orchInputFailure(problem)
	}
	if err != nil {
		return nil, bindingFailure("ORCH_INPUT_INVALID", "Invalid orchestration input or calendar selection.", 1)
	}
	return mutation, nil
}

// orchInputFailure presents a refusal with the plan field or file position it
// names, when it names one.
func orchInputFailure(problem *core.RequestFailure) *output.Failure {
	failure := bindingFailure(problem.Code, problem.Message, problem.Status)
	input := problem.Input
	if input == nil {
		return failure
	}
	failure.Message = "Invalid plan: " + input.Error()
	failure.Reason = input.Reason
	failure.Input = &output.InputProblem{Field: input.Field}
	if input.Line > 0 {
		failure.Input.Position = &output.InputPosition{Line: input.Line, Column: input.Column}
	}
	return failure
}
