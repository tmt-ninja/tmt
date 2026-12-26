package ops

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// chatFilm draws the board after everything that happens in a turn and
// counts by how many rows the text that was there moved (#9071).
type chatFilm struct {
	t         *testing.T
	app       *boardApp
	size      [2]uint16
	entries   []any
	responses []any
	view      workingView
	rows      map[string]int
	screen    []string
}

// chatText is the text whose place counts: a long answer, and what the turn
// itself shows.
var chatText = regexp.MustCompile(`known row \d\d|note-\w+|question-\w+|the answer-\w+`)

func newChatFilm(t *testing.T, size [2]uint16, only bool, back int) *chatFilm {
	frozenNowMS = oracleNow
	t.Cleanup(func() { frozenNowMS = 0 })
	f := &chatFilm{t: t, size: size, view: workingView{available: true, token: "1.0"}}
	var known []string
	for row := range 70 {
		known = append(known, fmt.Sprintf("known row %02d  ", row))
	}
	f.entries = []any{f.input("known", "first", timelineViewer, "Ben", "Tell me all rows.")}
	f.responses = nil
	f.answer("first", strings.Join(known, "\n"))
	f.app = timelineSetup(t, boardLooks()[0].look, f.document(), false)
	for _, session := range f.app.conversation.sessions {
		session.sent = nil
	}
	f.phase(PhaseIdle)
	f.app.working.views = map[string]*workingView{}
	if only {
		f.app.toggleOnlyUs()
	}
	f.draw()
	if back > 0 {
		f.app.scrollPane(PaneReplies, scrollStep{lines: -back})
	}
	f.draw()
	if len(f.rows) < 5 {
		t.Fatalf("the known rows are not in view:\n%s", strings.Join(f.screen, "\n"))
	}
	return f
}

func (f *chatFilm) input(request, batch, sender, name, text string) *Object {
	entry := incidentInput(request, sender, name, text)
	frozenNowMS++ // no two things happen at one moment
	at := frozenNowMS
	if f.app == nil {
		return entry.Set("inputBatchId", batch).Set("sentAtMs", Num(at))
	}
	for _, session := range f.app.conversation.sessions {
		for _, sent := range session.outgoing {
			if sent.requestIs(request) {
				at = sent.startedMS
			}
		}
	}
	return entry.Set("inputBatchId", batch).Set("sentAtMs", Num(at))
}

func (f *chatFilm) document() *Object {
	return Obj("identityId", sceneMember, "entries", slices.Clone(f.entries), "responses", slices.Clone(f.responses),
		"coverage", Obj("olderDropped", false), "capture", Obj("enabled", true))
}

// answer commits the answer of a batch.
func (f *chatFilm) answer(batch, text string) {
	frozenNowMS++
	f.entries = append(f.entries, Obj("entryId", "final-"+batch, "inputBatchId", batch, "kind", "final", "responseId", "rsp-"+batch,
		"availability", "retained", "acknowledgements", []any{}, "acknowledgementsTruncated", false))
	f.responses = append(f.responses, timelineResponse("rsp-"+batch, text, frozenNowMS))
}

// answerOther is an answer that is only for the other agent.
func (f *chatFilm) answerOther(batch, text string) {
	f.answer(batch, text)
	f.entries[len(f.entries)-1].(*Object).Set("acknowledgements", []any{Obj("identityId", timelineOther, "requestId", batch, "revision", Num(1))})
}

func (f *chatFilm) read() { applyTimeline(f.t, f.app, f.document()) }

func (f *chatFilm) phase(phase Phase) {
	since := frozenNowMS
	f.app.snapshot().Roster.Members[sceneMember].Activity = ObservedActivity{Phase: phase, SinceMS: &since}
}

// works is one answer of working.read.
func (f *chatFilm) works(batch, draft string, tool *workingTool, notes ...string) {
	f.joins(batch, nil, draft, tool, notes...)
}

// joins is works in a turn that had other batches before this one.
func (f *chatFilm) joins(batch string, before []string, draft string, tool *workingTool, notes ...string) {
	var of *string // "" is a note that Core could not tie to a message
	var turn []string
	if batch != "" {
		of, turn = &batch, append(slices.Clone(before), batch)
	}
	for _, note := range notes {
		if slices.ContainsFunc(f.view.items, func(held workingItem) bool { return held.id == note }) {
			continue
		}
		frozenNowMS++
		f.view.items = append(f.view.items, workingItem{id: note, batch: of, turn: turn, text: note + " says what comes next.", atMS: frozenNowMS})
	}
	f.view.draft, f.view.tool = draft, tool
	view := f.view
	f.app.working.views[sceneMember] = &view
	f.app.showWorking(sceneMember, &view, len(notes) > 0)
}

func (f *chatFilm) canvas() *tui.Buffer {
	return tui.EmptyBuffer(tui.NewRect(0, 0, f.size[0], f.size[1]))
}

