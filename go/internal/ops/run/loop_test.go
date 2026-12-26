package run

import (
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// fakeBoard records what the loop asks of it. Tick and Apply say whether
// anything visible changed, as the real board does.
type fakeBoard struct {
	watches                bool
	inputs, applied, ticks int
	// takesText: plain text goes into a draft now.
	takesText       bool
	tickChanges     bool
	applyChanges    bool
	quitAfterInputs int
	wheel           int
	seen            []tui.Event
}

func (f *fakeBoard) TakeJobs() []ops.LaneJob               { return nil }
func (f *fakeBoard) RunJobs() []ops.LaneJob                { return nil }
func (f *fakeBoard) ReadJobs() []ops.LaneJob               { return nil }
func (f *fakeBoard) WantsReload() bool                     { return false }
func (f *fakeBoard) ViewJob(time.Time) (ops.LaneJob, bool) { return ops.LaneJob{}, false }
func (f *fakeBoard) WatchJob(time.Time) (ops.LaneJob, bool) {
	return ops.LaneJob{}, f.watches
}
func (f *fakeBoard) Quit() bool                          { return f.quitAfterInputs > 0 && f.inputs >= f.quitAfterInputs }
func (f *fakeBoard) ReloadDue(time.Time, time.Time) bool { return false }
func (f *fakeBoard) OverlayOpen() bool                   { return false }
func (f *fakeBoard) Refresh() *time.Duration             { return nil }
func (f *fakeBoard) AnimationDelay() time.Duration       { return 0 }
func (f *fakeBoard) Animate(uint64) *tui.Buffer          { return nil }
func (f *fakeBoard) SetKeyboardEnhanced(bool)            {}
func (f *fakeBoard) TakesText() bool                     { return f.takesText }
func (f *fakeBoard) Apply(ops.BoardEvent) bool           { f.applied++; return f.applyChanges }
func (f *fakeBoard) Tick(time.Time) bool                 { f.ticks++; return f.tickChanges }
func (f *fakeBoard) HoverTarget() ops.BoardHover {
	if len(f.seen) > 0 {
		event := f.seen[len(f.seen)-1]
		if isPointerMove(event) {
			return ops.BoardHover{Message: string(rune('a' + event.Mouse.Row))}
		}
	}
	return ops.BoardHover{}
}
func (f *fakeBoard) Input(event tui.Event) {
	f.inputs++
	f.seen = append(f.seen, event)
	if event.Kind == tui.EventMouse && (event.Mouse.Kind == tui.MouseScrollDown || event.Mouse.Kind == tui.MouseScrollUp) {
		f.wheel++
	}
}

// loopHarness runs boardLoop against the fake board with every source a
// channel the test fills, so each pass is decided by queued events alone.
type loopHarness struct {
	board   *fakeBoard
	loop    *boardLoop
	input   chan []tui.Event
	ticks   chan time.Time
	signals chan os.Signal
	reads   chan ops.BoardEvent
	draws   []int // board inputs seen at each draw
	sizes   int
}

func newLoopHarness(board *fakeBoard) *loopHarness {
	h := &loopHarness{board: board, input: make(chan []tui.Event, 2048), ticks: make(chan time.Time, 8),
		signals: make(chan os.Signal, 4), reads: make(chan ops.BoardEvent, 8)}
	h.loop = &boardLoop{
		board:   board,
		input:   h.input,
		ticks:   h.ticks,
		signals: h.signals,
		events:  [4]<-chan ops.BoardEvent{nil, nil, h.reads, nil},
		size: func() (int, int, error) {
			h.sizes++
			return 100, 30, nil
		},
		frame: func(width, height uint16) error {
			h.draws = append(h.draws, board.inputs)
			return nil
		},
		apply: board.Input,
	}
	h.loop.hoverFrame = h.loop.frame
	return h
}

func resizeSignal(t *testing.T) os.Signal {
	t.Helper()
	for _, signal := range sys.TerminalSignals() {
		if sys.IsTerminalResize(signal) {
			return signal
		}
	}
	t.Fatal("no terminal resize signal")
	return nil
}

func wheelEvent() tui.Event {
	return tui.Event{Kind: tui.EventMouse, Mouse: tui.MouseEvent{Kind: tui.MouseScrollDown, Column: 5, Row: 5}}
}

func quitKey() tui.Event { return tui.KeyInputEvent(tui.CharKey('q'), tui.KeyModNone) }

// An idle tick, or a read that changed nothing, draws nothing: only the
// first frame is painted (Rust idle_does_not_redraw).
func TestIdleTicksAndNoOpReadsDrawNothing(t *testing.T) {
	board := &fakeBoard{quitAfterInputs: 1}
	h := newLoopHarness(board)
	for range 5 {
		h.ticks <- time.Now()
	}
	for range 3 {
		h.reads <- ops.BoardEvent{}
	}
	h.loop.afterIdle = func() bool {
		if len(h.ticks) == 0 && len(h.reads) == 0 {
			h.input <- []tui.Event{quitKey()}
			return false
		}
		return true
	}
	if status := h.loop.run(); status != 0 {
		t.Fatalf("status %d", status)
	}
	if board.ticks < 5 || board.applied != 3 {
		t.Fatalf("ticks %d applied %d", board.ticks, board.applied)
	}
	// The quit key ends the loop before another frame.
	if len(h.draws) != 1 {
		t.Fatalf("%d draws for 5 idle ticks and 3 no-op reads; want only the first frame", len(h.draws))
	}
}

// A tick or read that changes something draws once for it.
func TestChangingTicksAndReadsDraw(t *testing.T) {
	board := &fakeBoard{quitAfterInputs: 1, tickChanges: true, applyChanges: true}
	h := newLoopHarness(board)
	h.ticks <- time.Now()
	h.loop.afterIdle = func() bool {
		switch {
		case board.ticks == 1 && board.applied == 0:
			h.reads <- ops.BoardEvent{}
		case board.applied == 1 && board.inputs == 0:
			h.input <- []tui.Event{quitKey()}
		}
		return true
	}
	if status := h.loop.run(); status != 0 {
		t.Fatalf("status %d", status)
	}
	if len(h.draws) < 3 {
		t.Fatalf("%d draws; a changing tick and a changing read each need one", len(h.draws))
	}
}

// A burst of wheel steps queued behind each other applies every step and
// paints once (Rust WHEEL_BURST); the key after it lands in order after
// that frame (here the quit key, which ends the loop without a frame).
func TestAWheelBurstCoalescesToOneDraw(t *testing.T) {
	board := &fakeBoard{quitAfterInputs: wheelBurst + 1}
	h := newLoopHarness(board)
	for range wheelBurst {
		h.input <- []tui.Event{wheelEvent()}
	}
	h.input <- []tui.Event{quitKey()}
	if status := h.loop.run(); status != 0 {
		t.Fatalf("status %d", status)
	}
	if board.wheel != wheelBurst {
		t.Fatalf("applied %d of %d wheel steps", board.wheel, wheelBurst)
	}
	// The first frame, then one for the whole burst before the key.
	if len(h.draws) != 2 || h.draws[1] != wheelBurst {
		t.Fatalf("draws at inputs %v; want [0 %d]", h.draws, wheelBurst)
	}
}

// The terminal size is read at start and again only after a resize.
func TestTheSizeIsReadOnlyOnStartAndResize(t *testing.T) {
	board := &fakeBoard{quitAfterInputs: 3}
	h := newLoopHarness(board)
	h.input <- []tui.Event{quitKey()}
	h.input <- []tui.Event{quitKey()}
	resized := false
	h.loop.afterIdle = func() bool {
		if !resized {
			resized = true
			h.signals <- resizeSignal(t)
			return true
		}
		h.input <- []tui.Event{quitKey()}
		return false
	}
	if status := h.loop.run(); status != 0 {
		t.Fatalf("status %d", status)
	}
	if h.sizes != 2 {
		t.Fatalf("size read %d times over %d draws; want start and resize", h.sizes, len(h.draws))
	}
}

// One read of text with Enter inside paints the text before Enter as one
// frame and Enter, with the text after it, as the next; every key applies
// in order. Outside a draft each key keeps its own frame (board/mod.rs
// apply_ready_events).
func TestTypedTextSharesAFrameAndEnterStartsTheNext(t *testing.T) {
	read := []tui.Event{
		tui.KeyInputEvent(tui.CharKey('中'), tui.KeyModNone),
		tui.KeyInputEvent(tui.CharKey('文'), tui.KeyModNone),
		tui.KeyInputEvent(tui.CharKey('字'), tui.KeyModShift),
		tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEnter}, tui.KeyModNone),
		tui.KeyInputEvent(tui.CharKey('a'), tui.KeyModNone),
		tui.KeyInputEvent(tui.CharKey('b'), tui.KeyModNone),
	}
	for _, c := range []struct {
		takesText bool
		draws     []int
	}{{true, []int{0, 3, 6}}, {false, []int{0, 1, 2, 3, 4, 5, 6}}} {
		board := &fakeBoard{quitAfterInputs: len(read) + 1, takesText: c.takesText}
		h := newLoopHarness(board)
		h.input <- read
		h.loop.afterIdle = func() bool {
			h.input <- []tui.Event{tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, tui.KeyModNone)}
			return false
		}
		if status := h.loop.run(); status != 0 {
			t.Fatalf("status %d", status)
		}
		if !slices.Equal(h.draws, c.draws) {
			t.Fatalf("takes text %v: draws at inputs %v; want %v", c.takesText, h.draws, c.draws)
		}
		if !reflect.DeepEqual(board.seen[:len(read)], read) {
			t.Fatalf("takes text %v: applied %+v; want the read in order", c.takesText, board.seen)
		}
	}
}

