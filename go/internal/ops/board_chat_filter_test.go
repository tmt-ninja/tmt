package ops

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A message that Core never tied to its turn has no place in the stream. The
// answer that came after it still stands below it.
func TestChatMessageStandsAboveALaterAnswer(t *testing.T) {
	chatFilms(t, func(t *testing.T, size [2]uint16, only bool) {
		f := newChatFilm(t, size, only, 0)
		frozenNowMS += 1000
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

// The person wrote first, and then other agents wrote more than a page. The
// newest page has nothing to show with the filter, so the board reads on.
func TestChatFilterReadsOnWhenNothingOfTheFirstPageIsShown(t *testing.T) {
	const own, others, limit = 12, 60, 50
	for _, answered := range []bool{false, true} {
		t.Run(fmt.Sprintf("others answered %t", answered), func(t *testing.T) {
			f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
			var entries, responses []any
			ends := []int{0} // how many responses the first entries have
			for n := range own + others {
				batch, sender, name := fmt.Sprintf("m%02d", n), timelineOther, "core-1"
				if n < own {
					sender, name = timelineViewer, "Ben"
				}
				f.entries, f.responses = nil, nil
				f.entries = append(f.entries, f.input(batch, batch, sender, name, "question-"+batch))
				if n < own {
					f.answer(batch, "the answer-"+batch)
				} else if answered {
					f.answerOther(batch, "the answer-"+batch)
				}
				entries, responses = append(entries, f.entries...), append(responses, f.responses...)
				for len(ends) < len(entries) {
					ends = append(ends, len(responses)-len(f.responses))
				}
				ends = append(ends, len(responses))
			}
			page := func(end int) *Object {
				start := max(0, end-limit)
				document := Obj("identityId", sceneMember, "entries", entries[start:end], "responses", responses[ends[start]:ends[end]],
					"coverage", Obj("olderDropped", false), "capture", Obj("enabled", true))
				if start > 0 {
					document.Set("nextBefore", fmt.Sprintf("ce_%d", start+1))
				}
				return document
			}
			for _, session := range f.app.conversation.sessions {
				session.sent, session.paneOutput, session.paneFresh = nil, paneObservation{}, false
			}
			end := len(entries)
			applyTimeline(t, f.app, page(end))
			f.draw()
			f.app.key(tui.KeyEvent{Code: tui.CharKey('o'), Modifiers: tui.KeyModControl})
			for f.draw(); end > limit; f.draw() {
				if screen := strings.Join(f.screen, "\n"); !strings.Contains(screen, "Reading older messages…") {
					t.Fatalf("%d entries left, and the board says nothing:\n%s", end-limit, screen)
				}
				plan := f.app.paneOutputPlan()
				if plan == nil || plan.before == nil {
					t.Fatalf("%d entries left, and the board asks for none", end-limit)
				}
				end -= limit
				older := parseTimeline(sceneMember, page(end))
				f.app.applyAnswerRead(*plan, paneObservation{kind: observationObserved, page: timelineObservation(joinTimeline(older, cloneTimeline(plan.held.timeline)))})
			}
			if _, here := f.rows[fmt.Sprintf("question-m%02d", own-1)]; !here {
				t.Errorf("the person's last message is not there:\n%s", strings.Join(f.screen, "\n"))
			}
		})
	}
}

// pages answers the reads of older messages that the board asks for, from a
// history of so many turns in which each own turn is the viewer's. It gives
// the number of reads until the board asks for no more.
func (f *chatFilm) pages(turns, own int) (reads int) {
	f.t.Helper()
	f.entries, f.responses = nil, nil
	for n := range turns {
		batch, sender, name := fmt.Sprintf("b%04d", n), timelineOther, "core-1"
		if (turns-n)%own == 0 {
			sender, name = timelineViewer, "Ben"
		}
		f.entries = append(f.entries, f.input(batch, batch, sender, name, "question-"+batch))
		if sender == timelineViewer {
			f.answer(batch, "the answer-"+batch)
		} else {
			f.answerOther(batch, "the answer-"+batch)
		}
	}
	const limit = 50
	page := func(end int) *Object {
		start := max(0, end-limit)
		document := Obj("identityId", sceneMember, "entries", slices.Clone(f.entries[start:end]), "responses", slices.Clone(f.responses[start/2:end/2]),
			"coverage", Obj("olderDropped", false), "capture", Obj("enabled", true))
		if start > 0 {
			document.Set("nextBefore", fmt.Sprintf("ce_%d", start+1))
		}
		return document
	}
	for _, session := range f.app.conversation.sessions {
		session.paneOutput, session.paneFresh = paneObservation{}, false
	}
	end := len(f.entries)
	applyTimeline(f.t, f.app, page(end))
	for f.draw(); ; f.draw() {
		plan := f.app.paneOutputPlan()
		if plan == nil {
			return reads
		}
		reads, end = reads+1, end-limit
		if plan.before == nil || end <= 0 {
			f.t.Fatalf("read %d asks for %+v with %d entries left", reads, plan, end)
		}
		if !strings.Contains(strings.Join(f.screen, "\n"), "Reading older messages…") {
			f.t.Fatalf("read %d is not shown:\n%s", reads, strings.Join(f.screen, "\n"))
		}
		older := parseTimeline(sceneMember, page(end))
		f.app.applyAnswerRead(*plan, paneObservation{kind: observationObserved, page: timelineObservation(joinTimeline(older, cloneTimeline(plan.held.timeline)))})
	}
}

// The board reads on only until the pane is full, or until the history ends.
func TestChatFilterReadsUntilThePaneIsFull(t *testing.T) {
	for _, test := range []struct {
		name             string
		turns, own, most int
	}{{"every turn is the viewer's", 200, 1, 0}, {"one of ten", 400, 10, 6}, {"the history ends", 60, 50, 2}} {
		t.Run(test.name, func(t *testing.T) {
			f := newChatFilm(t, [2]uint16{160, 44}, true, 0)
			reads := f.pages(test.turns, test.own)
			if reads > test.most || test.most > 0 && reads == 0 {
				t.Errorf("%d reads, want at most %d", reads, test.most)
			}
			if strings.Contains(strings.Join(f.screen, "\n"), "Reading older messages…") {
				t.Errorf("nothing is read:\n%s", strings.Join(f.screen, "\n"))
			}
		})
	}
	t.Run("the filter goes off", func(t *testing.T) {
		f := newChatFilm(t, [2]uint16{160, 44}, true, 0)
		f.entries = append(f.entries[:0], f.input("mine", "mine", timelineViewer, "Ben", "question-mine"))
		f.responses = nil
		document := f.document()
		document.Set("nextBefore", "ce_9")
		for _, session := range f.app.conversation.sessions {
			session.paneOutput, session.paneFresh = paneObservation{}, false
		}
		applyTimeline(t, f.app, document)
		f.draw()
		if f.app.paneOutputPlan() == nil {
			t.Fatal("no read is due with the filter")
		}
		f.app.toggleOnlyUs()
		f.draw()
		if plan := f.app.paneOutputPlan(); plan != nil {
			t.Errorf("still reads: %+v", plan)
		}
	})
}

// Empty rows wait for the answer while the turn runs. They go once when it
// ends without one, but never under a reader further up.
func TestChatEmptyRowsGoOnceWhenTheTurnEnds(t *testing.T) {
	for _, back := range []int{0, 5} {
		t.Run(fmt.Sprintf("%d rows up", back), func(t *testing.T) {
			f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
			f.phase(PhaseWorking)
			f.entries = append(f.entries, f.input("mine", "mine", timelineViewer, "Ben", "question-mine"))
			f.read()
			f.works("mine", strings.Repeat("a draft line\n\n", 7), nil)
			f.draw()
			if back > 0 {
				f.app.scrollPane(PaneReplies, scrollStep{lines: -back})
				f.draw()
			}
			f.works("mine", "", nil)
			for range 5 {
				frozenNowMS += 1000
				if moved := f.draw(); len(moved) > 0 && !slices.Equal(moved, []int{0}) {
					t.Errorf("the text moved by %v while the turn runs", moved)
				}
			}
			f.phase(PhaseIdle)
			moves := 0
			for range 30 {
				frozenNowMS += 1000
				f.read()
				if moved := f.draw(); slices.ContainsFunc(moved, func(by int) bool { return by != 0 }) {
					moves++
					if len(moved) != 1 || moved[0] < 0 {
						t.Errorf("the text moved by %v", moved)
					}
				}
			}
			if want := 1 - min(back, 1); moves != want {
				t.Errorf("the text moved %d times after the turn, want %d", moves, want)
			}
		})
	}
}

// The drawn text of a message is used again by the next transcript, so what a
// note adds to its rows must not stay in them.
func TestChatNoteLooksTheSameWhenItIsDrawnAgain(t *testing.T) {
	f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
	f.phase(PhaseWorking)
	f.entries = append(f.entries, f.input("mine", "mine", timelineViewer, "Ben", "question-mine"))
	f.read()
	f.works("mine", "", nil, "note-one")
	f.draw()
	session := f.app.conversation.sessions[*f.app.conversation.active]
	first, place := session.rendered, session.rendered.starts["progress note-one"]
	if place == 0 {
		t.Fatalf("the note has no place: %v", first.starts)
	}
	screen := slices.Clone(f.screen)
	session.stale = true
	f.draw()
	if session.rendered == first {
		t.Fatal("nothing was drawn again")
	}
	if again := session.rendered.starts["progress note-one"]; again != place || !slices.Equal(screen, f.screen) {
		t.Errorf("the note stands at %d and then at %d:\n%s", place, again, strings.Join(f.screen, "\n"))
	}
}