// draw paints a frame and says by how many rows each known text moved.
func (f *chatFilm) draw() []int {
	buffer := f.canvas()
	f.app.renderFrame(buffer)
	f.screen = frameText(buffer)
	rows, moved := map[string]int{}, []int{}
	for y, line := range f.screen {
		for _, text := range chatText.FindAllString(line, -1) {
			if _, twice := rows[text]; twice {
				f.t.Errorf("%q is on the screen twice:\n%s", text, strings.Join(f.screen, "\n"))
			}
			rows[text] = y
			if before, was := f.rows[text]; was && !slices.Contains(moved, y-before) {
				moved = append(moved, y-before)
			}
		}
	}
	f.rows = rows
	return moved
}

// step is one thing that happens, and the rows that it may add.
func (f *chatFilm) step(name string, rows int, do func()) {
	f.t.Helper()
	frozenNowMS += 700
	do()
	first, again := f.draw(), f.draw()
	if !slices.Equal(first, []int{-rows}) || !slices.Equal(again, []int{0}) {
		f.t.Errorf("%s: the text moved %v rows, then %v, want %d:\n%s", name, first, again, -rows, strings.Join(f.screen, "\n"))
	}
}

func (f *chatFilm) shows(what string, want bool) {
	f.t.Helper()
	if strings.Contains(strings.Join(f.screen, "\n"), what) != want {
		f.t.Errorf("%q on the screen: want %t:\n%s", what, want, strings.Join(f.screen, "\n"))
	}
}

func chatFilms(t *testing.T, run func(t *testing.T, size [2]uint16, only bool)) {
	for _, size := range [][2]uint16{{160, 44}, {80, 60}} {
		for _, only := range []bool{false, true} {
			t.Run(fmt.Sprintf("%dx%d filter %t", size[0], size[1], only), func(t *testing.T) { run(t, size, only) })
		}
	}
}

// A message takes its place at once and keeps it in every state until the
// answer; each new thing moves the text once, by its own rows.
func TestChatMovesOnlyForWhatIsNew(t *testing.T) {
	bash := &workingTool{name: "Bash", startedAtMS: oracleNow}
	chatFilms(t, func(t *testing.T, size [2]uint16, only bool) {
		f := newChatFilm(t, size, only, 0)
		var ticket sendTicket
		f.step("send", 4, func() { ticket = beginSend(t, f.app, "question-one", frozenNowMS) })
		f.step("delivered", 0, func() {
			f.app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: delivered("one")}, what: "Message", to: "tmt-infra-lead"})
		})
		f.step("the turn starts", 0, func() { f.phase(PhaseWorking); f.works("batch", "", nil) })
		f.shows("working", true)
		f.step("a note before its message", 0, func() { f.works("batch", "", bash, "note-one") })
		f.step("the message is committed", 3, func() {
			f.entries = append(f.entries, f.input("one", "batch", timelineViewer, "Ben", "question-one"))
			f.read()
		})
		f.step("between two tools", 0, func() { f.works("batch", "", nil) })
		f.step("the second note", 1, func() { f.works("batch", "", bash, "note-two") })
		f.step("another agent writes", map[bool]int{false: 3, true: 0}[only], func() {
			f.entries = append(f.entries, f.input("other", "batch", timelineOther, "core-1", "do this too"))
			f.read()
		})
		// Below the other message, the updates have a heading of their own.
		f.step("the answer as a draft", map[bool]int{false: 3, true: 1}[only], func() { f.works("batch", "the answer-one", nil) })
		f.step("the turn ends", 0, func() { f.phase(PhaseIdle); f.works("batch", "the answer-one", nil) })
		// The heading of the answer comes above it, and the answer itself is
		// the same text on another row; everything before it stays or goes up.
		frozenNowMS += 700
		f.answer("batch", "the answer-one\n\nwith more")
		f.read()
		for _, moved := range f.draw() {
			if moved > 0 {
				t.Errorf("the answer moved the text down by %d:\n%s", moved, strings.Join(f.screen, "\n"))
			}
		}
		f.step("later", 0, func() { f.works("batch", "the answer-one", nil) })
	})
}

// What two other agents do moves nothing when the viewer left it out, at the
// bottom and further up.
func TestChatStaysWhileOtherAgentsTalk(t *testing.T) {
	for _, size := range [][2]uint16{{160, 44}, {80, 60}} {
		for _, back := range []int{0, 12} {
			t.Run(fmt.Sprintf("%dx%d back %d", size[0], size[1], back), func(t *testing.T) {
				f := newChatFilm(t, size, true, back)
				// The first report comes with an empty row above it.
				for at, batch := range []string{"one", "two"} {
					rows := 2 - at
					if back > 0 {
						rows = 0
					}
					f.step("the turn starts", 0, func() { f.phase(PhaseWorking); f.works(batch, "", nil) })
					f.step("a draft", 0, func() { f.works(batch, "note-"+batch+" says", nil) })
					f.step("a note", 0, func() { f.works(batch, "", nil, "note-"+batch) })
					f.step("their message", 0, func() {
						f.entries = append(f.entries, f.input(batch, batch, timelineOther, "core-1", "question-"+batch))
						f.read()
					})
					f.step("the last text", 0, func() { f.works(batch, "the answer-"+batch, nil) })
					f.step("the turn ends", 0, func() { f.phase(PhaseIdle); f.works(batch, "the answer-"+batch, nil) })
					f.step("the report", rows, func() { f.answer(batch, "the answer-"+batch); f.read() })
					f.shows("▸ the answer-"+batch, back == 0)
				}
				f.shows("2 hidden", true)
			})
		}
	}
}