func TestHoverOnlyDrawsOnTargetChange(t *testing.T) {
	board := &fakeBoard{}
	h := newLoopHarness(board)
	reads, actions := 0, 0
	h.loop.submitActions = func(...ops.LaneJob) { actions++ }
	h.loop.submitReads = func(...ops.LaneJob) { reads++ }
	// Queue each move separately so burst coalescing cannot hide extra paints.
	h.loop.afterIdle = func() bool {
		if board.inputs == 102 {
			close(h.input)
			return false
		}
		row := uint16(12)
		if board.inputs == 101 {
			row++
		}
		h.input <- []tui.Event{{Kind: tui.EventMouse, Mouse: tui.MouseEvent{Kind: tui.MouseMoved, Row: row, Column: uint16(6 + board.inputs%30)}}}
		return true
	}
	if status := h.loop.run(); status != 0 || !slices.Equal(h.draws, []int{0, 1, 102}) || reads != 1 || actions != 1 {
		t.Fatalf("status %d, frames at %v, read passes %d, action passes %d", status, h.draws, reads, actions)
	}
}

func TestHoverBurstPaintsBeforePress(t *testing.T) {
	events := rawBoardEvents(t, "\x1b[<35;6;12M\x1b[<35;7;12M\x1b[<0;7;12M")
	if len(events) != 3 || !isPointerMove(events[0]) || !isPointerMove(events[1]) || events[1].Mouse.Column != 6 || events[2].Mouse.Kind != tui.MouseDown {
		t.Fatalf("unexpected pointer events %+v", events)
	}
	board := &fakeBoard{quitAfterInputs: 4}
	h := newLoopHarness(board)
	h.input <- slices.Concat(events, []tui.Event{quitKey()})
	if status := h.loop.run(); status != 0 || !slices.Equal(h.draws, []int{0, 2, 3}) {
		t.Fatalf("status %d, draws after %v inputs", status, h.draws)
	}
}

// An idle second paints nothing, and still looks for news in the open chat.
func TestIdleTickLooksForNewsWithoutAFrame(t *testing.T) {
	board := &fakeBoard{watches: true}
	h := newLoopHarness(board)
	looks := 0
	h.loop.submitReads = func(jobs ...ops.LaneJob) { looks += len(jobs) }
	h.loop.afterIdle = func() bool {
		if board.ticks == 3 {
			close(h.input)
			return false
		}
		h.ticks <- time.Now()
		return true
	}
	if status := h.loop.run(); status != 0 || len(h.draws) != 1 || looks != 4 {
		t.Fatalf("status %d, %d frames, %d looks", status, len(h.draws), looks)
	}
}
