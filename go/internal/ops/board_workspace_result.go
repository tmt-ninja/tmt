package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A workspace operation's outcome (app/workspace.rs finished_workspace): a
// lead change that Core offers to publish becomes its own Cancel-first
// review; anything else is the form's result, kept per item.

// membershipNotApplied: membership errors Core proves left nothing applied.
func membershipNotApplied(code string) bool {
	switch code {
	case "ROOM_REVISION_CONFLICT", "SQUAD_ALREADY_EXISTS", "SQUAD_NAME_INVALID", "SQUAD_IDENTITY_NOT_SAVED", "SQUAD_ALREADY_MEMBER", "SQUAD_NOT_MEMBER", "NAME_NOT_FOUND", "IDENTITY_NAME_CONFLICT":
		return true
	}
	return false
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
	if saved, ok := Str(Path(document, "saved")); ok {
		done += "\nTMT saved " + singleLine(saved) + ", so it stays the lead after its pane closes."
	}
	return done
}

// finishedWorkspace takes a membership operation's outcome for the form.
func (a *boardApp) finishedWorkspace(document any, complete bool, err *SquadError) {
	if a.form != nil && a.form.kind == kindDeleteSquad {
		a.finishedDeleteSquad(document, err)
		return
	}
	if err == nil {
		publication := Path(document, "coreLeads")
		if status, _ := Str(Path(publication, "status")); status == "preview" {
			if preview, previewErr := leadsPreviewFrom(publication); previewErr == nil && a.form != nil && a.form.stage == stagePending {
				draft := a.form
				draft.operation, draft.stage, draft.reopened = &workspaceChange{publish: preview}, stageReview, false
				draft.review.Focus = reviewCancel(draft.reopened)
				draft.invalidate()
				draft.scroll = tui.ScrollState{}
				a.say("Squad changed. Review the separate Core leads publication.")
				return
			}
		}
	}
	publicationFailed := err == nil && Path(document, "coreLeads", "status") == "failed"
	var message string
	switch published, ok := publicationMessage(Path(document, "coreLeads")); {
	case err == nil && ok:
		message = published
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
	if publicationFailed && draft.operation != nil {
		if preview := draft.operation.publish; preview != nil || draft.operation.preview != nil {
			if preview == nil {
				preview = draft.operation.preview
			}
			draft.operation = &workspaceChange{preview: preview}
			draft.review.Focus = reviewCancel(draft.reopened)
		}
	}
	draft.stage, draft.result = stageResult, message
	draft.invalidate()
	draft.scroll = tui.ScrollState{}
}