// The reader further up keeps the row, whatever comes below.
func TestChatFurtherUpStays(t *testing.T) {
	chatFilms(t, func(t *testing.T, size [2]uint16, only bool) {
		f := newChatFilm(t, size, only, 25)
		f.step("their turn", 0, func() {
			f.phase(PhaseWorking)
			f.entries = append(f.entries, f.input("one", "batch", timelineOther, "core-1", "question-one"))
			f.read()
			f.works("batch", "the answer-one", nil, "note-one")
		})
		f.step("their answer", 0, func() { f.phase(PhaseIdle); f.answer("batch", "the answer-one"); f.read(); f.works("batch", "", nil) })
	})
}

// Two messages wait while the agent works for another agent. They keep their
// order, their place and their cards when Core commits all three at once.
func TestChatKeepsTwoMessagesForABusyAgent(t *testing.T) {
	bash := &workingTool{name: "Bash", startedAtMS: oracleNow}
	chatFilms(t, func(t *testing.T, size [2]uint16, only bool) {
		f := newChatFilm(t, size, only, 0)
		f.step("another agent's turn", 0, func() { f.phase(PhaseWorking); f.works("batch", "", bash) })
		for _, name := range []string{"one", "two"} {
			var ticket sendTicket
			f.step("send "+name, 4, func() { ticket = beginSend(t, f.app, "question-"+name, frozenNowMS) })
			f.step("delivered "+name, 0, func() {
				f.app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: delivered(name)}, what: "Message", to: "tmt-infra-lead"})
			})
		}
		order := func() {
			t.Helper()
			one, two := f.rows["question-one"], f.rows["question-two"]
			if one == 0 || two != one+4 {
				t.Errorf("the two messages are at rows %d and %d:\n%s", one, two, strings.Join(f.screen, "\n"))
			}
		}
		order()
		// The other agent's message was there first and goes above both.
		frozenNowMS += 700
		f.entries = append(f.entries, f.input("other", "batch", timelineOther, "core-1", "do this first"),
			f.input("one", "batch", timelineViewer, "Ben", "question-one"), f.input("two", "batch", timelineViewer, "Ben", "question-two"))
		f.read()
		for _, moved := range f.draw() {
			if moved > 0 || only && moved != 0 {
				t.Errorf("the commit moved the text by %d:\n%s", moved, strings.Join(f.screen, "\n"))
			}
		}
		order()
		f.step("a note", 3, func() { f.works("batch", "", bash, "note-one") })
		order()
	})
}

// pass lets time go by with one working.read each second, as the board does,
// and answers the reads of the conversation that become due. It gives the
// number of them in each second.
func (f *chatFilm) pass(seconds int, works func()) []int {
	f.t.Helper()
	return f.play(seconds, 10, works)
}

// play is pass with this many frames each second.
func (f *chatFilm) play(seconds int, frames uint64, works func()) []int {
	f.t.Helper()
	call := func(operation string, _ *Object) any {
		if operation == "capabilities" {
			return Obj("operations", []any{"responses.timeline"})
		}
		return f.document()
	}
	f.app.selected.managed = true
	counts := make([]int, seconds)
	for second := range counts {
		works()
		for range frames {
			for f.draw(); ; f.draw() {
				if _, due := f.app.selectedJob(); !due {
					break
				}
				held := *f.app.selected.requested
				projection := testProjection(&held, "")
				if held.pane != nil {
					if counts[second]++; counts[second] > 20 {
						f.t.Fatalf("second %d: the board reads without a pause", second)
					}
					page := held.pane.read(call)
					projection.pane = &page
				}
				f.app.selectedDone(held, projection)
			}
			frozenNowMS += 1000 / frames
		}
	}
	return counts
}

