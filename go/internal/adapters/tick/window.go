package tick

import (
	"maps"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const minuteMillis int64 = 60_000

// Window tracks one clock lifetime's admission and slot observation. A new
// foreground clock starts at its current time, and a finite clock scans the
// preceding minute on its first pass.
type Window struct {
	minute uint64
	begun  bool
	failed map[string]struct{}
	// A round looks at each job once. One that a minute cut short goes on in the
	// next pass with the jobs that it did not reach.
	round int64 // when the current round began, or 0
	last  int64 // the last pass
	// looked is until when the times of each job were handled, and previous the
	// same for a job that no round has reached yet.
	looked   map[string]int64
	previous int64
	// first is where the scan of a clock without a gap would begin.
	first int64
}

func NewWindow(now uint64, foreground bool) (*Window, error) {
	if now == 0 || !core.ValidJSSafeInteger(now) {
		return nil, ErrInvalid
	}
	previous := int64(now)
	if !foreground {
		previous -= minuteMillis
	}
	return &Window{previous: previous, first: previous, last: int64(now), looked: make(map[string]int64)}, nil
}

// BeginMinute admits jobs, Digest and capture together at most once for each
// strictly increasing wall minute.
func (w *Window) BeginMinute(now uint64) bool {
	if now == 0 || !core.ValidJSSafeInteger(now) {
		return false
	}
	minute := now / uint64(minuteMillis)
	if w.begun && minute <= w.minute {
		return false
	}
	w.minute, w.begun = minute, true
	clear(w.failed)
	return true
}

// Observe begins a pass at now. A backwards clock starts a fresh baseline.
func (w *Window) Observe(now uint64) error {
	if now == 0 || !core.ValidJSSafeInteger(now) {
		return ErrInvalid
	}
	at := int64(now)
	if at < w.last {
		clear(w.looked)
		w.previous, w.round = at, 0
	}
	if w.last = at; w.round == 0 {
		w.round = at
	}
	return nil
}

// from is the exclusive lower boundary for the times of a job. It is false when
// this round already looked at the job.
func (w *Window) from(id string) (int64, bool) {
	if at, seen := w.looked[id]; seen {
		return at, at < w.round
	}
	return w.previous, true
}

// endRound ends a round that reached every job.
func (w *Window) endRound() {
	maps.DeleteFunc(w.looked, func(_ string, at int64) bool { return at < w.round })
	w.previous, w.round = w.round, 0
}
