package ops

import (
	"strings"
	"testing"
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
