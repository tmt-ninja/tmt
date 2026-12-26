package run

import (
	"os"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// wheelBurst bounds the queued wheel and pointer-move events one frame
// takes in (board/mod.rs WHEEL_BURST); the rest follow on the next pass.
const wheelBurst = 64

// textBatch bounds the plain text one frame takes in (board/mod.rs
// EVENT_BATCH_LIMIT).
const textBatch = 1024

// loopBoard is what the loop asks of the board. Apply and Tick say whether
// anything visible changed, so unchanged reads and idle ticks paint nothing.
type loopBoard interface {
	ReadJobs() []ops.LaneJob
	TakeJobs() []ops.LaneJob
	RunJobs() []ops.LaneJob
	WantsReload() bool
	ViewJob(now time.Time) (ops.LaneJob, bool)
	// WatchJob looks for news in the open chat; it needs no frame before it.
	WatchJob(now time.Time) (ops.LaneJob, bool)
	Quit() bool
	ReloadDue(now, lastInput time.Time) bool
	OverlayOpen() bool
	Refresh() *time.Duration
	Apply(event ops.BoardEvent) bool
	Tick(now time.Time) bool
	AnimationDelay() time.Duration
	Animate(now uint64) *tui.Buffer
	SetKeyboardEnhanced(on bool)
	// TakesText: plain text typed now goes into a draft or search field,
	// so a run of it can share one frame.
	TakesText() bool
	HoverTarget() ops.BoardHover
}

// boardLoop is the board session's event loop (board/mod.rs session): it
// paints a frame only when something visible changed, takes a wheel burst
// in as one frame and reads the terminal size only at start and after a
// resize or a resume. The terminal and lanes are its hooks.
type boardLoop struct {
	board loopBoard
	meter frameMeter
	// input carries each terminal read's events together, so a committed
	// IME string or a fast burst arrives as one batch.
	input   <-chan []tui.Event
	ticks   <-chan time.Time
	signals <-chan os.Signal
	report  <-chan struct{}
	// events are the actions, terminal, reads and runs lanes' results.
	events [4]<-chan ops.BoardEvent

	size       func() (int, int, error)
	frame      func(width, height uint16) error
	hoverFrame func(width, height uint16) error
	apply      func(tui.Event)

	// Terminal and lane hooks; a nil hook does nothing.
	spin          func(uint64) (bool, error)
	pulse         func(*tui.Buffer) error
	submitReads   func(...ops.LaneJob)
	submitActions func(...ops.LaneJob)
	submitRuns    func(...ops.LaneJob)
	reload        func()
	requestMouse  func() error
	keyboard      func() error
	suspend       func() error
	// readOn reads the terminal again after a reload held it and did not run.
	readOn     func() error
	invalidate func()

	// afterIdle runs when no event is queued, before the loop waits; it
	// returns whether to run again. Tests use it to queue the next event.
	afterIdle func() bool

	// draws and pulses count painted frames for the timing trace; causes
	// counts each full frame by what made it due.
	draws, pulses int
	causes        map[string]int
	// laneAt is when each lane-caused frame was painted (first 256).
	laneAt []time.Time

	// pending is input already read but left for a later frame, in order.
	pending []tui.Event
}

type loopWake struct {
	kind   int
	input  []tui.Event
	open   bool
	event  ops.BoardEvent
	signal os.Signal
	at     time.Time
}

const (
	wakeAnimate = iota
	wakeReport
	wakeInput
	wakeLane
	wakeSignal
	wakeTick
)

// wait takes the next wake-up, or reports none queued when block is false.
func (l *boardLoop) wait(block bool, animate <-chan time.Time) (loopWake, bool) {
	var wake loopWake
	if !block {
		select {
		case <-animate:
			wake.kind = wakeAnimate
		case <-l.report:
			wake.kind = wakeReport
		case wake.input, wake.open = <-l.input:
			wake.kind = wakeInput
		case wake.event = <-l.events[0]:
			wake.kind = wakeLane
		case wake.event = <-l.events[1]:
			wake.kind = wakeLane
		case wake.event = <-l.events[2]:
			wake.kind = wakeLane
		case wake.event = <-l.events[3]:
			wake.kind = wakeLane
		case wake.signal = <-l.signals:
			wake.kind = wakeSignal
		case wake.at = <-l.ticks:
			wake.kind = wakeTick
		default:
			return wake, false
		}
		return wake, true
	}
	select {
	case <-animate:
		wake.kind = wakeAnimate
	case <-l.report:
		wake.kind = wakeReport
	case wake.input, wake.open = <-l.input:
		wake.kind = wakeInput
	case wake.event = <-l.events[0]:
		wake.kind = wakeLane
	case wake.event = <-l.events[1]:
		wake.kind = wakeLane
	case wake.event = <-l.events[2]:
		wake.kind = wakeLane
	case wake.event = <-l.events[3]:
		wake.kind = wakeLane
	case wake.signal = <-l.signals:
		wake.kind = wakeSignal
	case wake.at = <-l.ticks:
		wake.kind = wakeTick
	}
	return wake, true
}

func isPointerMove(event tui.Event) bool {
	return event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseMoved
}

func isWheel(event tui.Event) bool {
	return event.Kind == tui.EventMouse && (event.Mouse.Kind == tui.MouseScrollUp || event.Mouse.Kind == tui.MouseScrollDown)
}

// plainText is a typed character or a paste (board/mod.rs is_plain_text).
func plainText(event tui.Event) bool {
	if event.Kind == tui.EventPaste {
		return true
	}
	key := event.Key
	return event.Kind == tui.EventKey && key.Kind == tui.KeyPress && key.Code.Kind == tui.KeyChar &&
		!unicode.IsControl(key.Code.Char) && key.Modifiers&^tui.KeyModShift == 0
}

// drain takes in, after first, the input already read that belongs in the
// same frame, in order and without dropping any: behind a wheel step the
// queued wheel and pointer-move events, behind a move only other moves, and
// while a draft or search field takes text, the plain text typed after it
// (board/mod.rs apply_ready_events). Enter, control keys and presses stay
// pending for the next pass, after this frame's hit areas.
func (l *boardLoop) drain(first tui.Event) {
	wheel, move := isWheel(first), isPointerMove(first)
	limit := textBatch
	if wheel || move {
		limit = wheelBurst
	}
	for range limit - 1 {
		if len(l.pending) == 0 {
			select {
			case batch, open := <-l.input:
				if !open {
					return
				}
				l.pending = append(l.pending, batch...)
			default:
				return
			}
			if len(l.pending) == 0 {
				continue
			}
		}
		next := l.pending[0]
		joins := plainText(next) && l.board.TakesText()
		if wheel || move {
			joins = isPointerMove(next) || wheel && isWheel(next)
		}
		if !joins {
			return
		}
		l.pending = l.pending[1:]
		l.apply(next)
	}
}

func call(hook func() error) error {
	if hook == nil {
		return nil
	}
	return hook()
}

func (l *boardLoop) run() int {
	board := l.board
	now := time.Now()
	refreshed, lastInput := now, now
	dirty, sized := true, false
	var width, height int
	overlay := board.OverlayOpen()
	renewMouse := false
	// One timer per board. A content frame can replace the next animation
	// deadline before it fires, especially while keys arrive in bursts.
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	var animate <-chan time.Time
	schedule := func() {
		animate = nil
		if delay := board.AnimationDelay(); delay > 0 {
			if l.meter.degraded {
				delay = l.meter.delay(delay, time.Now())
			}
			if timer == nil {
				timer = time.NewTimer(delay)
			} else {
				timer.Reset(delay)
			}
			animate = timer.C
		} else if timer != nil {
			timer.Stop()
		}
	}
	idle := l.afterIdle != nil
	cause := "start"
	l.causes = map[string]int{}
	for {
		if l.submitActions != nil {
			l.submitActions(board.TakeJobs()...)
		}
		if l.submitRuns != nil {
			l.submitRuns(board.RunJobs()...)
		}
		if board.WantsReload() && l.reload != nil {
			refreshed = time.Now()
			l.reload()
		}
		if job, ok := board.ViewJob(time.Now()); ok && l.submitActions != nil {
			l.submitActions(job)
		}
		if l.submitReads != nil {
			if job, ok := board.WatchJob(time.Now()); ok {
				l.submitReads(job)
			}
		}
		if board.Quit() {
			return 0
		}
		// A due reload ends the session; the caller restores the terminal
		// and runs the board again in this process.
		if board.ReloadDue(time.Now(), lastInput) {
			return 0
		}
		if call(l.readOn) != nil {
			return 1
		}
		// Multiplexers can drop the request without notifying the board.
		if renewMouse || overlay && !board.OverlayOpen() {
			if call(l.requestMouse) != nil {
				return 1
			}
			renewMouse = false
		}
		if open := board.OverlayOpen(); open != overlay {
			overlay, dirty = open, true
		}
		if !sized {
			w, h, err := l.size()
			if err == nil && w > 0 && h > 0 {
				width, height, sized, dirty = w, h, true, true
			}
		}
		if dirty && sized {
			if l.frame(uint16(min(width, 0xffff)), uint16(min(height, 0xffff))) != nil {
				return 1
			}
			// Only a regular frame can request new conversation data.
			if l.submitReads != nil {
				l.submitReads(board.ReadJobs()...)
			}
			l.draws++
			l.causes[cause]++
			if cause == "lane" && len(l.laneAt) < 256 {
				l.laneAt = append(l.laneAt, time.Now())
			}
			dirty = false
			schedule()
		}
	waitEvent:
		var wake loopWake
		if len(l.pending) != 0 {
			wake = loopWake{kind: wakeInput, open: true}
		} else if idle {
			var ok bool
			if wake, ok = l.wait(false, animate); !ok {
				idle = l.afterIdle()
				wake, _ = l.wait(true, animate)
			}
		} else {
			wake, _ = l.wait(true, animate)
		}
		switch wake.kind {
		case wakeAnimate:
			started := time.Now()
			now := uint64(started.UnixMilli())
			if l.spin != nil {
				handled, err := l.spin(now)
				if err != nil {
					return 1
				}
				if handled {
					l.pulses++
					schedule()
					goto waitEvent
				}
			}
			frame := board.Animate(now)
			if frame == nil {
				animate = nil
				goto waitEvent
			}
			if l.meter.enabled {
				l.meter.ready(started, time.Now())
			}
			if l.pulse != nil && l.pulse(frame) != nil {
				return 1
			}
			l.pulses++
			schedule()
			goto waitEvent
		case wakeReport:
			if call(l.keyboard) != nil {
				return 1
			}
			board.SetKeyboardEnhanced(true)
			l.report = nil
			dirty = true
		case wakeInput:
			if !wake.open {
				return 0
			}
			l.pending = append(l.pending, wake.input...)
			if len(l.pending) == 0 {
				goto waitEvent
			}
			event := l.pending[0]
			l.pending = l.pending[1:]
			// Motion only changes highlights. Skip job discovery and the
			// normal frame's read submission, even when the target changes.
			if isPointerMove(event) {
				before := board.HoverTarget()
				l.apply(event)
				l.drain(event)
				if sized && before != board.HoverTarget() {
					if l.hoverFrame(uint16(min(width, 0xffff)), uint16(min(height, 0xffff))) != nil {
						return 1
					}
					l.draws++
					l.causes["hover"]++
					schedule()
				}
				goto waitEvent
			}
			lastInput = time.Now()
			renewMouse = event.Kind == tui.EventFocusGained
			l.apply(event)
			l.drain(event)
			if l.meter.enabled {
				l.meter.input = lastInput
			}
			dirty, cause = true, "input"
		case wakeLane:
			if board.Apply(wake.event) && !dirty {
				dirty, cause = true, "lane"
			}
		case wakeSignal:
			if wake.signal == sys.TerminalSuspendSignal() {
				if call(l.suspend) != nil {
					return 1
				}
			} else if !sys.IsTerminalResize(wake.signal) {
				return 128 + sys.TerminalSignalNumber(wake.signal)
			}
			if l.invalidate != nil {
				l.invalidate()
			}
			sized, dirty, renewMouse = false, true, true
		case wakeTick:
			if every := board.Refresh(); every != nil && time.Since(refreshed) >= *every && l.reload != nil {
				refreshed = time.Now()
				renewMouse = true
				l.reload()
			}
			if board.Tick(wake.at) && !dirty {
				dirty, cause = true, "tick"
			}
		}
	}
}
