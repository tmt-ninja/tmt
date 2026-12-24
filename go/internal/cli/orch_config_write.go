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

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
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

type configWriteReport struct {
	preview orchestration.ConfigPreview
	note    string // what is still missing for it to work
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
	return writeSaved(w, r.result.Changed, r.note)
}

// runOrchConfigWrite is native orch_command/write.rs execute for focus and
// leads set: the mutation, its preview, consent, then the approved apply.
func (app application) runOrchConfigWrite(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	var focusMs uint64 // 0 clears it
	if inv.path[1] == "focus" && inv.operands[1] != "off" {
		if focusMs = orchDuration(inv.operands[1], core.OrchMaxFocusMs); focusMs == 0 {
			return publish(stdout, stderr, talkUsage(durationProblem(inv.operands[1], "Use for example 30m or 2h (at most 30d), or off.")), inv.json)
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
			app.store = store
			actor, failure := app.orchActor(ctx, root, store)
			if failure != nil {
				return failure
			}
			if failure := admitFocus(ctx, store, actor, id, inv.operands[0], now); failure != nil {
				return failure
			}
			if focusMs == 0 {
				mutation = orchestration.FocusClear{Kind: "focus.clear", IdentityID: id}
			} else {
				if now+focusMs > core.MaxJSSafeInteger {
					return bindingFailure("ORCH_INPUT_INVALID", "Not done: one of the values is not valid, such as a time, a date or a page. Add --help to the same command to see what each value takes.", 1)
				}
				mutation = orchestration.FocusSet{Kind: "focus.set", IdentityID: id, StartMs: now, EndMs: now + focusMs}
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
			if err := writeOrchLine(stdout, configChangeLine(inv, mutation, preview)); err != nil {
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
			if focusMs != 0 || inv.path[1] == "plan" && inv.path[2] != "rm" {
				result.note = app.startReceiving(preview.After)
			}
		}
		return result
	})
	return publish(stdout, stderr, report, inv.json)
}

// writeSaved ends a change with whether it changed anything.
func writeSaved(w io.Writer, changed bool, note string) error {
	text := "Saved."
	if !changed {
		text = "Nothing to save: it is already like this."
	}
	if note != "" {
		text += " " + note
	}
	return clistyle.WriteSuccess(w, outputTerminal(w), text)
}

// configChangeLine is the one fact that a change is about.
func configChangeLine(inv invocation, mutation orchestration.ConfigMutation, preview orchestration.ConfigPreview) string {
	switch m := mutation.(type) {
	case orchestration.FocusSet:
		return inv.operands[0] + " gets only urgent messages until " + orchTime(preview.After, m.EndMs) + ". The others wait."
	case orchestration.FocusClear:
		return inv.operands[0] + " has no focus time any more and gets messages as usual."
	case orchestration.LeadsSet:
		if len(inv.operands) == 0 {
			return "Nobody counts as a lead any more. " + changedMembers(preview.After, preview.Changes)
		}
		return "The leads are now " + strings.Join(inv.operands, ", ") + ". " + changedMembers(preview.After, preview.Changes)
	}
	verb := map[string]string{"add": "New plan", "set": "Changed plan", "rm": "Remove plan"}[inv.path[2]]
	name := ""
	if len(inv.operands) != 0 {
		name = " " + inv.operands[0]
	} else {
		name = " from " + inv.options["file"]
	}
	return verb + name + ". " + changedMembers(preview.After, preview.Changes)
}

// admitFocus is the rule for a member's digest, the same as in tmt digest and
// tmt ops squad digest: the member itself, a lead of a squad that has it, any
// agent with a lead's rights, because a PM works across squads, and the user,
// for whom actor is nil.
func admitFocus(ctx context.Context, store orchStore, actor *core.IdentityID, target core.IdentityID, name string, now uint64) *output.Failure {
	if actor == nil || *actor == target {
		return nil
	}
	leads, err := store.MemberLeads(ctx, target)
	if err != nil {
		return bindingFailure("ORCH_STORAGE_UNAVAILABLE", "Could not read orchestration storage.", 1)
	}
	if _, ok := leads[*actor]; ok {
		return nil
	}
	admitted, failure := currentLeads(ctx, store, now)
	if failure != nil || slices.ContainsFunc(admitted.Leads, func(l leadView) bool { return l.IdentityID == *actor }) {
		return failure
	}
	names := slices.Sorted(maps.Values(leads))
	who := name + " itself"
	if len(names) != 0 {
		who += ", its lead " + strings.Join(names, " or ")
	}
	return bindingFailure("ORCH_NOT_PERMITTED", "Not changed: only "+who+", another agent with a lead's rights or the user can set this focus time, in their own terminal.", 1)
}

// startReceiving starts Digest when it never ran here, because Digest is what
// makes messages wait. It returns what the person has to know about that.
func (app application) startReceiving(after orchestration.OverviewView) string {
	if slices.ContainsFunc(after.Members, func(m orchestration.OverviewMember) bool { return m.Effective.Receiving.Available }) {
		return ""
	}
	if path, err := extcmd.Resolve("digest", invoke.Getenv("PATH")); err != nil || path == "" {
		return "Messages wait only with Digest, which is not installed: " + flavor.Binary + " extension install digest"
	}
	// Only the executable itself may start itself: an in-process caller is not tmt.
	if self, err := os.Executable(); err == nil && app.processEntry && process.StartDetached(self, []string{"tick"}, os.Environ()) == nil {
		return "Digest starts now for the first time, so it takes up to a minute until messages wait."
	}
	return "Digest has not run here yet. It takes effect after: " + flavor.Binary + " digest tick"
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
		failure := orchInputFailure(problem)
		if inv.path[2] == "set" && lacksPlanVersion(problem) {
			failure.Message += " The file must say which version of the plan it replaces, so that nobody's later change is lost. " +
				"The present plan with its id and revision: " + clistyle.ShellLine([]string{flavor.Binary, "orch", "plan", "show", inv.operands[0], "--json"})
		}
		return nil, failure
	}
	if err != nil {
		return nil, bindingFailure("ORCH_INPUT_INVALID", "Not done: one of the values is not valid, such as a time, a date or a page. Add --help to the same command to see what each value takes.", 1)
	}
	return mutation, nil
}

// lacksPlanVersion tells whether a plan file was refused because it does not
// say which plan, or which revision of it, it is about.
func lacksPlanVersion(problem *core.RequestFailure) bool {
	return problem.Input != nil && problem.Input.Reason == "missing" && (problem.Input.Field == "id" || problem.Input.Field == "revision")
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
