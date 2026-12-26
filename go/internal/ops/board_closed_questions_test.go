package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func (w *watchCore) detail(final *Object) {
	w.f.t.Helper()
	question := Obj("requestId", "ask-WHICH-COLOUR", "kind", "request", "sender", Obj("identityId", sceneMember),
		"recipientId", timelineViewer, "prompt", Obj("status", "retained", "message", "WHICH-COLOUR do you want?"), "final", final)
	if err := os.WriteFile(filepath.Join(w.dir, "question"), []byte(Encode(question)), 0o600); err != nil {
		w.f.t.Fatal(err)
	}
}

func rowOf(screen []string, text string) int {
	return slices.IndexFunc(screen, func(line string) bool { return strings.Contains(line, text) })
}

// A question that is answered or withdrawn stands at its own time, with what
// became of it: the same in a board from which the person wrote after it, in
// one where nobody did, and in one that is opened later (#9485).
func TestClosedQuestionLeavesTheEndOfTheChat(t *testing.T) {
	answered := Obj("status", "retained", "submittedAtMs", Num(oracleNow+900), "response", "BLUE please")
	withdrawn := Obj("status", "withdrawn", "reason", "obsolete", "withdrawnAtMs", Num(oracleNow+900))
	for name, final := range map[string]*Object{"answered": answered, "withdrawn": withdrawn} {
		for _, board := range []string{"quiet", "written", "later"} {
			t.Run(name+"/"+board, func(t *testing.T) {
				f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
				f.tell()
				f.draw()
				w := watched(f)
				frozenNowMS = oracleNow + 2000
				w.refreshed(time.Now(), true)
				if board != "later" {
					w.asks(false, "WHICH-COLOUR")
					w.look()
					w.drawn("WHICH-COLOUR", 1)
				}
				if board == "written" {
					ticket := beginSend(t, f.app, "LATER-WORDS", nowMS())
					accepted := delivered("later")
					f.app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: accepted}, what: "Message", to: "tmt-infra-lead"})
				}
				w.asks(false)
				w.closes(final)
				w.detail(final)
				w.changes(2)
				w.look()
				w.drawn("WHICH-COLOUR", 1)
				question, state := rowOf(f.screen, "WHICH-COLOUR"), rowOf(f.screen, name)
				if state != question+1 {
					t.Errorf("the state is in row %d, the question in %d:\n%s", state, question, strings.Join(f.screen, "\n"))
				}
				last := question
				if name == "answered" {
					if last = rowOf(f.screen, "BLUE please"); last < question {
						t.Errorf("the answer is in row %d, the question in %d", last, question)
					}
				}
				if later := rowOf(f.screen, "LATER-WORDS"); board == "written" && later < last {
					t.Errorf("what was written later stands in row %d, above %d:\n%s", later, last, strings.Join(f.screen, "\n"))
				}
				if f.app.conversation.sessions[*f.app.conversation.active].asksLast() != nil {
					t.Error("the chat still waits for an answer")
				}
			})
		}
	}
}

// Between the refresh that no longer has the question and the read that says
// what became of it, it stays; a reader further up keeps the place.
func TestClosedQuestionDoesNotGoAndComeBack(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.tell()
	f.draw()
	w := watched(f)
	frozenNowMS = oracleNow + 2000
	w.refreshed(time.Now(), true)
	w.asks(false, "WHICH-COLOUR")
	w.look()
	w.drawn("WHICH-COLOUR", 1)

	w.refreshed(time.Now(), true)
	f.app.snapshotApplied()
	f.draw()
	if rowOf(f.screen, "WHICH-COLOUR") < 0 {
		t.Errorf("the question is gone before Core said how:\n%s", strings.Join(f.screen, "\n"))
	}
	final := Obj("status", "withdrawn", "withdrawnAtMs", Num(oracleNow+900))
	w.asks(false)
	w.closes(final)
	w.detail(final)
	w.drawn("WHICH-COLOUR", 1)
	if rowOf(f.screen, "withdrawn") < 0 {
		t.Errorf("the chat does not say what became of it:\n%s", strings.Join(f.screen, "\n"))
	}
}

func TestClosedQuestionsAreReadOnceAndAsFarBackAsTheChat(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	w := watched(f)
	key := finalsKey{sender: timelineViewer, agent: sceneMember}
	final := Obj("status", "withdrawn", "withdrawnAtMs", Num(oracleNow+900))
	w.closes(final)
	w.detail(final)
	first := readClosedQuestions(w.core, key, nil, 0)
	if first == nil || len(first.items) != 1 || !first.items[0].withdrawn {
		t.Fatalf("read %+v", first)
	}
	if err := os.Remove(filepath.Join(w.dir, "question")); err != nil {
		t.Fatal(err)
	}
	if again := readClosedQuestions(w.core, key, first, 0); again == nil || len(again.items) != 1 {
		t.Errorf("a known question is read again: %+v", again)
	}
	older := &closedQuestions{newest: 60, oldest: 10, items: []closedQuestion{{request: "b", atMS: 50}, {request: "a", atMS: 20}}}
	now := &closedQuestions{newest: 90, oldest: 50, others: map[string]bool{}, items: []closedQuestion{{request: "c", atMS: 90}, {request: "b", atMS: 50}}}
	now.keep(older)
	if len(now.items) != 3 || now.items[2].request != "a" {
		t.Errorf("what was read further back is lost: %+v", now)
	}
	other := key
	other.sender = timelineOther
	if readClosedQuestions(w.core, other, nil, 0) != nil {
		t.Error("the conversation of another person is taken")
	}
}

