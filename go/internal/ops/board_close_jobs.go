package ops

import (
	"slices"
	"sync"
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
	asked                  *askedAgent
	// seen is what Core named as it asked about the programs in the member's
	// shell, which the person lets end.
	seen any
	// programs are what the refusal named behind a terminal that does not answer.
	programs []string
	// terminal is the terminal as the dialog showed it.
	terminal *closeTerminal
}

// askedAgent is the agent that a person's delete is for. The first try finds it;
// Stop it now, chosen while that try still waits, is for the same one.
type askedAgent struct {
	mu    sync.Mutex
	agent *closeAgent
}

// find returns the known agent, or keeps the one that look finds.
func (q *askedAgent) find(look func() (*closeAgent, *closeOutcome)) (*closeAgent, *closeOutcome) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.agent != nil {
		return q.agent, nil
	}
	agent, ended := look()
	if ended == nil {
		q.agent = agent
	}
	return agent, ended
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
	asked  *askedAgent
	// seen is the member's state at the refusal, which leaves the row once the
	// member is used again.
	seen string
}

// memberSeen is what a use of the member changes.
func (a *boardApp) memberSeen(identity string) string {
	agent := a.references.agents[identity]
	return Encode(Obj("runtime", runtimeObservation(agent.parameters), "activity", Path(agent.parameters, "session", "activity"),
		"operation", Path(agent.parameters, "operation", "id")))
}

