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

// closeRequest is close_member::Request.
type closeRequest struct {
	identity, expectedName string
	deleteOnly             bool
	paneReason             *string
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
	jumpSlot := -1
	for index, act := range acts {
		if act == actJump {
			jumpSlot = index
		}
	}
	draft.review = drawnFocus(draft.review, acts, buttons)
	var input tui.DialogInput
	switch {
	case key != nil && key.Code == tui.CharKey('z') && key.Modifiers == tui.KeyModNone && jumpSlot >= 0 && buttons[jumpSlot].IsEnabled():
		input = tui.DialogInput{Kind: tui.DialogInputChoose, Index: jumpSlot}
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
	case chosen == actJump:
		// Jumping to a pane joins with Talk's agent references.
	case chosen == actDeleteIdentity:
		a.closeMemberSubmit(true)
	case chosen == actDelete && squad:
		a.deleteSquadSubmit()
	case chosen == actDelete:
		a.closeMemberSubmit(false)
	case input.Kind == tui.DialogInputMoved:
	case key != nil:
		draft.scroll.Input(tui.Event{Kind: tui.EventKey, Key: *key})
	}
}

// closeMemberSubmit stops and deletes the reviewed member, or after a
// refusal deletes the identity only; only a painted action applies.
func (a *boardApp) closeMemberSubmit(deleteOnly bool) {
	draft := a.form
	if draft == nil || draft.kind != kindRemoveMember || draft.close == nil {
		return
	}
	close := draft.close
	wanted := actDelete
	if deleteOnly {
		wanted = actDeleteIdentity
	}
	painted := false
	for index, act := range close.painted {
		painted = painted || act == wanted && index < len(close.hits.Buttons) && close.hits.Buttons[index] != nil
	}
	if !painted {
		return
	}
	if !sameViewer(close.viewer, a.viewer()) {
		a.say("The viewer changed; close and reopen this review.")
		return
	}
	refused := close.result != nil && close.result.kind == "refused"
	if deleteOnly && !refused || !deleteOnly && draft.stage != stageReview || draft.member == nil {
		return
	}
	request := closeRequest{identity: draft.member.ID, expectedName: draft.member.Name, deleteOnly: deleteOnly}
	if refused {
		request.paneReason = close.result.paneReason
	}
	draft.stage = stagePending
	draft.invalidate()
	a.submit("Applying workspace operation…", func(core *Core) func(a *boardApp) {
		outcome := applyClose(core, request)
		return func(a *boardApp) { a.finishedCloseMember(request, outcome) }
	})
}

// closeStopWithin outlasts Core's whole stop: the quit, TERM and KILL with
// their waits. An earlier end would cut Core off between two of them and leave
// an agent that nobody stops.
const closeStopWithin = 60 * time.Second

// applyClose is close_member::Request::run: Core's verified stop, then its
// guarded remove; a conflict or a missing member is "changed".
func applyClose(core *Core, request closeRequest) closeOutcome {
	invalid := newError("SQUAD_CLOSE_INVALID", "Core did not return a matching lifecycle result; the outcome is unknown. Nothing is retried.")
	paneReason := request.paneReason
	if !request.deleteOnly {
		value, err := core.APIWithin("identity.stop", Obj("identityId", request.identity, "expectedName", request.expectedName, "close", true), closeStopWithin)
		changed := false
		if err == nil {
			err = func() *SquadError {
				if Path(value, "identityId") != request.identity {
					return invalid
				}
				outcome, _ := Str(Path(value, "outcome"))
				switch outcome {
				case "conflict", "not-found":
					changed = true
					return nil
				case "stopped", "already-ended", "not-running":
				default:
					return invalid
				}
				if Path(value, "name") != request.expectedName {
					return invalid
				}
				pane, hasPane := Str(Path(value, "pane"))
				object, _ := value.(*Object)
				present := object != nil && object.Has("pane")
				switch {
				case hasPane && pane == "kept":
					reason, _ := Str(Path(value, "paneReason"))
					if reason == "" {
						return invalid
					}
					paneReason = &reason
				case hasPane && (pane == "closed" || pane == "gone"):
				case !present && outcome != "stopped":
				default:
					return invalid
				}
				return nil
			}()
		}
		switch {
		case err != nil:
			return closeOutcome{kind: "refused", step: closeStepStop, err: err, paneReason: paneReason}
		case changed:
			return closeOutcome{kind: "changed", paneReason: paneReason}
		}
	}
	value, err := core.API("identity.remove", Obj("identityId", request.identity, "expectedName", request.expectedName))
	removed := false
	if err == nil {
		switch outcome, _ := Str(Path(value, "outcome")); {
		case Path(value, "identityId") != request.identity:
			err = invalid
		case outcome == "removed" && Path(value, "name") == request.expectedName:
			removed = true
		case outcome == "conflict", outcome == "not-found":
		default:
			err = invalid
		}
	}
	switch {
	case err != nil:
		return closeOutcome{kind: "refused", step: closeStepDelete, err: err, paneReason: paneReason}
	case removed:
		return closeOutcome{kind: "removed", paneReason: paneReason}
	}
	return closeOutcome{kind: "changed", paneReason: paneReason}
}

// finishedCloseMember takes the outcome for the request still pending.
func (a *boardApp) finishedCloseMember(request closeRequest, outcome closeOutcome) {
	draft := a.form
	if draft == nil || draft.kind != kindRemoveMember || draft.stage != stagePending || draft.close == nil || draft.member == nil || draft.member.ID != request.identity {
		return
	}
	if outcome.kind == "removed" {
		message := "Closed and deleted " + request.expectedName
		if request.deleteOnly {
			message = "Deleted identity " + request.expectedName
		}
		if outcome.paneReason != nil {
			message += " · Pane left open: " + *outcome.paneReason
		}
		a.form = nil
		a.notice = &boardNotice{text: safe(message)}
		return
	}
	draft.stage, draft.result = stageResult, ""
	draft.close.result = &outcome
	draft.review = reviewStart(kindRemoveMember, false)
	// After a refusal Enter stays harmless: the cursor starts on Cancel.
	draft.review.Focus = tui.Focus{Kind: tui.FocusButtons, Index: max(len(closeActions(draft, true, false))-1, 0)}
	draft.invalidate()
	draft.scroll = tui.ScrollState{}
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
