package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Close and delete (board/workspace/close_member): Core's verified stop and
// guarded remove, never host state. The requests join with the input
// port's action lane, which hands their outcomes here.

// closeOutcome is close_member::Outcome: removed, changed or refused.
type closeOutcome struct {
	kind       string // removed, changed, refused
	err        *SquadError
	paneReason *string
	// agent may still run: a refusal asks about it, a removal leaves it.
	agent *closeAgent
	// proven: Core stopped only at the time that the agent took, so ending it
	// at once can still work.
	proven bool
	// unknown: TMT could not say whether the agent stopped or the member is gone.
	unknown bool
	// terminal is the agent's built-in terminal, when Core can tell what runs there.
	terminal *closeTerminal
}

// endsPrograms: the delete waits for a yes to the end of these programs.
func (o *closeOutcome) endsPrograms() bool {
	return o.err != nil && len(o.err.Programs) != 0 && o.err.Seen != nil
}

// stillRuns is what a delete that stops nothing leaves behind.
func stillRuns(who string, agent *closeAgent, programs []string) string {
	if len(programs) != 0 {
		return strings.Join(programs, ", ") + " may still run in its terminal"
	}
	return who + " may still run in " + agent.place()
}

// closeAgent is the agent that Core could not prove ended (identity.remove).
type closeAgent struct {
	binding, host, pane string
	process             uint64
	start               string // of the process
}

func readCloseAgent(document any) *closeAgent {
	agent := &closeAgent{}
	agent.binding, _ = Str(Path(document, "bindingId"))
	agent.host, _ = Str(Path(document, "host"))
	agent.pane, _ = Str(Path(document, "pane"))
	agent.process, _ = U64(Path(document, "process"))
	agent.start, _ = Str(Path(document, "processStart"))
	if agent.binding == "" {
		return nil
	}
	return agent
}

func (g *closeAgent) document() *Object {
	document := Obj("bindingId", g.binding, "host", g.host, "pane", g.pane)
	if g.process != 0 {
		document.Set("process", g.process)
		document.Set("processStart", g.start)
	}
	return document
}

// place is where the person finds it.
func (g *closeAgent) place() string {
	place := g.host + " pane " + g.pane
	if g.host == "pty" {
		place = "its terminal"
	}
	if g.process != 0 {
		place += " (process " + strconv.FormatUint(g.process, 10) + ")"
	}
	return place
}

// closeDialog is the Close state on a RemoveMember draft.
type closeDialog struct {
	result *closeOutcome
	// squad is set when this dialog deletes a squad rather than one member.
	squad *frozenSquad
	// viewer is who opened the review; another viewer cannot submit it.
	viewer *string
	// now and closed: ending the agent at once, or its terminal, was tried.
	now, closed bool
	// painted are the actions the last paint drew, slot for slot with hits.
	painted []closeAct
	hits    tui.DialogHits
}

type closeAct int

const (
	actDelete closeAct = iota
	// actRetry looks at the member again, then goes on with the same agent only.
	actRetry
	// actStopNow ends the agent without letting it quit first.
	actStopNow
	// actEnd also ends the programs in the member's shell.
	actEnd
	// actCloseTerminal ends what runs in a built-in terminal, with the terminal.
	actCloseTerminal
	// actAnyway takes the member out and stops nothing.
	actAnyway
	actCancel
	actClose
)

func (a closeAct) label() string {
	return [...]string{"Delete", "Try again", "Stop it now and delete", "End it and delete", "Delete and close the terminal", "Delete anyway", "Cancel", "Close"}[a]
}

func (a closeAct) hintLabel() string {
	return [...]string{"delete", "try again", "stop it now and delete", "end it and delete", "delete and close the terminal", "delete anyway", "cancel", "close"}[a]
}

func (a closeAct) deletes() bool { return a <= actAnyway }

// closeActions offers Delete only while held is false: a squad with a lead
// first shows whose rights end. After a refusal it offers only what can still
// work: never the same try again.
func closeActions(draft *workspaceDraft, held bool) []closeAct {
	result := draft.close.result
	switch {
	case draft.stage == stagePending && draft.close.squad == nil && !draft.close.now:
		return []closeAct{actStopNow, actClose}
	case draft.stage == stagePending:
		return []closeAct{actClose}
	case result != nil && result.unknown && result.agent != nil:
		return []closeAct{actRetry, actAnyway, actCancel}
	case result != nil && result.unknown:
		return []closeAct{actRetry, actCancel}
	case result != nil && result.kind == "refused" && result.agent != nil:
		switch {
		case result.endsPrograms():
			return []closeAct{actEnd, actCancel}
		case result.proven && !draft.close.now:
			return []closeAct{actStopNow, actAnyway, actCancel}
		case result.terminal != nil && !draft.close.closed:
			return []closeAct{actCloseTerminal, actAnyway, actCancel}
		}
		return []closeAct{actAnyway, actCancel}
	case result != nil && result.kind == "refused" && result.err.Code != "HUMAN_REQUIRED":
		return []closeAct{actRetry, actCancel}
	case result != nil:
		return []closeAct{actClose}
	case held:
		return []closeAct{actCancel}
	}
	return []closeAct{actDelete, actCancel}
}

