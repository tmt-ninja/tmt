package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Close and delete dialog's keys and requests (workspace/close_member
// close_member_event, close_member_submit, Request::apply and
// finished_close_member; delete_squad.rs delete_squad_submit).

func (a *boardApp) viewer() *string {
	if a.view == nil || a.view.me == nil {
		return nil
	}
	me := *a.view.me
	return &me
}

func sameViewer(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// closeRequest is one try at a delete: an ordinary one, or act, the way out
// that the person chose for exactly this agent.
type closeRequest struct {
	identity, expectedName string
	act                    closeAct
	agent                  *closeAgent
}

// memberDeletion is a delete that this board carries out, or that was refused.
// Its member's row shows it; the dialog may be closed meanwhile.
type memberDeletion struct {
	request closeRequest
	member  OpsMember
	// tries counts the requests that still run: Stop it now joins a stop that
	// waits, and both end with the same agent.
	tries  int
	dialog closeDialog
}

// deletionShown is the deletion as the operation that the row shows.
func (a *boardApp) deletionShown(identity string) *memberOperation {
	deletion := a.deletions[identity]
	switch {
	case deletion == nil:
		return nil
	case deletion.dialog.result == nil || deletion.dialog.result.kind == "removed":
		return &memberOperation{kind: "delete", state: "stopping"}
	case deletion.dialog.result.err != nil:
		return &memberOperation{kind: "delete", state: "failed", reason: deletion.dialog.result.err.Message}
	}
	return nil
}

// reopenDeletion shows a member's running or refused delete instead of a new
// question.
func (a *boardApp) reopenDeletion(identity string) bool {
	deletion := a.deletions[identity]
	if deletion == nil {
		return false
	}
	dialog, member := deletion.dialog, deletion.member
	dialog.painted, dialog.hits = nil, tui.DialogHits{}
	draft := &workspaceDraft{kind: kindRemoveMember, member: &member, shown: true, stage: stageResult, close: &dialog}
	if dialog.result == nil || dialog.result.kind == "removed" {
		draft.stage = stagePending
	}
	draft.review = tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons, Index: len(closeActions(draft, false)) - 1}}
	a.form = draft
	return true
}

// closeMemberEvent is one key or press for the Close and delete dialog.
func (a *boardApp) closeMemberEvent(key *tui.KeyEvent, mouse *tui.MouseEvent) {
	draft := a.form
	close := draft.close
	acts, hits := close.painted, close.hits
	buttons := make([]tui.Button, len(acts))
	for index := range acts {
		buttons[index] = tui.SecondaryButton("").WithEnabled(index < len(hits.Buttons) && hits.Buttons[index] != nil)
	}
	draft.review = drawnFocus(draft.review, acts, buttons)
	var input tui.DialogInput
	switch {
	case key != nil:
		input = agentDialogKey(&draft.review, tui.DialogConfirm, *key, nil, buttons, -1)
	default:
		input = draft.review.Mouse(*mouse, hits, buttons)
	}
	chosen := closeAct(-1)
	if input.Kind == tui.DialogInputChoose && input.Index < len(acts) {
		chosen = acts[input.Index]
	}
	squad := close.squad != nil
	switch {
	case input.Kind == tui.DialogInputCancel, chosen == actCancel, chosen == actClose:
		a.workspaceClose()
	case chosen == actDelete && squad:
		a.deleteSquadSubmit()
	case chosen >= actDelete && chosen.deletes():
		a.closeMemberSubmit(chosen)
	case input.Kind == tui.DialogInputMoved:
	case key != nil:
		draft.scroll.Input(tui.Event{Kind: tui.EventKey, Key: *key})
	}
}

// closeMemberSubmit begins the painted action act for the reviewed member. The
// dialog closes: the row shows the rest, and the board stays usable.
func (a *boardApp) closeMemberSubmit(act closeAct) {
	draft := a.form
	if draft == nil || draft.kind != kindRemoveMember || draft.close == nil || draft.member == nil {
		return
	}
	dialog := draft.close
	painted := false
	for index, shown := range dialog.painted {
		painted = painted || shown == act && index < len(dialog.hits.Buttons) && dialog.hits.Buttons[index] != nil
	}
	if !painted || (act == actDelete) != (draft.stage == stageReview) {
		return
	}
	if !sameViewer(dialog.viewer, a.viewer()) {
		a.say("The viewer changed; close and reopen this review.")
		return
	}
	request := closeRequest{identity: draft.member.ID, expectedName: draft.member.Name, act: act}
	if dialog.result != nil {
		request.agent = dialog.result.agent
	}
	if a.deletions == nil {
		a.deletions = map[string]*memberDeletion{}
	}
	deletion := a.deletions[request.identity]
	if deletion == nil {
		deletion = &memberDeletion{member: *draft.member, dialog: closeDialog{viewer: dialog.viewer}}
		a.deletions[request.identity] = deletion
	}
	deletion.request, deletion.dialog.result = request, nil
	deletion.dialog.now = deletion.dialog.now || act == actStopNow
	deletion.dialog.closed = deletion.dialog.closed || act == actCloseTerminal
	deletion.tries++
	a.form = nil
	a.jobs = append(a.jobs, AsideJob(func(core *Core) BoardEvent {
		outcome := applyClose(core, request)
		return BoardEvent{apply: func(a *boardApp) { a.finishedCloseMember(request, outcome) }}
	}))
}

