package ops

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Parse retained pages at Core's page size before joining them. Each turn
// contributes two messages, one input and one retained final.
func transcriptPage(t *testing.T, start, turns int) *timelinePage {
	t.Helper()
	doc := jumpDocument(0)
	var entries, responses []any
	for i := start; i < start+turns; i++ {
		req, answer := fmt.Sprintf("ask-%05d", i), fmt.Sprintf("rsp_%d", i+1)
		entries = append(entries, incidentInput(req, timelineViewer, "Ben", "Question "+req), timelineFinalEntry("stop-"+req, answer, timelineViewer, req, uint64(i+1)))
		responses = append(responses, timelineResponse(answer, "Answer "+req+" with **details**.\nChecks passed.", oracleNow-3600000+uint64(i)))
	}
	doc.Set("entries", entries)
	doc.Set("responses", responses)
	p := parseTimeline(sceneMember, doc)
	if p == nil {
		t.Fatal("invalid retained page")
	}
	return p
}

func windowBoard(t *testing.T, n int) (*BoardSession, *convSession) {
	t.Helper()
	a := timelineSetup(t, boardLooks()[0].look, jumpDocument(1), false)
	s := a.conversation.sessions[*a.conversation.active]
	page := transcriptPage(t, 0, 25)
	for i := 25; i < n/2; i += 25 {
		page = joinTimeline(page, transcriptPage(t, i, 25))
	}
	s.paneOutput = paneObservation{kind: observationObserved, page: timelineObservation(page)}
	s.stale = true
	a.selected.managed = true
	if plan := a.conversationRead(); plan != nil {
		a.applyConversation(*plan, testProjection(plan, ""))
	}
	if a.conversationRefresh(*a.workspace.Selected) != refreshCurrent {
		t.Fatal("conversation not current")
	}
	b := &BoardSession{app: a}
	b.Draw(200, 60)
	if len(s.rendered.timelineSpans) < n/2 || a.conversation.responseArea == nil {
		t.Fatalf("missing bodies %d", len(s.rendered.timelineSpans))
	}
	a.selectedJob()
	return b, s
}

func TestWheelReusesPaintStorage(t *testing.T) {
	b, s := windowBoard(t, 100)
	a := b.app
	a.snapshot().Preferences.LiveBoardOff = false
	a.rosterGen = 1
	draw := func() *tui.Buffer { return b.Draw(160, 40) }
	first := draw()
	area := *a.conversation.responseArea
	wheel := func(kind tui.MouseEventKind) {
		b.Input(tui.Event{Kind: tui.EventMouse, Mouse: tui.MouseEvent{Kind: kind, Column: area.X + 3, Row: area.Y + 3}})
	}
	original := a.scrollOffset(PaneReplies)
	rendered := s.rendered
	cols := &a.columns.slots[0]
	wheel(tui.MouseScrollUp)
	second := draw()
	if a.scrollOffset(PaneReplies) >= original || len(tui.Diff(first, second)) == 0 {
		t.Fatal("wheel did not move the painted transcript")
	}
	held := slices.Clone(second.Content)
	// An old terminal diff may have invalidated cells in the retired frame.
	first.Content[0] = tui.BufferCell{Symbol: "stale", Skip: true, Modifier: tui.ModifierReversed}
	wheel(tui.MouseScrollDown)
	third := draw()
	if &third.Content[0] != &first.Content[0] || !slices.Equal(second.Content, held) || third.Content[0].Skip || third.Content[0].Symbol == "stale" {
		t.Fatal("paint must reset and reuse only the retired storage")
	}
	if a.scrollOffset(PaneReplies) != original || s.rendered != rendered || cols != &a.columns.slots[0] {
		t.Fatal("wheel rebuilt the transcript or the unchanged Agents geometry")
	}
	if _, ok := a.selectedJob(); ok {
		t.Fatal("wheel requested a selected read")
	}
	// Measure one input and full paint per sample. Alternating direction
	// keeps the reader moving instead of measuring a clamped viewport.
	next := tui.MouseScrollUp
	allocs := testing.AllocsPerRun(30, func() {
		before := a.scrollOffset(PaneReplies)
		wheel(next)
		draw()
		if a.scrollOffset(PaneReplies) == before {
			t.Fatal("wheel did not move during allocation measurement")
		}
		if next == tui.MouseScrollUp {
			next = tui.MouseScrollDown
		} else {
			next = tui.MouseScrollUp
		}
	})
	t.Logf("160x40 live board, 100 messages: %.0f allocations per wheel frame", allocs)
	// Leave room over ~550 while catching repeated work in stationary regions.
	if allocs > 725 {
		t.Fatalf("wheel frame allocated %.0f times, limit 725", allocs)
	}

	old := a.columns.area
	previousSlots := slices.Clone(a.columns.slots)
	a.snapshot().LabelsPresent = !a.snapshot().LabelsPresent
	draw()
	if slices.Equal(previousSlots, a.columns.slots) || !slices.Equal(a.columns.slots, agentsSlots(old, a.snapshot().LabelsPresent)) {
		t.Fatal("label change kept stale columns")
	}
	resized := b.Draw(126, 36)
	if resized.Area != tui.NewRect(0, 0, 126, 36) || a.columns.area == old || !slices.Equal(a.columns.slots, agentsSlots(a.columns.area, a.columns.labels)) {
		t.Fatal("resize kept stale frame or columns")
	}
}