func closeHint(act closeAct, choices int) string {
	if choices > 1 {
		return "⏎ " + act.hintLabel() + " · Tab / ←→ choose"
	}
	return "⏎ " + act.hintLabel()
}

type closeLine struct {
	text string
	role clistyle.Role
}

func closeText(draft *workspaceDraft) []closeLine {
	var rows []closeLine
	push := func(text string, role clistyle.Role) { rows = append(rows, closeLine{text, role}) }
	if squad := draft.close.squad; squad != nil {
		if draft.stage == stagePending {
			push("◌ Checking and applying the reviewed operation…", clistyle.RoleWaiting)
			push("Closing this dialog keeps the operation running. Nothing is retried.", clistyle.RoleMuted)
			return rows
		}
		for _, line := range squad.review() {
			push(line, clistyle.RoleText)
		}
		return rows
	}
	name := ""
	if draft.member != nil {
		name = draft.member.Name
	}
	switch result := draft.close.result; {
	case draft.stage == stagePending:
		push("◌ "+name+" is stopping, then it leaves the board.", clistyle.RoleWaiting)
		if !draft.close.now {
			push("Stop it now does not wait for it: its last turn may be lost.", clistyle.RoleMuted)
		}
	case result != nil && result.kind == "changed":
		push("✕ "+name+" changed or was removed. Nothing was deleted.", clistyle.RoleBlocked)
	case result != nil && result.endsPrograms():
		verb := " runs"
		if len(result.err.Programs) > 1 {
			verb = " run"
		}
		push("✕  "+strings.Join(result.err.Programs, ", ")+verb+" in "+name+"'s shell and will end.", clistyle.RoleBlocked)
		push("✓  Its conversation and notes are kept.", clistyle.RoleWorking)
	case result != nil:
		if result.unknown {
			push("✕ TMT does not know whether "+name+" stopped.", clistyle.RoleBlocked)
			push("Try again looks first, and never stops another agent.", clistyle.RoleText)
		} else {
			push("✕ "+name+" is not deleted.", clistyle.RoleBlocked)
			push(result.err.Message, clistyle.RoleText)
		}
		if result.agent == nil {
			break
		}
		for _, act := range closeActions(draft, false) {
			switch act {
			case actStopNow:
				push("Stop it now ends it by force: its last turn may be lost.", clistyle.RoleMuted)
			case actCloseTerminal:
				push("Closing the terminal ends all that runs in it.", clistyle.RoleMuted)
			case actAnyway:
				push("Delete anyway stops nothing: "+stillRuns("its agent", result.agent, result.err.Programs)+".", clistyle.RoleMuted)
			}
		}
	default:
		push("✕  "+name+" stops and leaves the board.", clistyle.RoleBlocked)
		push("✓  Its conversation and notes are kept.", clistyle.RoleWorking)
	}
	return rows
}

// drawnFocus keeps an enabled focused button, else Cancel or Close.
func drawnFocus(focus tui.DialogState, acts []closeAct, buttons []tui.Button) tui.DialogState {
	if index, ok := focus.Button(buttons); ok && buttons[index].IsEnabled() {
		return focus
	}
	for index, act := range acts {
		if (act == actCancel || act == actClose) && buttons[index].IsEnabled() {
			return tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons, Index: index}}
		}
	}
	return tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons}}
}

