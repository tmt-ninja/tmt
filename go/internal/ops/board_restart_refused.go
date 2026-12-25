package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A restart that Core refused when it was asked for: nothing is recorded, so
// only this board knows of it. What Core advises, often a whole command, does
// not fit the last row and reads in Edit agent's result dialog.

type refusedRestart struct {
	request restartRequest
	name    string
	err     *SquadError
	// seen is the agent as it was then; with another one it is another case.
	seen string
}

func (r *refusedRestart) operation() *memberOperation {
	q := r.request
	return &memberOperation{kind: "restart", state: "failed", driver: q.driver, model: q.model, effort: q.effort, fresh: q.fresh, reason: r.err.Message}
}

// restartSeen is what another start or restart of the member changes.
func (a *boardApp) restartSeen(identity string) string {
	agent := a.references.agents[identity]
	return Encode(Obj("runtime", runtimeObservation(agent.parameters), "operation", Path(agent.parameters, "operation", "id")))
}

// restartsRefused shows why members were not restarted: notice when Core
// advises nothing. The answer comes later
// than the key, so a dialog opens only where it takes no key from something
// else; otherwise each member's row keeps its refusal.
func (a *boardApp) restartsRefused(refused []refusedRestart, notice string) {
	if len(refused) == 0 {
		return
	}
	advised := false
	lines := make([]string, len(refused))
	for index, each := range refused {
		advised = advised || each.err.Suggestion != ""
		line := each.err.advised()
		if !strings.HasPrefix(line, each.name+" ") {
			line = each.name + " · " + line
		}
		lines[index] = clistyle.MarkFailed.Symbol() + " " + line
	}
	title := "Restart agents"
	if len(refused) == 1 {
		title, lines[0] = "Restart agent · "+refused[0].name, refusedLine(refused[0].err)
	}
	switch {
	case !advised:
		a.say(notice)
	case !a.isFramed() && !a.modalOpen() && a.newMember == nil && a.form == nil && a.input == nil && !a.searching && a.focus == 0:
		a.showRestartResult(title, strings.Join(lines, "\n"))
	default:
		if a.refusedRestarts == nil {
			a.refusedRestarts = map[string]*refusedRestart{}
		}
		for index := range refused {
			each := &refused[index]
			each.seen = a.restartSeen(each.request.identity)
			a.refusedRestarts[each.request.identity] = each
		}
		text := refused[0].name + " was not restarted"
		if len(refused) > 1 {
			text = strconv.Itoa(len(refused)) + " agents were not restarted"
		}
		a.notice = &boardNotice{failed: true, text: safe(text)}
	}
}

func refusedLine(err *SquadError) string {
	return clistyle.MarkFailed.Symbol() + " Not restarted · " + err.advised()
}

// showRestartResult is Edit agent's result dialog for a restart without an edit.
func (a *boardApp) showRestartResult(title, result string) {
	a.newMember = &newMemberForm{shown: true, stage: memberStageResult, result: result,
		edit: &memberEdit{heading: title, dialog: tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons}}}}
}

// restartRefusedOf is the refusal that a member's row still shows.
func (a *boardApp) restartRefusedOf(identity string) *refusedRestart {
	refused := a.refusedRestarts[identity]
	if refused != nil && refused.seen != a.restartSeen(identity) {
		delete(a.refusedRestarts, identity)
		return nil
	}
	return refused
}

// readRestartRefusal opens the refusal that the selected row shows. Once read
// it leaves the row, and the key opens Edit again.
func (a *boardApp) readRestartRefusal() bool {
	selected := a.workspace.Selected
	if selected == nil || selected.Kind != TargetMember || a.newMember != nil {
		return false
	}
	refused := a.restartRefusedOf(selected.Identity)
	if refused == nil {
		return false
	}
	delete(a.refusedRestarts, selected.Identity)
	a.showRestartResult("Restart agent · "+refused.name, refusedLine(refused.err))
	return true
}
