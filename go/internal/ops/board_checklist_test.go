package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// An Ask to update waits on its request, then reads updated once that
// request has a final from the member.
func TestChecklistAskFollowsItsRequestToTheMembersFinal(t *testing.T) {
	app, key := notesReadWith(t, boardLooks()[0].look, []ChecklistItemView{notesTodo(1)})
	app.askChecklistUpdate()
	sender := *app.view.meID
	if ask := app.notes.asks[key.member]; ask == nil || ask.sender != sender || ask.request != "" {
		t.Fatalf("the ask is sending: %+v", ask)
	}
	app.askChecklistUpdate()
	if caption := app.notes.askCaption(key.member, "worker", nowMS()); caption != "Sending…" {
		t.Fatalf("a second U sends nothing more: %q", caption)
	}
	app.finishedSend(sendCompleted{what: "Checklist update/" + key.member, to: "worker",
		outcome: sendOutcome{accepted: &accepted{request: "ask-request", disposition: dispositionSent}}})
	if !app.notes.awaitingAsk(sender, key.member) {
		t.Fatal("an accepted ask waits on its request")
	}
	app.applyFinals(finalsKey{sender, key.member}, []*Object{Obj("recipientId", key.member, "requestId", "other", "response", "no", "submittedAtMs", Num(1))}, nil)
	if !app.notes.awaitingAsk(sender, key.member) {
		t.Fatal("another request's final changes nothing")
	}
	app.applyFinals(finalsKey{sender, key.member}, []*Object{Obj("recipientId", key.member, "requestId", "ask-request", "response", "done", "submittedAtMs", Num(nowMS()-60_000))}, nil)
	if caption := app.notes.askCaption(key.member, "worker", nowMS()); !strings.HasPrefix(caption, "✓ updated ") {
		t.Fatalf("the final marks it updated: %q", caption)
	}
}

func screenOf(app *boardApp, width, height uint16) string {
	buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
	app.renderFrame(buffer)
	var lines []string
	for y := range height {
		var line strings.Builder
		for x := range width {
			line.WriteString(buffer.At(x, y).Symbol)
		}
		lines = append(lines, line.String())
	}
	return strings.Join(lines, "\n")
}

// Off the Agents tab the checklist is a modal sheet: it paints, takes keys,
// and an outside press closes it.
func TestChecklistOffTheAgentsTabIsASheet(t *testing.T) {
	app, _ := notesReadWith(t, boardLooks()[0].look, []ChecklistItemView{notesLink(1), notesTodo(2)})
	app.tab = TabActivity
	app.openNotes()
	if !app.notesModal() || !app.overlayOpen() {
		t.Fatal("the checklist opens as a sheet")
	}
	screen := screenOf(app, 120, 36)
	if !strings.Contains(screen, "Checklist · worker · 2 items") || !strings.Contains(screen, "item 2") {
		t.Fatalf("the sheet lists the items:\n%s", screen)
	}
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: 0, Row: 0})
	if app.notesOverlay != nil {
		t.Fatal("an outside press closes the sheet")
	}
}

// Completing a room item asks for the exact update, then writes it with
// the revision it was read at.
func TestRoomChecklistCompleteConfirmsTheExactItem(t *testing.T) {
	app := roomChecklistListCase(t, boardLooks()[0].look)
	c := app.roomChecklist
	pressKey(app, tui.KeyEnter, 0)
	if c.screen.kind != roomDetails || c.screen.item == nil || *c.screen.item != notesView(1, nil, false, false).Item.ID {
		t.Fatalf("Enter opens the first item's details: %+v", c.screen)
	}
	app.roomChoose(c, "complete")
	if c.screen.kind != roomConfirm || c.submit == nil || c.submit.Action.Mutation.Kind != MutationComplete || c.submit.Action.Revision != 1 {
		t.Fatalf("complete asks to confirm the exact item: %+v %+v", c.screen, c.submit)
	}
	if screen := screenOf(app, 120, 40); !strings.Contains(screen, "Confirm update") || !strings.Contains(screen, "item revision 1") {
		t.Fatalf("the confirm names the target:\n%s", screen)
	}
	app.roomChoose(c, "confirm")
	if c.pending == nil {
		t.Fatalf("a visible, reviewed confirm writes: %v", c.notice)
	}
}
