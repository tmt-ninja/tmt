package ops

import (
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A workspace operation's outcome (app/workspace.rs finished_workspace): a
// lead change that would move other leads' rights becomes a second Cancel-first
// review; anything else is the form's result, kept per item.

// membershipNotApplied: membership errors Core proves left nothing applied.
func membershipNotApplied(code string) bool {
	switch code {
	case "ROOM_REVISION_CONFLICT", "SQUAD_ALREADY_EXISTS", "SQUAD_NAME_INVALID", "SQUAD_ALREADY_MEMBER", "SQUAD_NOT_MEMBER", "NAME_NOT_FOUND", "IDENTITY_NAME_CONFLICT", "ORCH_NOT_PERMITTED", "SQUAD_LEADS_PREVIEW_CHANGED":
		return true
	}
	return false
}

// Only the board's result needs the follow-up observation. Keep the original
// completion flag, per-step results and any Core refusal intact.
func applyBoardMembership(core *Core, op *workspaceOperation, leads *LeadsPreview) (Outcome, *SquadError) {
	config, err := LoadConfig(core)
	if err != nil {
		return Outcome{}, err
	}
	outcome, err := applyWorkspace(core, config, op, leads)
	if outcome.Complete || err != nil && (err.Cancelled || membershipNotApplied(err.Code)) {
		return outcome, err
	}
	if checked := membershipAfterFailure(core, op); checked != "" {
		if outcome.Document == nil {
			outcome.Document = Obj()
		}
		outcome.Document.Set("observedMembership", checked)
	}
	return outcome, err
}

// Read both links in one snapshot after an interrupted change. Membership
// alone cannot confirm the timers, lead rights or metadata that go with it.
func membershipAfterFailure(core *Core, op *workspaceOperation) string {
	switch op.kind {
	case "add", "remove", "assign":
	default:
		return ""
	}
	if op.room == nil || op.member == nil || !uuidLike(*op.member) {
		return ""
	}
	listed, failure := core.APIWithin("board.rooms", Obj(), 3*time.Second)
	if failure != nil {
		return "Could not check squad membership."
	}
	rooms, _ := Arr(Path(listed, "rooms"))
	describe := func(target *roomTarget) string {
		unknown := singleLine(target.name) + " (not confirmed)"
		var match any
		for _, room := range rooms {
			if Path(room, "id") == target.id {
				if match != nil {
					return unknown
				}
				match = room
			}
		}
		full, _ := Str(Path(match, "name"))
		name, ok := strings.CutPrefix(full, roomName(""))
		if !ok || !validSquadName(name) || !roomAdmitted(Squad{Name: name, RoomID: target.id}, match) {
			return unknown
		}
		ids, _ := Arr(Path(match, "memberIds"))
		if slices.Contains(ids, any(*op.member)) {
			return "in " + name
		}
		return "outside " + name
	}
	state := describe(op.room)
	if op.source != nil && op.source.id != op.room.id {
		state = describe(op.source) + " · " + state
	}
	return "Now " + state + "."
}

func observedMembershipText(document any, err *SquadError) string {
	checked, ok := Str(Path(document, "observedMembership"))
	if !ok {
		return ""
	}
	reason := "Some steps could not be confirmed."
	if err != nil {
		reason = err.Message
	} else if failure, ok := Str(Path(document, "failed", "error", "message")); ok {
		reason = failure
	}
	return checked + " " + reason
}

// operationResultLines are the per-item facts in a document.
func operationResultLines(document any) []string {
	var lines []string
	var collect func(value any)
	collect = func(value any) {
		object, ok := value.(*Object)
		if !ok {
			return
		}
		results, _ := Arr(object.Get("results"))
		for _, item := range results {
			name, ok := Str(Path(item, "name"))
			if !ok {
				if name, ok = Str(Path(item, "id")); !ok {
					name = "item"
				}
			}
			if failure := Path(item, "error"); failure != nil {
				code, ok := Str(Path(failure, "code"))
				if !ok {
					code = "error"
				}
				message, ok := Str(Path(failure, "message"))
				if !ok {
					message = "not confirmed"
				}
				lines = append(lines, "Unknown or not applied: "+name+" · "+code+": "+message)
			} else {
				lines = append(lines, "Applied: "+name)
			}
		}
		for _, key := range object.Keys() {
			if key != "results" {
				collect(object.Get(key))
			}
		}
	}
	collect(document)
	return lines
}

func operationResults(document any) string {
	if lines := operationResultLines(document); len(lines) > 0 {
		return strings.Join(lines, "\n")
	}
	return ""
}

// appliedText says in words what a finished change did.
func (a *boardApp) appliedText(document any) string {
	if member, ok := Str(Path(document, "alreadyMember")); ok {
		squad, _ := Str(Path(document, "squad"))
		return singleLine(member) + " is already in " + singleLine(squad) + "."
	}
	done := "Done."
	if a.form == nil || a.form.operation == nil || a.form.operation.membership == nil {
		return done
	}
	op := a.form.operation.membership
	name := func(id string) string {
		if member := a.form.identities[id]; member != nil {
			return singleLine(member.Name)
		}
		return "The agent"
	}
	switch op.kind {
	case "create":
		done = "Squad " + op.name + " is ready"
		if op.member != nil {
			done += ", led by " + name(*op.member)
		}
		done += "."
	case "add":
		done = name(*op.member) + " is in " + op.room.name + " now."
	case "remove":
		done = name(*op.member) + " left " + op.room.name + " and keeps running."
	case "rename-squad":
		done = op.room.name + " is " + op.name + " now."
	}
	if note := savedNote(document); note != "" {
		done += "\n" + note
	}
	return done
}

// finishedWorkspace takes a membership operation's outcome for the form.
func (a *boardApp) finishedWorkspace(document any, complete bool, err *SquadError) {
	if a.form != nil && a.form.kind == kindDeleteSquad {
		a.finishedDeleteSquad(document, err)
		return
	}
	leads := Path(document, "coreLeads")
	// Reopen only a standalone lead change. A squad created before
	// its lead changed must still report that partial result.
	leadReview := a.form != nil && a.form.kind == kindLead && Path(document, "changed") == false && Path(document, "created") == nil
	if err == nil && (complete || leadReview) && Path(leads, "status") == "preview" {
		preview, previewErr := leadsPreviewFrom(leads)
		if previewErr == nil && a.form != nil && a.form.stage == stagePending && a.form.operation != nil {
			draft := a.form
			draft.operation = &workspaceChange{membership: draft.operation.membership, leads: preview}
			draft.stage, draft.reopened = stageReview, false
			draft.review.Focus = reviewCancel(draft.reopened)
			draft.invalidate()
			draft.scroll = tui.ScrollState{}
			a.say("Nothing has changed yet. Other leads would change too.")
			return
		}
	}
	var message string
	said, answered := Str(Path(leads, "message"))
	who, named := Str(Path(document, "lead", "name"))
	squad, _ := Str(Path(document, "squad"))
	checked := observedMembershipText(document, err)
	switch {
	case checked != "":
		a.refreshWanted = true
		message = checked
		if results := operationResults(document); results != "" {
			message += "\n" + results
		}
		if repair, ok := Str(Path(document, "repair")); ok {
			message += "\n" + repair
		}
	case err == nil && answered && Path(document, "changed") == true && complete:
		message = squad + " has no lead."
		if named {
			message = who + " leads " + squad + "."
		}
		message += "\n" + said
		if note := savedNote(document); note != "" {
			message += "\n" + note
		}
	case err == nil && answered && !complete && Path(document, "created") == nil:
		message = said
	case err == nil && complete:
		message = a.appliedText(document)
	case err == nil:
		repair := ""
		if text, ok := Str(Path(document, "repair")); ok {
			repair = " Repair explicitly: " + text
		}
		failure, ok := Str(Path(document, "failed", "error", "message"))
		if !ok {
			failure = "Some requested steps were not confirmed; inspect the refreshed membership before another operation."
		}
		message = "Partially applied or unknown: " + failure + "." + repair + " Nothing is retried automatically."
		if results := operationResults(document); results != "" {
			message += "\n" + results
		}
	default:
		status := "Unknown"
		if membershipNotApplied(err.Code) {
			status = "Not applied"
		}
		message = status + ": " + strings.TrimSuffix(err.Message, ".") + ". Close and refresh before another operation; nothing is retried automatically."
	}
	a.say(message)
	draft := a.form
	if draft == nil || draft.kind == kindRenameMember {
		return
	}
	draft.stage, draft.result = stageResult, message
	draft.invalidate()
	draft.scroll = tui.ScrollState{}
}