// A turn ends before its answer is here, or without one. The board reads on
// until it knows, at most once a second, and then stops.
func TestChatReadsOnUntilTheTurnIsSettled(t *testing.T) {
	const text = "note-half of a text"
	start := func(t *testing.T) *chatFilm {
		f := newChatFilm(t, [2]uint16{160, 44}, false, 0)
		f.entries = append(f.entries, f.input("one", "batch", timelineViewer, "Ben", "question-one"))
		f.phase(PhaseWorking)
		f.pass(3, func() { f.works("batch", text, nil) })
		f.shows(text, true)
		return f
	}
	// run ends the turn and gives the second at which the text went away.
	run := func(f *chatFilm, draft string, seconds int) (gone int) {
		f.t.Helper()
		gone = -1
		var counts []int
		for second := range seconds {
			counts = append(counts, f.pass(1, func() { f.works("batch", draft, nil) })...)
			if gone < 0 && !strings.Contains(strings.Join(f.screen, "\n"), text) {
				gone = second
			}
		}
		for second, count := range counts {
			if count > 1 || count == 0 && (gone < 0 || second < gone) || count > 0 && gone >= 0 && second > gone {
				f.t.Errorf("reads in each second: %v; the text went away in second %d", counts, gone)
				break
			}
		}
		return gone
	}
	t.Run("without an answer", func(t *testing.T) {
		f := start(t)
		f.phase(PhaseIdle)
		if gone := run(f, text, 15); gone != 10 {
			t.Errorf("the text went away in second %d", gone)
		}
	})
	t.Run("interrupted", func(t *testing.T) {
		f := start(t)
		if gone := run(f, "", 8); gone != 3 {
			t.Errorf("the text went away in second %d", gone)
		}
	})
	t.Run("failed", func(t *testing.T) {
		f := start(t)
		f.phase(PhaseIdle)
		f.entries = append(f.entries, Obj("entryId", "failed", "inputBatchId", "batch", "kind", "failure", "failure", Obj("code", "worker_error")))
		if gone := run(f, text, 5); gone != 0 {
			t.Errorf("the text went away in second %d", gone)
		}
	})
	t.Run("a late answer", func(t *testing.T) {
		f := start(t)
		f.phase(PhaseIdle)
		if gone := run(f, text, 2); gone >= 0 {
			t.Errorf("the text went away in second %d", gone)
		}
		f.answer("batch", text+", and the rest")
		if counts := f.pass(4, func() { f.works("batch", text, nil) }); !slices.Equal(counts, []int{1, 0, 0, 0}) {
			t.Errorf("reads in each second: %v", counts)
		}
		f.shows("and the rest", true)
	})
	t.Run("a note whose message never comes", func(t *testing.T) {
		f := start(t)
		f.pass(1, func() { f.works("lost", "", nil, "note-two") })
		f.shows("note-two", false)
		if counts := f.pass(3, func() { f.works("lost", "", nil) }); counts[0] != 1 || counts[2] != 0 {
			t.Errorf("reads in each second: %v", counts)
		}
		f.shows("note-two", true)
	})
}

// Core has a message before the board has its receipt. The history that is
// read in between waits, so that the message is never there twice, and is read
// again once the receipt is here.
func TestChatShowsASentMessageOnce(t *testing.T) {
	chatFilms(t, func(t *testing.T, size [2]uint16, only bool) {
		f := newChatFilm(t, size, only, 0)
		var ticket sendTicket
		f.step("send", 4, func() { ticket = beginSend(t, f.app, "question-one", frozenNowMS) })
		f.app.selected.managed, f.app.rowDetails.sentStale = true, true
		stored := Obj("requestId", "one", "preparedAtMs", Num(frozenNowMS), "text", "question-one", "truncated", false,
			"messageState", Obj("state", "waiting", "reason", Obj("text", "waiting for delivery")))
		reads := 0
		read := func() {
			for f.draw(); ; f.draw() {
				if _, due := f.app.selectedJob(); !due {
					return
				}
				if reads++; reads > 20 {
					t.Fatal("the board reads without a pause")
				}
				held := *f.app.selected.requested
				projection := testProjection(&held, "")
				if held.sent {
					projection.sent = []*Object{stored}
				}
				if held.pane != nil {
					projection.pane = &paneObservation{kind: observationObserved, page: held.pane.held}
				}
				f.app.selectedDone(held, projection)
			}
		}
		f.step("Core has it", 0, read)
		if reads == 0 || !f.app.rowDetails.sentStale {
			t.Errorf("%d reads; the history waits: %t", reads, f.app.rowDetails.sentStale)
		}
		f.step("the receipt", 0, func() {
			f.app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: delivered("one")}, what: "Message", to: "tmt-infra-lead"})
		})
		f.step("the history", 0, read)
		if f.app.rowDetails.sentStale {
			t.Error("the history was not read again")
		}
	})
}

