package ops

import (
	"fmt"
	"strings"
	"testing"
)

// A message that Core never tied to its turn has no place in the stream. The
// answer that came after it still stands below it.
func TestChatMessageStandsAboveALaterAnswer(t *testing.T) {
	chatFilms(t, func(t *testing.T, size [2]uint16, only bool) {
		f := newChatFilm(t, size, only, 0)
		ticket := beginSend(t, f.app, "question-one\nline two\nline three", frozenNowMS)
		f.app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: delivered("one")}, what: "Message", to: "tmt-infra-lead"})
		f.phase(PhaseWorking)
		f.works("batch", "", nil)
		f.draw()
		frozenNowMS += 6000
		f.phase(PhaseIdle)
		f.answer("batch", "the answer-one")
		f.read()
		f.draw()
		question, asked := f.rows["question-one"]
		answer, answered := f.rows["the answer-one"]
		if !asked || !answered || question > answer {
			t.Errorf("question on row %d (%t), answer on row %d (%t):\n%s", question, asked, answer, answered, strings.Join(f.screen, "\n"))
		}
	})
}

// The filter only leaves out rows that the board holds, so it never waits for
// a read of Core.
func TestChatFilterAnswersWhileCoreIsRead(t *testing.T) {
	for _, only := range []bool{false, true} {
		t.Run(fmt.Sprintf("from filter %t", only), func(t *testing.T) {
			f := newChatFilm(t, [2]uint16{160, 44}, only, 0)
			f.entries = append(f.entries, f.input("other", "batch", timelineOther, "core-1", "question-other"))
			f.answer("batch", "the answer-other")
			f.entries = append(f.entries, f.input("mine", "mine", timelineViewer, "Ben", "question-mine"))
			f.read()
			owner := f.app.conversationFinals()
			f.app.applyFinals(*owner, nil, nil)
			f.app.applySent(sentKey(*owner), nil, nil)
			f.app.selected.managed = true
			f.draw()
			if state := f.app.conversationRefresh(*f.app.conversationTarget()); state != refreshCurrent {
				t.Fatalf("nothing is being read, but the chat is %d", state)
			}
			f.shows("question-other", !only)
			f.app.rowDetails.sentStale = true // what every change in Core does
			f.app.toggleOnlyUs()
			f.draw()
			f.shows("question-other", only)
			f.app.rowDetails.sentStale = false
			f.draw()
			f.shows("question-other", only)
		})
	}
}

// With the filter, the newest rows are at the bottom and the pane is full as
// long as Core has older messages.
func TestChatFilterLeavesNoEmptyArea(t *testing.T) {
	t.Run("page of other agents", func(t *testing.T) {
		f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
		f.entries, f.responses = nil, nil
		for n := range 24 {
			batch := fmt.Sprintf("b%02d", n)
			f.entries = append(f.entries, f.input(batch, batch, timelineOther, "core-1", "question-"+batch))
			f.answer(batch, "the answer-"+batch)
		}
		f.entries = append(f.entries, f.input("mine", "mine", timelineViewer, "Ben", "question-mine"))
		f.answer("mine", "the answer-mine")
		document := f.document()
		document.Set("nextBefore", "ce_1")
		for _, session := range f.app.conversation.sessions {
			session.paneOutput, session.paneFresh = paneObservation{}, false
		}
		applyTimeline(t, f.app, document)
		f.draw()
		f.app.toggleOnlyUs()
		f.draw()
		if plan := f.app.paneOutputPlan(); plan == nil || plan.before == nil {
			t.Error("the pane has room and Core has older messages, but nobody asks for them")
		}
	})
	for _, only := range []bool{false, true} {
		t.Run(fmt.Sprintf("rows that left, filter %t", only), func(t *testing.T) {
			f := newChatFilm(t, [2]uint16{160, 44}, only, 0)
			f.phase(PhaseWorking)
			f.entries = append(f.entries, f.input("mine", "mine", timelineViewer, "Ben", "question-mine"))
			f.read()
			f.works("mine", strings.Repeat("a draft line\n\n", 7), nil)
			f.draw()
			f.works("mine", "", nil)
			f.phase(PhaseIdle)
			f.draw()
			frozenNowMS += 60_000
			f.works("mine", "", nil)
			f.read()
			f.draw()
			session := f.app.conversation.sessions[*f.app.conversation.active]
			if spare := session.rendered.spare; spare > 2 {
				t.Errorf("%d empty rows stay at the end:\n%s", spare, strings.Join(f.screen, "\n"))
			}
		})
	}
}
