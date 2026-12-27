package ops

import (
	"strings"
	"testing"
)

// chatOnlyFilm is a chat whose member has no terminal and whose turns Core
// has no answers of, as when the provider's hooks do not run there.
func chatOnlyFilm(t *testing.T, only bool) *chatFilm {
	f := newChatFilm(t, [2]uint16{160, 44}, only, 0)
	agent := f.app.references.agents[sceneMember]
	agent.parameters = Obj("headless", true)
	f.app.references.agents[sceneMember] = agent
	f.view = workingView{}
	return f
}

func (f *chatFilm) asks(request, sender, name, text string) {
	entry := f.input(request, "", sender, name, text)
	entry.Remove("inputBatchId")
	entry.Set("sentAtMs", Num(frozenNowMS))
	f.entries = append(f.entries, entry)
	f.read()
}

func (f *chatFilm) says(run string, cursor int, events ...*Object) {
	list := []any{}
	for index, event := range events {
		event.Set("cursor", Num(cursor-len(events)+index+1))
		event.Set("atMs", Num(frozenNowMS))
		list = append(list, event)
	}
	f.app.showSaid(sceneMember, Obj("run", run, "cursor", Num(cursor), "events", list))
	f.draw()
}

func turnEvents(id, heard, answer string) []*Object {
	return []*Object{Obj("kind", "turnStarted", "id", id), Obj("kind", "message", "id", "m"+id, "text", heard),
		Obj("kind", "text", "id", "t"+id, "text", answer), Obj("kind", "turnEnded", "id", id, "state", "done")}
}

func (f *chatFilm) order(texts ...string) {
	f.t.Helper()
	screen, from := strings.Join(f.screen, "\n"), 0
	for _, text := range texts {
		at := strings.Index(screen[from:], text)
		if at < 0 || strings.Count(screen, text) != 1 {
			f.t.Fatalf("%q is not there once and in its place (%s):\n%s", text, strings.Join(texts, ", "), screen)
		}
		from += at + len(text)
	}
}

// What a member without a terminal says is in the chat, also when Core has no
// record of it, with both filters, and once when Core has it too.
func TestTheChatHasWhatAChatOnlyMemberSays(t *testing.T) {
	for _, only := range []bool{false, true} {
		f := chatOnlyFilm(t, only)
		frozenNowMS += 1000
		f.asks("one", timelineViewer, "Ben", "question-one")
		f.says("run", 4, turnEvents("1", "question-one", "the answer-one")...)
		frozenNowMS += 5000
		f.asks("two", timelineViewer, "Ben", "question-two")
		f.says("run", 8, turnEvents("2", "question-two", "Which color do you want, answer-two?")...)
		f.order("question-one", "the answer-one", "question-two", "answer-two?")
		for _, entry := range f.app.conversation.sessions[*f.app.conversation.active].timeline().entries {
			if strings.HasPrefix(entry.id, saidPrefix) && entry.atMS == nil {
				t.Fatal("an answer has no time, so it ends no turn for the notes: " + entry.id)
			}
		}

		// The same answers for a board that opens now, from another reading.
		f.app.said, f.app.working.views = saidReads{}, nil
		f.says("run", 4, turnEvents("1", "question-one", "the answer-one")...)
		f.says("run", 8, turnEvents("2", "question-two", "Which color do you want, answer-two?")...)
		f.order("question-one", "the answer-one", "question-two", "answer-two?")

		f.answer("two", "Which color do you want, answer-two?") // Core has it after all
		last := f.responses[len(f.responses)-1].(*Object)
		last.Set("endedMs", Num(frozenNowMS+10))
		f.read()
		f.draw()
		f.order("question-one", "the answer-one", "question-two", "answer-two?")

		// Another runner begins its cursors anew, and what was said stays.
		frozenNowMS += 5000
		f.asks("three", timelineViewer, "Ben", "question-three")
		f.says("run-2", 4, turnEvents("1", "question-three", "the answer-three")...)
		f.order("the answer-one", "question-two", "answer-two?", "question-three", "the answer-three")
	}
}

// Two turns can end with the same word, and each has its answer.
func TestTheSameAnswerTwiceIsThereTwice(t *testing.T) {
	f := chatOnlyFilm(t, false)
	for index, request := range []string{"one", "two"} {
		frozenNowMS += 5000
		f.asks(request, timelineViewer, "Ben", "question-"+request)
		f.says("run", 4*index+4, turnEvents(request, "question-"+request, "It is done now.")...)
		if index == 0 {
			f.answer("one", "It is done now.")
			f.responses[len(f.responses)-1].(*Object).Set("endedMs", Num(frozenNowMS))
			f.read()
			f.draw()
		}
	}
	if screen := strings.Join(f.screen, "\n"); strings.Count(screen, "It is done now.") != 2 {
		t.Fatalf("want both answers:\n%s", screen)
	}
}