// closeStopWithin outlasts Core's whole stop: the quit, TERM and KILL with
// their waits. An earlier end would cut Core off between two of them and leave
// an agent that nobody stops.
const closeStopWithin = 60 * time.Second

// applyClose is Core's verified stop, then its guarded remove, which decides:
// it also takes out a member whose agent ended although the stop could not say
// so, and otherwise names the agent that may still run.
func applyClose(core *Core, request closeRequest) closeOutcome {
	invalid := newError("SQUAD_CLOSE_INVALID", "Core did not return a matching result, so the outcome is unknown.")
	target := func(extra ...any) *Object {
		return Obj(append([]any{"identityId", request.identity, "expectedName", request.expectedName}, extra...)...)
	}
	outcome := closeOutcome{kind: "refused"}
	var stopErr *SquadError
	remove := target()
	switch request.act {
	case actDelete, actStopNow:
		stop := target("close", true)
		if request.act == actStopNow {
			stop.Set("now", true)
		}
		var value any
		if value, stopErr = core.APIWithin("identity.stop", stop, closeStopWithin); stopErr == nil {
			if Path(value, "identityId") != request.identity {
				return closeOutcome{kind: "refused", err: invalid}
			}
			if pane, _ := Str(Path(value, "pane")); pane == "kept" {
				reason, _ := Str(Path(value, "paneReason"))
				outcome.paneReason = &reason
			}
		}
	default:
		anyway := Obj("bindingId", request.agent.binding, "process", request.agent.process)
		if request.act == actCloseTerminal {
			anyway.Set("close", true)
		}
		remove.Set("anyway", anyway)
	}
	value, err := core.APIWithin("identity.remove", remove, closeStopWithin)
	if err != nil {
		outcome.err, outcome.agent = err, readCloseAgent(err.Agent)
		if stopErr != nil {
			// The stop knows why the agent did not end.
			outcome.err, outcome.proven = stopErr, stopErr.Code == "PROCESS_ERROR"
		}
		return outcome
	}
	switch kind, _ := Str(Path(value, "outcome")); {
	case Path(value, "identityId") != request.identity:
		outcome.err = invalid
	case kind == "removed" && Path(value, "name") == request.expectedName:
		outcome.kind, outcome.agent = "removed", readCloseAgent(Path(value, "agent"))
	case kind == "conflict", kind == "not-found":
		outcome.kind = "changed"
	default:
		outcome.err = invalid
	}
	return outcome
}

// finishedCloseMember takes the outcome of one try. A refusal opens its dialog
// only where it takes no key from something else.
func (a *boardApp) finishedCloseMember(request closeRequest, outcome closeOutcome) {
	deletion := a.deletions[request.identity]
	if deletion == nil {
		return
	}
	deletion.tries--
	shown := a.form != nil && a.form.shown && a.form.kind == kindRemoveMember && a.form.member != nil && a.form.member.ID == request.identity
	if done := deletion.dialog.result; done != nil && done.kind == "removed" {
		return
	}
	switch {
	case outcome.kind == "removed":
		deletion.dialog.result = &outcome
		if shown {
			a.form = nil
		}
		notice := &boardNotice{text: "Deleted " + request.expectedName}
		switch {
		case outcome.agent != nil:
			notice = &boardNotice{wide: true, text: request.expectedName + " was removed. Its agent may still run in " + outcome.agent.place() + "; TMT no longer controls it."}
		case outcome.paneReason != nil:
			notice.text += " · its pane is still open"
		}
		notice.text = safe(notice.text)
		a.notice = notice
		return
	case deletion.tries > 0:
		return // The other try decides.
	}
	deletion.dialog.result = &outcome
	switch {
	case shown, (a.form == nil || !a.form.shown && a.form.stage != stagePending) && a.input == nil && a.focus == 0:
		a.reopenDeletion(request.identity)
	default:
		a.notice = &boardNotice{failed: true, text: safe(request.expectedName + " is not deleted")}
	}
}

// deleteSquadSubmit deletes the reviewed squad and ends its lead's rights.
func (a *boardApp) deleteSquadSubmit() {
	draft := a.form
	if draft == nil || draft.kind != kindDeleteSquad || draft.stage != stageReview || draft.close == nil || draft.close.squad == nil ||
		!sameViewer(draft.close.viewer, a.viewer()) {
		return
	}
	squad := draft.close.squad
	if squad.lead && (squad.publication == nil || squad.publicationErr != nil) {
		return
	}
	publication := squad.publication
	members := make([]string, len(squad.members))
	for index, member := range squad.members {
		members[index] = member[0]
	}
	op := &workspaceOperation{kind: "delete-squad", room: &squad.room, members: members}
	draft.stage = stagePending
	draft.invalidate()
	a.submit("Applying workspace operation…", func(core *Core) func(a *boardApp) {
		outcome, err := applyWorkspace(core, nil, op, publication)
		return func(a *boardApp) {
			if err != nil {
				a.finishedWorkspace(nil, false, err)
				return
			}
			a.finishedWorkspace(outcome.Document, outcome.Complete, nil)
		}
	})
}

// previewAfterDelete is whose rights end with the reviewed squad.
func previewAfterDelete(core *Core, room roomTarget) (*LeadsPreview, *SquadError) {
	squad, err := room.admit(core)
	if err != nil {
		return nil, err
	}
	plan, err := planDelete(core, squad)
	if err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, roomChanged("The squad has no lead any more. Close this and look again.")
	}
	return plan.preview, nil
}