// With "You + agent", the only updates are those of turns that the viewer
// asked for, and they stand with their turn. No others stay below the chat.
func TestChatUpdatesLeaveWithTheirTurn(t *testing.T) {
	bash := &workingTool{name: "Bash", startedAtMS: oracleNow}
	other := func(f *chatFilm, batch string) {
		f.entries = append(f.entries, f.input(batch, batch, timelineOther, "core-1", "do this for "+batch))
	}
	mine := func(f *chatFilm, batch string) {
		f.entries = append(f.entries, f.input(batch, batch, timelineViewer, "Ben", "question-"+batch))
	}
	type play struct {
		name string
		only bool // from the start
		run  func(f *chatFilm)
	}
	// quiet is a turn whose notes are never there, while it runs and after.
	quiet := func(f *chatFilm, batch string, notes ...string) {
		f.t.Helper()
		f.phase(PhaseWorking)
		f.refresh(1, func() { f.works(batch, "", bash, notes...) })
		f.refresh(3, func() { f.works(batch, "", nil) })
		for _, note := range notes {
			f.shows(note, false)
		}
		f.phase(PhaseIdle)
		f.refresh(3, func() { f.works(batch, "", nil) })
		for _, note := range notes {
			f.shows(note, false)
		}
	}
	// unknown is a turn of which the page does not say who asked for it: its
	// notes are there while it runs, and not at the end of an idle chat.
	unknown := func(f *chatFilm, batch string, notes ...string) {
		f.t.Helper()
		f.phase(PhaseWorking)
		f.refresh(1, func() { f.works(batch, "", bash) })
		f.refresh(3, func() { f.works(batch, "", nil, notes...) })
		for _, note := range notes {
			f.shows(note, true)
		}
		f.phase(PhaseIdle)
		frozenNowMS += draftHoldMS
		f.refresh(1, func() { f.works(batch, "", nil) })
		for _, note := range notes {
			f.shows(note, false)
		}
	}
	for _, p := range []play{
		{"the turn of another agent", true, func(f *chatFilm) {
			other(f, "one")
			quiet(f, "one", "note-a", "note-b", "note-c")
			f.answer("one", "the answer-one")
			f.refresh(2, func() { f.works("one", "", nil) })
			f.shows("note-", false)
		}},
		{"a message outside the page", true, func(f *chatFilm) { unknown(f, "gone", "note-a", "note-b") }},
		{"no batch, after the answer", true, func(f *chatFilm) {
			mine(f, "one")
			f.answer("one", "the answer-one")
			unknown(f, "", "note-a", "note-b")
		}},
		{"work that nobody asked for", true, func(f *chatFilm) { unknown(f, "", "note-a", "note-b") }},
		{"a board opened later", true, func(f *chatFilm) {
			other(f, "one")
			f.answer("one", "the answer-one")
			f.phase(PhaseIdle)
			f.refresh(3, func() { f.works("", "", nil) })
			f.view.items = nil
			f.works("", "", nil, "note-a", "note-b")
			f.refresh(3, func() { f.works("", "", nil) })
			f.shows("note-", false)
		}},
		{"the filter comes on in the middle", false, func(f *chatFilm) {
			other(f, "one")
			f.phase(PhaseWorking)
			f.refresh(2, func() { f.works("one", "", bash) })
			f.refresh(1, func() { f.works("one", "", bash, "note-a") })
			f.shows("note-a", true)
			f.app.toggleOnlyUs()
			quiet(f, "one", "note-b")
			f.shows("note-a", false)
			f.answer("one", "the answer-one")
			f.refresh(2, func() { f.works("one", "", nil) })
			f.shows("note-", false)
		}},
		{"the viewer's own turn", true, func(f *chatFilm) {
			mine(f, "one")
			f.phase(PhaseWorking)
			f.refresh(2, func() { f.works("one", "", bash) })
			f.refresh(1, func() { f.works("one", "", bash, "note-a") })
			f.shows("note-a", true)
			f.answer("one", "the answer-one")
			f.phase(PhaseIdle)
			f.refresh(2, func() { f.works("one", "", nil) })
			other(f, "two")
			quiet(f, "two", "note-b")
			f.answer("two", "the answer-two")
			f.refresh(2, func() { f.works("two", "", nil) })
			f.shows("note-b", false)
			f.above("question-one", "note-a", "the answer-one")
		}},
		{"the viewer joins the turn of another agent", true, func(f *chatFilm) {
			other(f, "one")
			quiet(f, "one", "note-a")
			f.entries = append(f.entries, f.input("joined", "one", timelineViewer, "Ben", "question-one"))
			f.phase(PhaseWorking)
			f.refresh(2, func() { f.works("one", "", bash) })
			f.refresh(1, func() { f.works("one", "", bash, "note-b") })
			same := func() {
				f.t.Helper()
				f.shows("note-a", false)
				f.shows("note-b", true)
			}
			same()
			// The filter off and on again gives the same chat.
			f.app.toggleOnlyUs()
			f.draw()
			f.shows("note-a", true)
			f.app.toggleOnlyUs()
			f.draw()
			same()
			f.answer("one", "the answer-one")
			f.phase(PhaseIdle)
			f.refresh(2, func() { f.works("one", "", nil) })
			same()
			f.above("question-one", "note-b", "the answer-one")
		}},
		{"the viewer's message begins its own batch in the turn of another agent", true, func(f *chatFilm) {
			other(f, "one")
			quiet(f, "one", "note-a")
			f.phase(PhaseWorking)
			mine(f, "two")
			f.refresh(2, func() { f.joins("two", []string{"one"}, "", bash, "note-b") })
			f.shows("note-a", false)
			f.shows("● note-b", true)
			f.answer("two", "the answer-two")
			f.phase(PhaseIdle)
			f.refresh(2, func() { f.works("two", "", nil) })
			f.shows("note-a", false)
			f.above("question-two", "note-b", "the answer-two")
		}},
		{"another agent joins the viewer's own turn", true, func(f *chatFilm) {
			mine(f, "one")
			f.phase(PhaseWorking)
			f.refresh(2, func() { f.works("one", "", bash, "note-a") })
			other(f, "two")
			f.refresh(2, func() { f.joins("two", []string{"one"}, "", bash, "note-b") })
			f.shows("note-a", true)
			f.shows("● note-b", true)
			f.answer("two", "the answer-two")
			f.phase(PhaseIdle)
			f.refresh(2, func() { f.works("two", "", nil) })
			f.above("question-one", "note-a", "note-b", "the answer-two")
		}},
		{"opened after the viewer's message joined, with a batch that has no message", true, func(f *chatFilm) {
			other(f, "one")
			f.entries = append(f.entries, f.input("joined", "one", timelineViewer, "Ben", "question-one"))
			f.phase(PhaseWorking)
			f.refresh(1, func() { f.joins("two", []string{"one"}, "", bash) })
			f.refresh(3, func() { f.joins("two", []string{"one"}, "", bash, "note-a") })
			f.shows("● note-a", true)
			f.answer("two", "the answer-two")
			f.phase(PhaseIdle)
			f.refresh(2, func() { f.works("two", "", nil) })
			f.above("question-one", "note-a", "the answer-two")
		}},
		{"opened in the middle of such a turn", true, func(f *chatFilm) {
			mine(f, "one")
			other(f, "two")
			f.phase(PhaseWorking)
			f.view.items = []workingItem{{id: "note-b", batch: ptr("two"), text: "note-b says what comes next."}} // Core read no beginning
			f.works("two", "", bash)
			f.app.workingChanged(sceneMember, f.app.working.views[sceneMember], true)
			f.refresh(2, func() { f.works("two", "", bash) })
			f.shows("● note-b", true)
			// The next turn is only the other agent's.
			f.answer("two", "the answer-two")
			f.phase(PhaseIdle)
			f.refresh(2, func() { f.works("two", "", nil) })
			f.above("question-one", "note-b", "the answer-two")
			other(f, "three")
			quiet(f, "three", "note-c")
		}},
		{"notes without a batch, others asked, then the viewer's message joins", true, func(f *chatFilm) {
			other(f, "one")
			f.phase(PhaseWorking)
			f.refresh(2, func() { f.works("", "", bash, "note-a") })
			f.shows("note-a", false)
			mine(f, "two")
			f.refresh(2, func() { f.works("", "", bash, "note-b") })
			f.shows("● note-b", true)
			other(f, "three")
			f.refresh(2, func() { f.works("", "", bash, "note-c") })
			f.shows("● note-c", true)
		}},
		{"the viewer's own turn, interrupted", true, func(f *chatFilm) {
			mine(f, "one")
			f.phase(PhaseWorking)
			f.refresh(3, func() { f.works("one", "", bash) })
			f.refresh(1, func() { f.works("one", "", bash, "note-a") })
			f.phase(PhaseIdle)
			f.refresh(3, func() { f.works("one", "", nil) })
			other(f, "two")
			quiet(f, "two", "note-b")
			mine(f, "three")
			f.answer("three", "the answer-three")
			f.refresh(2, func() { f.works("three", "", nil) })
			f.above("question-one", "note-a", "question-three", "the answer-three")
		}},
	} {
		for _, size := range [][2]uint16{{160, 44}, {80, 60}} {
			t.Run(fmt.Sprintf("%s %dx%d", p.name, size[0], size[1]), func(t *testing.T) { p.run(newChatFilm(t, size, p.only, 0)) })
		}
	}
}