// A message that came while the turn ran is below the answer it waited for.
func TestAnAnswerStandsAboveTheMessageThatWaitedForIt(t *testing.T) {
	f := chatOnlyFilm(t, false)
	frozenNowMS += 1000
	f.asks("one", timelineViewer, "Ben", "question-one")
	f.says("run", 2, turnEvents("1", "question-one", "")[:2]...)
	frozenNowMS += 1000
	f.asks("two", timelineViewer, "Ben", "question-two")
	frozenNowMS += 1000
	f.says("run", 4, turnEvents("1", "", "the answer-one")[2:]...)
	f.order("question-one", "the answer-one", "question-two")
}

// While the turn runs, whole paragraphs show and half ones do not.
func TestWhatAChatOnlyMemberWritesShowsByParagraph(t *testing.T) {
	f := chatOnlyFilm(t, false)
	frozenNowMS += 1000
	f.phase(PhaseWorking)
	f.asks("one", timelineViewer, "Ben", "question-one")
	f.says("run", 3, Obj("kind", "turnStarted", "id", "1"), Obj("kind", "message", "id", "m", "text", "question-one"),
		Obj("kind", "textPart", "id", "t", "text", "note-first is whole.\n\nnote-sec"))
	f.order("question-one", "note-first is whole.")
	f.shows("note-sec", false)
	f.phase(PhaseIdle)
	f.says("run", 5, Obj("kind", "text", "id", "t", "text", "note-first is whole.\n\nnote-second too."), Obj("kind", "turnEnded", "id", "1", "state", "done"))
	f.order("question-one", "note-first is whole.", "note-second too.")
}

// With "You + agent", what another agent asked is left out and the answer to
// it is one folded line, as for any member.
func TestWhatOthersAskAChatOnlyMember(t *testing.T) {
	for _, only := range []bool{false, true} {
		f := chatOnlyFilm(t, only)
		frozenNowMS += 1000
		f.asks("other", timelineOther, "core-1", "question-other")
		f.says("run", 4, turnEvents("1", "question-other", "the answer-other")...)
		f.shows("question-other", !only)
		f.shows("▸ the answer-other", only)
		f.shows("the answer-other", true)
	}
}

// A plan is no message of the agent, and the person is asked to review it: it
// is in the chat, above what the agent says, also when Core has that answer.
func TestThePlanOfAChatOnlyMemberIsInItsChat(t *testing.T) {
	plan := func(id string) *Object {
		return Obj("kind", "work", "id", id, "state", "done", "work", Obj("kind", "plan", "title", "Plan", "output", "1. Read the cart\n2. Write the test"))
	}
	for _, only := range []bool{false, true} {
		f := chatOnlyFilm(t, only)
		frozenNowMS += 1000
		f.phase(PhaseWorking)
		f.asks("one", timelineViewer, "Ben", "question-one")
		events := turnEvents("1", "question-one", "This is my way.")
		f.says("run", 3, events[0], events[1], plan("p"))
		f.order("question-one", "Read the cart", "Write the test")
		f.phase(PhaseIdle)
		f.says("run", 5, events[2:]...)
		f.order("question-one", "Read the cart", "Write the test", "This is my way.")

		f.answer("one", "This is my way.")
		f.responses[len(f.responses)-1].(*Object).Set("endedMs", Num(frozenNowMS+10))
		f.read()
		f.draw()
		f.order("question-one", "Read the cart", "Write the test", "This is my way.")

		// A plan alone, in a turn that was stopped.
		frozenNowMS += 5000
		f.asks("two", timelineViewer, "Ben", "question-two")
		f.says("run-2", 4, Obj("kind", "turnStarted", "id", "2"), Obj("kind", "message", "id", "m2", "text", "question-two"),
			Obj("kind", "work", "id", "p2", "state", "done", "work", Obj("kind", "plan", "title", "Plan", "output", "Only a plan")),
			Obj("kind", "turnEnded", "id", "2", "state", "interrupted"))
		f.order("This is my way.", "question-two", "Only a plan")
	}
}