// A reader further up stays there when a question below is closed.
func TestClosedQuestionLeavesThePlaceOfTheReader(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.tell()
	f.draw()
	w := watched(f)
	frozenNowMS = oracleNow + 2000
	w.refreshed(time.Now(), true)
	w.asks(false, "WHICH-COLOUR")
	w.look()
	w.drawn("WHICH-COLOUR", 1)
	f.app.scrollPane(PaneReplies, scrollStep{lines: -20})
	f.draw()
	final := Obj("status", "retained", "submittedAtMs", Num(oracleNow+900), "response", "BLUE please")
	w.asks(false)
	w.closes(final)
	w.detail(final)
	w.changes(2)
	w.look()
	if moved := f.draw(); fmt.Sprint(moved) != "[0]" {
		t.Errorf("the text moved %v rows", moved)
	}
	if session := f.app.conversation.sessions[*f.app.conversation.active]; session.follow {
		t.Error("the reader is taken to the end")
	}
}

// The page shows before any closed question is read. Then each look reads a
// bounded number, newest first, and one that cannot be read costs the others
// nothing and is left alone for a while.
func TestClosedQuestionsNeverHoldUpTheChat(t *testing.T) {
	const count = 45
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.tell()
	f.draw()
	w := watched(f)
	var items []any
	for n := count; n > 0; n-- {
		id := fmt.Sprintf("ask-%02d", n)
		final := Obj("status", "withdrawn", "withdrawnAtMs", Num(oracleNow+uint64(n)))
		items = append(items, Obj("requestId", id, "direction", "fromMember", "kind", "request", "preparedAtMs", Num(oracleNow+uint64(n)), "final", final))
		if n != 44 { // Core cannot read this one
			detail := Obj("requestId", id, "prompt", Obj("status", "retained", "message", "text of "+id), "final", final)
			if err := os.WriteFile(filepath.Join(w.dir, id), []byte(Encode(detail)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	list := Obj("viewerId", timelineViewer, "items", items, "nextBefore", nil)
	if err := os.WriteFile(filepath.Join(w.dir, "closed"), []byte(Encode(list)), 0o600); err != nil {
		t.Fatal(err)
	}
	w.core = &Core{executable: filepath.Join(w.dir, "many")}
	writeRawExecutable(t, w.core.executable, `request=$(cat)
case "$request" in
*'"changes.cursor"'*) cat `+w.dir+`/cursor ;;
*'"capabilities"'*) echo '{"operations":["responses.timeline"]}' ;;
*'"conversation"'*) echo list >>`+w.dir+`/log; cat `+w.dir+`/closed ;;
*'"requests.show"'*) id=$(printf '%s' "$request" | sed 's/.*\(ask-[0-9]*\).*/\1/'); echo "$id" >>`+w.dir+`/log; cat "`+w.dir+`/$id" ;;
*'"responses.timeline"'*) cat `+w.dir+`/page ;;
*) echo '{}' ;;
esac
`)

	opening := conversationPlan{key: finalsKey{sender: timelineViewer, agent: sceneMember}, pane: f.app.watchedChat().pane}
	if read := opening.read(w.core, &f.app.sentTexts); read.pane.kind != observationObserved || read.closed != nil {
		t.Errorf("the first page waits for closed questions: %+v", read.closed)
	}
	if asked := w.log(); len(asked) != 0 {
		t.Errorf("the opening asked for %v", asked)
	}

	held := func() *closedQuestions { return f.app.rowDetails.closed[opening.key] }
	for look, want := range []struct{ asked, held int }{{21, 19}, {20, 39}, {5, 44}, {0, 44}} {
		changed := w.look()
		asked := w.log()
		if len(asked) != want.asked || len(held().items) != want.held || changed != (want.asked > 0) {
			t.Errorf("look %d: asked %v, holds %d, changed %t; want %+v", look, asked, len(held().items), changed, want)
		}
		if look == 0 && (asked[1] != "ask-45" || asked[20] != "ask-26") {
			t.Errorf("not the newest first: %v", asked)
		}
	}
	// News in the store lists again, and does not ask for the one that failed.
	w.changes(2)
	w.look()
	if asked := w.log(); fmt.Sprint(asked) != "[list]" || len(held().items) != 44 {
		t.Errorf("asked %v again", asked)
	}
	if held().waits(time.Now()) || !held().waits(time.Now().Add(closedRetry)) {
		t.Error("the one that failed is asked for at every look, or never again")
	}
	if !slices.IsSortedFunc(held().items, func(a, b closedQuestion) int { return int(b.atMS) - int(a.atMS) }) {
		t.Error("the questions are out of order")
	}
}