// An interrupt ends a turn without a word to Core, which then files the next
// message under the turn before its own (seen with the fake agent of QA). The
// notes of such a turn never stand at the end of the chat of an idle agent.
func TestChatHasNothingLiveWhenTheAgentIsIdle(t *testing.T) {
	bash := &workingTool{name: "Bash", startedAtMS: oracleNow}
	ask := func(f *chatFilm, request, filed string) {
		f.entries = append(f.entries, f.input(request, filed, timelineViewer, "Ben", "question-"+request))
	}
	idle := func(f *chatFilm) {
		f.t.Helper()
		f.phase(PhaseIdle)
		for _, seconds := range []uint64{1, 14, 30} {
			frozenNowMS += (seconds - 1) * 1000 // nothing is due in between
			f.refresh(1, func() { f.works("", "", nil) })
			f.shows("● note", false)
			// "Update" may only head what came before a later message.
			last := 0
			for text, row := range f.rows {
				if !strings.HasPrefix(text, "note-") {
					last = max(last, row)
				}
			}
			if below := strings.Join(f.screen[last:], "\n"); strings.Contains(below, "Update") {
				f.t.Errorf("updates at the end of the chat:\n%s", below)
			}
		}
	}
	for _, p := range []struct {
		name string
		run  func(f *chatFilm)
	}{
		{"two interrupted turns, then an answered one", func(f *chatFilm) {
			f.phase(PhaseWorking)
			ask(f, "one", "one")
			f.refresh(3, func() { f.works("one", "", bash) })
			f.refresh(1, func() { f.works("one", "", nil, "note-a") })
			ask(f, "two", "one")
			f.refresh(3, func() { f.works("two", "", bash) })
			f.refresh(3, func() { f.works("two", "", nil, "note-b") })
			ask(f, "three", "two")
			f.refresh(3, func() { f.works("three", "", bash) })
			f.refresh(1, func() { f.works("three", "", nil, "note-c") })
			f.answer("three", "the answer-three")
			idle(f)
			f.above("question-one", "question-two", "note-b", "note-c", "the answer-three")
			f.above("question-one", "note-a", "note-b")
		}},
		{"a message right after the interrupt", func(f *chatFilm) {
			f.phase(PhaseWorking)
			ask(f, "one", "one")
			f.refresh(3, func() { f.works("one", "", bash) })
			f.works("two", "", nil, "note-b") // not in the chat before its message is known
			frozenNowMS++
			ticket := beginSend(f.t, f.app, "question-three", frozenNowMS)
			f.app.finishedSend(sendCompleted{ticket: &ticket, outcome: sendOutcome{accepted: delivered("three")}, what: "Message", to: "tmt-infra-lead"})
			ask(f, "three", "two")
			f.answer("three", "the answer-three")
			idle(f)
			f.above("question-one", "note-b", "question-three", "the answer-three")
		}},
		{"opened again", func(f *chatFilm) {
			ask(f, "one", "one")
			ask(f, "two", "one")
			ask(f, "three", "two")
			f.works("", "", nil, "note-a", "note-b")
			f.works("three", "", nil, "note-c")
			f.answer("three", "the answer-three")
			idle(f)
			f.shows("note-a", false)
			f.shows("note-b", false)
			f.above("question-three", "note-c", "the answer-three")
			// The next turn does not bring them back.
			f.phase(PhaseWorking)
			f.refresh(3, func() { f.works("", "", bash) })
			f.shows("note-a", false)
		}},
		{"opened again after an interrupt", func(f *chatFilm) {
			ask(f, "one", "one")
			f.works("", "", nil, "note-a", "note-b")
			idle(f)
			f.shows("note-", false)
		}},
		{"interrupted, and nothing after it", func(f *chatFilm) {
			f.phase(PhaseWorking)
			ask(f, "one", "one")
			f.refresh(3, func() { f.works("one", "", bash) })
			f.refresh(1, func() { f.works("one", "", nil, "note-a", "note-b") })
			f.shows("● note-b", true)
			idle(f)
			f.above("question-one", "note-a", "note-b")
		}},
		{"a reply that was not captured", func(f *chatFilm) {
			f.phase(PhaseWorking)
			ask(f, "one", "one")
			f.refresh(3, func() { f.works("one", "", bash) })
			f.refresh(1, func() { f.works("one", "", nil, "note-a") })
			f.entries = append(f.entries, Obj("entryId", "failed-one", "inputBatchId", "one", "kind", "failure", "failure", Obj("code", "worker_error")))
			idle(f)
			f.above("question-one", "note-a")
		}},
		{"a new turn before the roster knows it", func(f *chatFilm) {
			for _, batch := range []string{"", "elsewhere"} { // neither names a message in the page
				first, next := "note-x"+batch, "note-y"+batch
				f.phase(PhaseIdle)
				frozenNowMS += 29_000
				f.refresh(1, func() { f.works("", "", nil) })
				f.refresh(1, func() { f.works(batch, "", nil, first) })
				f.refresh(3, func() { f.works("", "", nil) })
				f.shows(first, false)
				f.phase(PhaseWorking)
				f.refresh(1, func() { f.works("", "", bash) })
				f.shows("● "+first, true)
				f.refresh(1, func() { f.works(batch, "", bash, next) })
				f.refresh(3, func() { f.works("", "", bash) })
				f.shows("○ "+first, true)
				f.shows("● "+next, true)
				idle(f)
				f.shows("note-", false)
			}
		}},
		{"opened while a turn runs", func(f *chatFilm) {
			ask(f, "one", "one")
			ask(f, "two", "two")
			f.phase(PhaseWorking)
			f.works("", "", bash, "note-a")
			f.refresh(3, func() { f.works("", "", bash) })
			f.shows("● note-a", true) // nobody knows its turn: not hidden on a guess
			f.refresh(1, func() { f.works("two", "", bash, "note-b") })
			f.shows("note-a", false)
			f.shows("● note-b", true)
			f.answer("two", "the answer-two")
			f.refresh(1, func() { f.works("", "", nil) })
			f.shows("note-a", false)
			idle(f)
			f.above("question-two", "note-b", "the answer-two")
		}},
		{"work that nobody asked for", func(f *chatFilm) {
			f.phase(PhaseWorking)
			f.refresh(3, func() { f.works("", "", bash) })
			f.refresh(1, func() { f.works("", "", nil, "note-a") })
			f.shows("● note-a", true)
			idle(f)
			f.shows("note-", false)
		}},
	} {
		for _, only := range []bool{false, true} {
			for _, size := range [][2]uint16{{160, 44}, {60, 80}} {
				t.Run(fmt.Sprintf("%s %dx%d filter %t", p.name, size[0], size[1], only), func(t *testing.T) { p.run(newChatFilm(t, size, only, 0)) })
			}
		}
	}
}