// What an automatic review did not let pass is a line in its place, with both
// filters, live and after the turn, also when the turn ended without a word.
func TestTheChatHasWhatAnAutomaticReviewRefused(t *testing.T) {
	for _, only := range []bool{false, true} {
		f := chatOnlyFilm(t, only)
		review := func(id, state, text string) *Object {
			return Obj("kind", "notice", "id", "review/"+id, "state", state, "text", text)
		}
		frozenNowMS += 1000
		f.phase(PhaseWorking)
		f.asks("one", timelineViewer, "Ben", "question-one")
		events := turnEvents("1", "question-one", "I went another way.")
		f.says("run", 5, events[0], events[1], review("a", "", "Codex is reviewing this action."),
			review("a", "denied", "Codex refused the action. It pushes."), review("b", "timedOut", "The automatic review timed out."))
		f.order("question-one", "✕ Codex refused the action. It pushes.", "✕ The automatic review timed out.")
		f.shows("Codex is reviewing", false)
		frozenNowMS += 1000
		f.asks("two", timelineViewer, "Ben", "question-two")
		f.draw()
		f.order("question-one", "It pushes.", "timed out.", "question-two")
		f.phase(PhaseIdle)
		frozenNowMS += 1000
		f.says("run", 7, events[2:]...)
		f.order("question-one", "It pushes.", "timed out.", "I went another way.", "question-two")

		f.answer("one", "I went another way.")
		f.responses[len(f.responses)-1].(*Object).Set("endedMs", Num(frozenNowMS+10))
		f.read()
		f.draw()
		f.order("It pushes.", "timed out.", "I went another way.")

		frozenNowMS += 5000
		f.asks("three", timelineViewer, "Ben", "question-three")
		f.says("run", 11, Obj("kind", "turnStarted", "id", "3"), Obj("kind", "message", "id", "m3", "text", "question-three"),
			review("c", "aborted", "The automatic review stopped."), Obj("kind", "turnEnded", "id", "3", "state", "done"))
		f.order("I went another way.", "question-three", "The automatic review stopped.")
	}
}

// The header says who approves, and gives up the squad and the model first.
func TestTheHeaderSaysWhoApproves(t *testing.T) {
	for reviewer, want := range map[string]string{"user": "you approve", "auto_review": "Codex reviews", "guardian_subagent": "Codex reviews", "": ""} {
		f := chatOnlyFilm(t, false)
		f.app.showSaid(sceneMember, Obj("run", "run", "cursor", Num(0), "approvalsReviewer", reviewer, "events", []any{}))
		f.draw()
		screen := strings.Join(f.screen, "\n")
		if !strings.Contains(screen, "chat only") || !strings.Contains(screen, want) || want == "" && strings.Contains(screen, "Codex reviews") {
			t.Errorf("%q: want %q:\n%s", reviewer, want, screen)
		}
	}
}

// Before the move nothing is promised that the provider decides.
func TestTheMoveSaysWhoApproves(t *testing.T) {
	for reviewer, want := range map[string]string{"user": "You approve", "auto_review": "Codex reviews its approvals itself, and may still ask you", "guardian_subagent": "may still ask you", "": "that it asks you for"} {
		e := &memberEdit{}
		e.initial[slotTool] = "codex"
		e.reviewer = reviewer
		if text := strings.Join(e.nextMove(nil, placeHeadless), "\n"); !strings.Contains(text, want) || reviewer != "user" && strings.Contains(text, "You approve") {
			t.Errorf("%q: %s", reviewer, text)
		}
	}
}

// Core records the last text of a turn also as the reply to who asked. From a
// shell that nobody knows, the two are still one answer, with a terminal or
// without; a reply with other words stays beside it.
func TestTheAnswerToAnUnknownSenderStandsOnce(t *testing.T) {
	for _, headless := range []bool{true, false} {
		for _, only := range []bool{false, true} {
			f := chatOnlyFilm(t, only)
			f.app.references.agents[sceneMember].parameters.Set("headless", headless)
			ask := func(request, final, reply string) {
				frozenNowMS += 1000
				entry := f.input(request, request, timelineOther, "", "asked in a shell: "+request)
				entry.Set("sender", Obj())
				f.entries = append(f.entries, entry)
				f.answer(request, final)
				f.entries = append(f.entries, Obj("entryId", "reply-"+request, "inputBatchId", request, "kind", "reply", "requestId", request, "atMs", Num(frozenNowMS),
					"availability", "retained", "truncated", false, "originalBytes", Num(len(reply)), "text", reply, "acknowledgementsTruncated", false, "acknowledgements", []any{}))
				f.read()
				f.draw()
			}
			ask("one", "It is ready now.", "It is ready now.")
			f.order("asked in a shell: one", "It is ready now.")
			if headless { // The plan above the answer does not make it another one.
				f.says("run", 4, Obj("kind", "turnStarted", "id", "1"),
					Obj("kind", "work", "id", "p", "state", "done", "work", Obj("kind", "plan", "title", "Plan", "output", "First the cart")),
					Obj("kind", "text", "id", "t", "text", "It is ready now."), Obj("kind", "turnEnded", "id", "1", "state", "done"))
				f.order("First the cart", "It is ready now.")
			}
			ask("two", "The last words of its turn.", "Another answer in between.")
			f.order("It is ready now.", "asked in a shell: two", "The last words of its turn.", "Another answer in between.")
		}
	}
}