// deletionShown is the deletion as the operation that the row shows.
func (a *boardApp) deletionShown(identity string) *memberOperation {
	deletion := a.deletions[identity]
	switch {
	case deletion == nil:
		return nil
	case deletion.dialog.result == nil || deletion.dialog.result.kind == "removed":
		return &memberOperation{kind: "delete", state: "stopping"}
	case deletion.dialog.result.err != nil && deletion.tries == 0:
		if deletion.seen != a.memberSeen(identity) {
			delete(a.deletions, identity)
			return nil
		}
		reason := deletion.dialog.result.err.Message
		if deletion.dialog.result.unknown {
			reason = "TMT does not know whether it stopped."
		}
		return &memberOperation{kind: "delete", state: "failed", reason: reason}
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
	request := closeRequest{identity: draft.member.ID, expectedName: draft.member.Name, act: act, asked: &askedAgent{}}
	if known := a.deletions[request.identity]; known != nil {
		request.asked = known.asked
	}
	if dialog.result != nil {
		if dialog.result.agent != nil { // What the dialog named.
			request.asked = &askedAgent{agent: dialog.result.agent}
		}
		request.terminal = dialog.result.terminal
		if act == actEnd {
			request.seen = dialog.result.err.Seen
		} else if dialog.result.err != nil {
			request.programs = dialog.result.err.Programs
		}
	}
	if a.deletions == nil {
		a.deletions = map[string]*memberDeletion{}
	}
	deletion := a.deletions[request.identity]
	if deletion == nil {
		deletion = &memberDeletion{member: *draft.member, dialog: closeDialog{viewer: dialog.viewer}}
		a.deletions[request.identity] = deletion
	}
	deletion.request, deletion.asked, deletion.dialog.result = request, request.asked, nil
	deletion.dialog.now = deletion.dialog.now || act == actStopNow
	deletion.dialog.closed = deletion.dialog.closed || act == actCloseTerminal
	deletion.tries++
	a.form = nil
	a.jobs = append(a.jobs, AsideJob(func(core *Core) BoardEvent {
		outcome := applyClose(core, request)
		return BoardEvent{apply: func(a *boardApp) { a.finishedCloseMember(request, outcome) }}
	}))
}

// closeTerminal is a member's built-in terminal at a refusal.
type closeTerminal struct {
	// silent: its supervisor does not answer, so it cannot close by itself.
	silent bool
	// seen is what runs there, for the person's yes to its end.
	seen any
	// running names the programs.
	running []string
}

// lookAtTerminal is nil when Core cannot tell what runs in the terminal. Then
// nothing may end it.
func lookAtTerminal(core *Core, identity string) *closeTerminal {
	value, err := core.API("terminal.reset", Obj("identityId", identity, "check", true))
	if err != nil || Path(value, "identityId") != identity {
		return nil
	}
	silent, _ := Path(value, "silent").(bool)
	terminal := &closeTerminal{silent: silent, seen: Path(value, "seen")}
	running, _ := Arr(Path(value, "running"))
	for _, program := range running {
		if name, ok := program.(string); ok {
			terminal.running = append(terminal.running, name)
		}
	}
	if seen, _ := Arr(terminal.seen); silent && len(seen) == 0 {
		return nil
	}
	return terminal
}

// endSilentTerminal ends the terminal that the person saw, and what ran there
// then. Core refuses when something else runs there now.
func endSilentTerminal(core *Core, request closeRequest) *SquadError {
	_, err := core.APIWithin("terminal.reset", Obj("identityId", request.identity, "silent", true, "seen", request.terminal.seen), closeStopWithin)
	return err
}

// closeStopWithin outlasts Core's whole stop: the quit, TERM and KILL with
// their waits. An earlier end would cut Core off between two of them and leave
// an agent that nobody stops.
const closeStopWithin = 60 * time.Second

// applyClose asks Core for one try. A stop looks first which agent the member
// has, unless that is known, and is only for that one. identity.stop with remove stops it and removes
// the member in one call, so a board that closes in between leaves no member
// that is only stopped. A refusal names the agent that may still run.
func applyClose(core *Core, request closeRequest) closeOutcome {
	target := func() *Object { return Obj("identityId", request.identity, "expectedName", request.expectedName) }
	refused := func(err *SquadError, agent *closeAgent) closeOutcome {
		if err.Code == "IDENTITY_CONFLICT" { // Another agent is another question.
			return closeOutcome{kind: "changed"}
		}
		outcome := closeOutcome{kind: "refused", err: err, agent: readCloseAgent(err.Agent), proven: err.Code == "PROCESS_ERROR"}
		switch err.Code {
		case "PROCESS_ERROR", "RUNTIME_CONFLICT", "RESUME_UNAVAILABLE", "RESUME_UNSUPPORTED", "AGENT_RUNNING", "MEMBER_STARTING", "HUMAN_REQUIRED", "SQUAD_CORE_TOO_OLD":
		default:
			outcome.unknown = true
		}
		if outcome.agent == nil && err.Code != "HUMAN_REQUIRED" && err.Code != "MEMBER_STARTING" {
			outcome.agent = agent
		}
		if outcome.agent != nil && outcome.agent.host == "pty" {
			// What cannot be read, no stop can end; see closeTerminal.
			outcome.terminal = lookAtTerminal(core, request.identity)
			if shown := err.Programs; len(shown) != 0 && outcome.terminal != nil && !slices.Equal(shown, outcome.terminal.running) {
				outcome.terminal = nil // The dialog names other programs than would end.
			}
			outcome.proven = outcome.proven && outcome.terminal != nil
		}
		if request.act == actCloseTerminal && len(request.programs) != 0 && len(err.Programs) == 0 {
			err.Programs = request.programs // The terminal did not close: they, or what came after them, still run.
			if outcome.terminal != nil && len(outcome.terminal.running) != 0 {
				err.Programs = outcome.terminal.running
			}
		}
		return outcome
	}
	changed := func(value any) bool {
		kind, _ := Str(Path(value, "outcome"))
		return Path(value, "identityId") == request.identity && (kind == "conflict" || kind == "not-found")
	}
	invalid := newError("SQUAD_CLOSE_INVALID", "TMT gave no matching answer.")

	operation, input := "identity.stop", target()
	agent, ended := request.asked.find(func() (*closeAgent, *closeOutcome) {
		look := target()
		look.Set("close", true)
		look.Set("check", true)
		value, err := core.API(operation, look)
		var outcome closeOutcome
		switch {
		case err != nil && err.Code == "API_INPUT_INVALID":
			// This Core does not know the look, so no try can work before an update.
			outcome = refused(hintedError("SQUAD_CORE_TOO_OLD", "tmt is too old for this delete.", " ", "Run: tmt upgrade"), nil)
		case err != nil:
			outcome = refused(err, nil)
		case changed(value):
			outcome.kind = "changed"
		case Path(value, "identityId") != request.identity:
			outcome = refused(invalid, nil)
		default:
			return readCloseAgent(Path(value, "agent")), nil
		}
		return nil, &outcome
	})
	if ended != nil {
		return *ended
	}
	switch request.act {
	case actCloseTerminal, actAnyway:
		anyway := Obj("bindingId", agent.binding, "process", agent.process, "processStart", agent.start)
		if request.act == actCloseTerminal {
			anyway.Set("close", true)
		}
		operation = "identity.remove"
		input.Set("anyway", anyway)
		if request.act == actCloseTerminal && request.terminal != nil && request.terminal.silent {
			if err := endSilentTerminal(core, request); err != nil {
				outcome := refused(err, agent)
				outcome.unknown = false // The member is there, and each choice looks again.
				return outcome
			}
		}
	default:
		input.Set("close", true)
		input.Set("remove", true)
		if agent == nil {
			break // Nothing runs; what is left is the remove.
		}
		input.Set("agent", agent.document())
		if request.act == actStopNow {
			input.Set("now", true)
		}
		if request.seen != nil {
			input.Set("seen", request.seen)
		}
	}
	value, err := core.APIWithin(operation, input, closeStopWithin)
	if err != nil {
		return refused(err, agent)
	}
	if changed(value) {
		return closeOutcome{kind: "changed"}
	}
	if kind, _ := Str(Path(value, "outcome")); kind != "removed" || Path(value, "identityId") != request.identity || Path(value, "name") != request.expectedName {
		return refused(invalid, agent)
	}
	outcome := closeOutcome{kind: "removed", agent: readCloseAgent(Path(value, "agent"))}
	if pane, _ := Str(Path(value, "pane")); pane == "kept" {
		reason, _ := Str(Path(value, "paneReason"))
		outcome.paneReason = &reason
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
			notice = &boardNotice{wide: true, text: "Removed " + request.expectedName + ". " + stillRuns("Its agent", outcome.agent, request.programs) + "."}
		case outcome.paneReason != nil:
			notice.text += " · its pane is still open"
		}
		notice.text = safe(notice.text)
		a.notice = notice
		return
	case deletion.tries > 0:
		return // The other try decides.
	}
	if outcome.kind == "changed" || outcome.err != nil && outcome.err.Code == "MEMBER_STARTING" {
		deletion.asked = &askedAgent{} // The next try is for the agent it finds then.
	}
	if outcome.err != nil && outcome.err.Code == "TERMINAL_CHANGED" {
		deletion.dialog.closed = false // Something else runs there now: ask again.
	}
	deletion.dialog.result, deletion.seen = &outcome, a.memberSeen(request.identity)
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