// refresh is pass after a change that the board was told of, with few frames:
// only what is there in the end counts.
func (f *chatFilm) refresh(seconds int, works func()) {
	f.t.Helper()
	f.app.snapshotApplied()
	f.play(seconds, 2, works)
}

// above checks that these texts are on the screen, one below the other.
func (f *chatFilm) above(texts ...string) {
	f.t.Helper()
	for index, text := range texts {
		row, here := f.rows[text]
		if !here || index > 0 && row <= f.rows[texts[index-1]] {
			f.t.Errorf("want %q one below the other:\n%s", texts, strings.Join(f.screen, "\n"))
			return
		}
	}
}

// Without the header above it, the view holds on to the next one in view. At
// the top too, unless Home went there: an older page then begins there.
func TestViewportFindsItsPlace(t *testing.T) {
	transcript := func(anchors ...string) *renderedTranscript {
		r := &renderedTranscript{anchors: anchors, starts: map[string]int{}}
		for row, key := range anchors {
			if key != "" {
				r.starts[key] = row
			}
		}
		return r
	}
	old := transcript("", "b", "", "c", "", "d")
	for _, tc := range []struct {
		name      string
		row, want int
		home      bool
		next      *renderedTranscript
	}{
		{"Home goes on into the older page", 0, 0, true, transcript("", "a", "", "b", "", "c", "", "d")},
		{"older page at the top", 0, 2, false, transcript("", "a", "", "b", "", "c", "", "d")},
		{"older page further down", 1, 3, false, transcript("", "a", "", "b", "", "c", "", "d")},
		{"the header above is gone", 2, 1, false, transcript("", "", "c", "", "d")},
	} {
		view := transcriptViewport{rows: 4, top: tc.home}
		view.selectRow(old, tc.row)
		if got := view.restore(tc.next, -1); got != tc.want {
			t.Errorf("%s: row %d, want %d", tc.name, got, tc.want)
		}
	}
}