func TestTranscriptWindowCost(t *testing.T) {
	for _, action := range []string{"scroll", "select"} {
		var small float64
		for _, size := range []int{100, 5000} {
			b, s := windowBoard(t, size)
			a := b.app
			area := *a.conversation.responseArea
			events := [2]tui.Event{}
			for i, kind := range []tui.MouseEventKind{tui.MouseScrollUp, tui.MouseScrollDown} {
				events[i] = tui.Event{Kind: tui.EventMouse, Mouse: tui.MouseEvent{Kind: kind, Column: area.X + 4, Row: area.Y + 4}}
			}
			if action == "select" {
				events = [2]tui.Event{tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyRight}, tui.KeyModShift), tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyLeft}, tui.KeyModShift)}
			}
			before := a.scrollOffset(PaneReplies)
			b.Input(events[0])
			b.Draw(200, 60)
			if action == "scroll" && before <= a.scrollOffset(PaneReplies) || action == "select" && (a.conversation.selection == nil || !a.conversation.selection.hasRange()) {
				t.Fatalf("%s had no effect", action)
			}
			reads, frames := 0, 0
			var paint time.Duration
			rendered := s.rendered
			allocs := testing.AllocsPerRun(20, func() {
				b.Input(events[(frames+1)%2])
				start := time.Now()
				b.Draw(200, 60)
				paint += time.Since(start)
				if _, ok := a.selectedJob(); ok {
					reads++
				}
				frames++
			})
			t.Logf("%s %d messages 200x60: %.3f ms/paint %.0f allocs/step %d selected reads in %d frames", action, size, float64(paint)/float64(time.Millisecond)/float64(frames), allocs, reads, frames)
			if reads != 0 || s.rendered != rendered {
				t.Errorf("steady %s requested reads or rebuilt transcript", action)
			}
			if size == 100 {
				small = allocs
			} else if allocs > small*1.15 {
				t.Errorf("%s allocations scale with history %.0f vs %.0f", action, allocs, small)
			}
		}
	}
}

func TestTranscriptVisibleAcknowledgments(t *testing.T) {
	a := timelineSetup(t, boardLooks()[0].look, jumpDocument(22), false)
	a.kept.supported, a.kept.addSupport = ptr(true), ptr(true)
	b := &BoardSession{app: a}
	b.Input(tui.Event{Kind: tui.EventFocusLost})
	frame := b.Draw(160, 36)
	if !bufferContains(frame, "Answer 21") || bufferContains(frame, "Answer 0:") {
		t.Fatal("expected only recent answers in the viewport")
	}
	checkEmpty := func() {
		t.Helper()
		if got := a.unread.writer.updates; len(got) != 0 {
			t.Fatalf("hidden answers queued: %v", got)
		}
	}
	checkEmpty()
	b.Input(tui.KeyInputEvent(tui.CharKey('K'), 0))
	b.Input(tui.Event{Kind: tui.EventFocusGained})
	frame = b.Draw(160, 36)
	if a.kept.picker == nil || !bufferContains(frame, "Keep a message") {
		t.Fatal("picker not shown")
	}
	checkEmpty()
	b.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, 0))
	a.focus = 0
	b.Draw(160, 36)
	checkEmpty()
	a.focus = 1
	frame = b.Draw(160, 36)
	updates := a.unread.writer.updates
	if answer, ok := updates[ackKey{timelineViewer, "ask-21"}]; !ok || answer.revision != 22 || !bufferContains(frame, "Answer 21") {
		t.Fatalf("last visible answer missing %+v", updates)
	}
	if _, ok := updates[ackKey{timelineViewer, "ask-0"}]; ok {
		t.Fatal("offscreen answer marked read")
	}
	pressKey(a, tui.KeyHome, 0)
	frame = b.Draw(160, 36)
	if answer, ok := a.unread.writer.updates[ackKey{timelineViewer, "ask-0"}]; !ok || answer.revision != 1 || !bufferContains(frame, "Answer 0:") {
		t.Fatal("Home did not expose and acknowledge the first answer")
	}
}