func (a *boardApp) renderCloseMember(buffer *tui.Buffer, draft *workspaceDraft, body tui.Rect) {
	look := a.look
	compact := body.Height < 8 || body.Width < 34
	if compact {
		body = buffer.Area
	}
	title := ""
	if squad := draft.close.squad; squad != nil {
		title = "Delete squad " + squad.room.name
	} else {
		title = "Delete " + draft.member.Name
	}
	content := []closeLine{{"Enlarge to review · Esc close", clistyle.RoleMuted}}
	if !compact {
		content = closeText(draft)
	}
	held := false
	if squad := draft.close.squad; !compact && draft.stage == stageReview && squad != nil && squad.lead {
		var lines []string
		switch {
		case !squad.read:
			held, lines = true, []string{"Checking who else this changes…"}
		case squad.publicationErr != nil:
			held, lines = true, []string{squad.publicationErr.Message}
		default:
			lines = strings.Split(squad.publication.Text(), "\n")
			measurement := tui.Dialog{Title: title, Kind: tui.DialogConfirm, Placement: tui.PlacementCenter,
				Buttons: []tui.Button{tui.SecondaryButton("Cancel")}}.Areas(body, [2]uint16{90, 30}, false)
			count := 0
			for _, line := range content {
				count += len(noteWrap(line.text, int(measurement.Content.Width)))
			}
			for _, line := range lines {
				count += len(noteWrap(line, int(measurement.Content.Width)))
			}
			if held = count > int(measurement.Content.Height); held {
				lines = []string{"Enlarge the board to see whose rights end, then delete."}
			}
		}
		for _, line := range lines {
			content = append(content, closeLine{line, clistyle.RoleMuted})
		}
	}
	acts := []closeAct{actCancel}
	if !compact {
		acts = closeActions(draft, held)
	}
	makeDialog := func(enabled bool) tui.Dialog {
		dialog := tui.Dialog{Title: title, Kind: tui.DialogConfirm, Placement: tui.PlacementCenter}
		for _, act := range acts {
			switch act {
			case actCancel, actClose:
				dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton(act.label()))
			default:
				dialog.Buttons = append(dialog.Buttons, tui.PrimaryButton(act.label()).WithDestructive(true).WithEnabled(enabled))
			}
		}
		return dialog
	}
	dialog := makeDialog(false)
	probe := dialog.Areas(body, [2]uint16{90, 30}, false)
	widest := ""
	if !compact {
		for _, act := range acts {
			if hint := closeHint(act, len(acts)); len([]rune(hint)) > len([]rune(widest)) {
				widest = hint
			}
		}
	}
	dialog.Hints = widest
	hintInContent := !compact && dialog.FooterWidth() > probe.Footer.Width
	if hintInContent {
		dialog.Hints = ""
	}
	width := max(clistyle.DisplayWidth(title)+2, int(dialog.FooterWidth()), clistyle.DisplayWidth(widest))
	for _, line := range content {
		width = max(width, clistyle.DisplayWidth(line.text))
	}
	width = min(width+4, 90)
	var lines []closeLine
	for _, line := range content {
		for _, wrapped := range noteWrap(safe(line.text), int(min(probe.Content.Width, uint16(max(width-4, 0))))) {
			lines = append(lines, closeLine{wrapped, line.role})
		}
	}
	rows := len(lines)
	if hintInContent {
		rows++
	}
	areas := dialog.Areas(body, [2]uint16{uint16(width), uint16(min(rows+4, 0xffff))}, false)
	readable := !compact && areas.Content.Width >= 20 && rows <= int(areas.Content.Height)
	dialog = makeDialog(readable)
	review := drawnFocus(draft.review, acts, dialog.Buttons)
	if index, ok := review.Button(dialog.Buttons); !compact && ok && dialog.Buttons[index].IsEnabled() {
		choices := 1
		if readable {
			choices = len(acts)
		}
		hint := closeHint(acts[index], choices)
		if hintInContent {
			lines = append(lines, closeLine{hint, clistyle.RoleMuted})
		} else {
			dialog.Hints = hint
		}
	}
	draft.scroll.Update(areas.Content, len(lines), nil)
	hits := dialog.Paint(areas, &review, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, draft.stage == stageReview)
	if index, ok := review.Button(dialog.Buttons); ok && index < len(acts) && dialog.Buttons[index].IsEnabled() {
		role := clistyle.RoleAccent
		if acts[index].deletes() {
			role = clistyle.RoleBlocked
		}
		a.focusButton(buffer, hits, index, role)
	}
	a.inputBand = &areas.Outer
	draft.close.painted, draft.close.hits = acts, hits
	for i := 0; i < int(areas.Content.Height) && draft.scroll.Offset()+i < len(lines); i++ {
		line := lines[draft.scroll.Offset()+i]
		tui.PaintLeft(buffer, tui.NewRect(areas.Content.X, areas.Content.Y+uint16(i), areas.Content.Width, 1), tui.StyledLine(line.text, look.role(line.role)))
	}
	if areas.Position.Height > 0 && draft.scroll.Limit() > 0 {
		tui.PaintLeft(buffer, areas.Position, tui.StyledLine("Read · "+draft.scroll.Position(), look.role(clistyle.RoleMuted)))
	}
	var controls [4]*tui.Rect
	for i, rect := range hits.Buttons {
		if i < 3 && dialog.Buttons[i].IsEnabled() {
			controls[i] = rect
		}
	}
	draft.controls = controls
}