// The steps of an agent stand where they were written, among the messages that
// came into its turn and in turns that nobody looked at: the same while it
// works, afterwards and in a board that is opened later (#9489).
func TestStepsStandWhereTheyWereWritten(t *testing.T) {
	bash := &workingTool{name: "Bash", startedAtMS: oracleNow}
	order := []string{"question-one", "note-a", "question-two", "note-b", "question-three", "note-c"}
	for name, batches := range map[string][3]string{"own batches": {"one", "two", "three"}, "one batch": {"one", "one", "one"}} {
		for _, later := range []bool{false, true} {
			t.Run(fmt.Sprintf("joined, %s, opened later %t", name, later), func(t *testing.T) {
				f := newChatFilm(t, [2]uint16{160, 60}, false, 0)
				see := func(rows int, do func()) {
					if do(); !later {
						f.refresh(rows, func() {})
					}
				}
				f.phase(PhaseWorking)
				for index, request := range []string{"one", "two", "three"} {
					see(1, func() {
						f.entries = append(f.entries, f.input(request, batches[index], timelineViewer, "Ben", "question-"+request))
					})
					see(1, func() { f.joins(batches[index], batches[:index], "", bash, "note-"+string(rune('a'+index))) })
				}
				f.refresh(2, func() {})
				f.above(order...)
				f.answer(batches[2], "the answer-three")
				f.phase(PhaseIdle)
				f.refresh(2, func() { f.works(batches[2], "", nil) })
				f.above(append(order, "the answer-three")...)
			})
		}
	}
	t.Run("turns that nobody looked at", func(t *testing.T) {
		f := newChatFilm(t, [2]uint16{160, 60}, false, 0)
		var want []string
		for index, request := range []string{"one", "two", "three"} {
			note := "note-" + string(rune('a'+index))
			f.entries = append(f.entries, f.input(request, request, timelineViewer, "Ben", "question-"+request))
			f.joins(request, nil, "", nil, note)
			f.answer(request, "the answer-"+request)
			want = append(want, "question-"+request, note, "the answer-"+request)
		}
		f.phase(PhaseIdle)
		f.refresh(2, func() {})
		f.above(want...)
	})
}

// The oldest notes of a long turn are folded, also where a message parts it.
func TestTheOldestNotesOfATurnAreFolded(t *testing.T) {
	for _, untimed := range []bool{false, true} {
		t.Run(fmt.Sprintf("without times %t", untimed), func(t *testing.T) {
			f := newChatFilm(t, [2]uint16{160, 60}, false, 0)
			f.phase(PhaseWorking)
			f.entries = append(f.entries, f.input("one", "one", timelineViewer, "Ben", "question-one"))
			f.joins("one", nil, "", nil, "note-a", "note-b", "note-c")
			f.refresh(2, func() {})
			f.entries = append(f.entries, f.input("two", "one", timelineViewer, "Ben", "question-two"))
			f.joins("one", nil, "", nil, "note-d", "note-e", "note-f", "note-g")
			session := f.app.conversation.sessions[*f.app.conversation.active]
			if untimed {
				for index := range session.working.items {
					session.working.items[index].atMS = 0
				}
			}
			f.refresh(2, func() {})
			f.answer("one", "the answer-one")
			f.phase(PhaseIdle)
			f.refresh(2, func() { f.works("one", "", nil) })
			f.above("question-two", "note-d", "note-e", "note-f", "note-g", "the answer-one")
			chat := strings.Join(f.chat(), "\n")
			for _, note := range []string{"note-a", "note-b", "note-c"} {
				if strings.Contains(chat, note) {
					t.Errorf("%s is not folded:\n%s", note, chat)
				}
			}
			f.app.focus = 1
			if !f.app.toggleUpdates(nil) {
				t.Fatal("the folded notes cannot be shown")
			}
			f.refresh(2, func() {})
			if chat := strings.Join(f.chat(), "\n"); !strings.Contains(chat, "note-a") || !strings.Contains(chat, "note-c") {
				t.Errorf("Show all does not show them:\n%s", chat)
			}
		})
	}
}