func TestTranscriptOlderPagePreservesViewport(t *testing.T) {
	b, s := windowBoard(t, 100)
	a := b.app
	s.paneOutput.page.timeline.nextBefore = ptr("older-key")
	pressKey(a, tui.KeyHome, 0)
	b.Draw(200, 60)
	job, ok := a.selectedJob()
	if !ok || job.slot != selectedSlot {
		t.Fatal("Home must request older answers on selected lane")
	}
	plan := a.selected.requested.pane
	if plan == nil || plan.before == nil || plan.before.timeline == nil || *plan.before.timeline != "older-key" {
		t.Fatalf("wrong cursor %+v", plan)
	}
	doc := jumpDocument(3)
	core := fakeTMT(t, `case "$(cat)" in
 *capabilities*) echo '{"operations":["responses.timeline"]}' ;;
 *responses.timeline*older-key*|*older-key*responses.timeline*) printf '%s\n' '`+Encode(doc)+`' ;;
 *) exit 9 ;;
 esac`)
	result := job.Run(core)
	// A wheel move after dispatch, before the older page arrives.
	area := *a.conversation.responseArea
	b.Input(tui.Event{Kind: tui.EventMouse, Mouse: tui.MouseEvent{Kind: tui.MouseScrollDown, Column: area.X + 4, Row: area.Y + 4}})
	b.Draw(200, 60)
	key, delta := s.viewport.key, s.viewport.delta
	old := a.scrollOffset(PaneReplies)
	if old == 0 || key == "" {
		t.Fatalf("missing scroll anchor at %d", old)
	}
	b.Apply(result)
	b.Draw(200, 60)
	if len(s.paneOutput.page.timeline.entries) != 106 || a.scrollOffset(PaneReplies) <= old || s.viewport.key != key || s.viewport.delta != delta {
		t.Fatalf("lost viewport at %d -> %d, %q/%d -> %q/%d, entries %d failure %v", old, a.scrollOffset(PaneReplies), key, delta, s.viewport.key, s.viewport.delta, len(s.paneOutput.page.timeline.entries), s.paneFailure)
	}
	if newMessages(s) != 0 {
		t.Fatal("older answers counted as new arrivals")
	}
	b.Draw(156, 48)
	if s.viewport.key != key || s.viewport.delta != delta {
		t.Fatal("resize lost retained anchor")
	}
	held := s.paneOutput.page
	a.applyAnswerRead(*plan, paneObservation{kind: observationUnavailable})
	if s.paneOutput.page != held || s.paneFailure != answerOK || a.paneOutputPlan() != nil {
		t.Fatal("obsolete result changed the admitted page")
	}
	doc.Set("nextBefore", "older-key")
	if page := plan.acquireTimeline(func(string, *Object) any { return doc }); page != nil {
		t.Fatal("accepted a cursor that did not advance")
	}
}

func TestTalkPositionTrack(t *testing.T) {
	for _, width := range []uint16{80, 160, 188} {
		a := timelineSetup(t, studioLook(boardLooks()[0].look), jumpDocument(25), false)
		draw := func() string { return screenOf(a, width, 36) }
		draw()
		tr := a.conversation.track
		if tr == nil || tr.limit < 20 {
			t.Fatalf("missing seek track at %d", width)
		}
		clickAt(a, tr.area)
		draw()
		if a.scrollOffset(PaneReplies) != 0 || a.conversation.jumpHit == nil {
			t.Fatal("did not seek earlier")
		}
		tr = a.conversation.track
		if tr == nil || tr.area.Right() > a.conversation.jumpHit.X {
			t.Fatal("track overlaps jump")
		}
		at := tr.area
		at.X += at.Width / 2
		clickAt(a, at)
		draw()
		offset := a.scrollOffset(PaneReplies)
		if offset <= tr.limit/3 || offset > tr.limit*2/3 {
			t.Fatalf("did not reach middle: %d / %d", offset, tr.limit)
		}
		tr = a.conversation.track
		before := a.workspace.Selected
		a.workspace.Selected = nil
		clickAt(a, tr.area)
		if a.scrollOffset(PaneReplies) != offset {
			t.Fatal("stale track moved another chat")
		}
		a.workspace.Selected = before
		draw()
		end := a.conversation.track.area
		end.X = end.Right() - 1
		clickAt(a, end)
		draw()
		if a.conversation.jumpHit != nil || !a.conversation.sessions[tr.key].follow {
			t.Fatal("did not follow at tail")
		}
	}
}
