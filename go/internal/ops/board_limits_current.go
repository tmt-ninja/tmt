package ops

// Core's current account limits (limits/accounts.rs, observation.rs): a
// reported window set, waiting for the first session, or expired. When a
// standing holds one it overrides retained evidence. Reading
// consumption.limits joins with the limits reader.

type limitPoint struct {
	observedAtMs, windowMinutes uint64
	usedPercent                 float64
	resetsAtMs                  uint64
}

func (p limitPoint) balance() limitWindow {
	return limitWindow{left: 100 - p.usedPercent, resetsAtMs: p.resetsAtMs}
}

type limitReport struct {
	observedAtMs uint64
	windows      []limitPoint
}

func (k quotaWindow) accepts(minutes uint64) bool {
	if k == quotaWeekly {
		return minutes >= 6*24*60 && minutes <= 8*24*60
	}
	return minutes >= 4*60 && minutes <= 6*60
}

// window is the report's one window of a kind; two matches are none.
func (r *limitReport) window(kind quotaWindow) *limitPoint {
	var found *limitPoint
	for index := range r.windows {
		if kind.accepts(r.windows[index].windowMinutes) {
			if found != nil {
				return nil
			}
			found = &r.windows[index]
		}
	}
	return found
}

type limitCurrentKind int

const (
	currentReported limitCurrentKind = iota
	currentWaiting
	currentExpired
)

type limitCurrent struct {
	kind   limitCurrentKind
	report *limitReport
}

func (c *limitCurrent) notice() *string {
	switch c.kind {
	case currentWaiting:
		return ptr("◌ Waiting · first session since setup")
	case currentExpired:
		return ptr("◆ Stale · no current window")
	}
	return nil
}

func (s limitStanding) notice() *string {
	if s.current == nil {
		return nil
	}
	return s.current.notice()
}

// observedAt is when the standing's evidence was observed.
func (s limitStanding) observedAt() *uint64 {
	switch {
	case s.current != nil && s.current.kind == currentReported:
		return &s.current.report.observedAtMs
	case s.current != nil:
		return nil
	case s.latest != nil:
		return &s.latest.observedAtMs
	}
	return nil
}

// currentWindow is a reported window still fresh (two hours) and unreset.
func (s limitStanding) currentWindow(kind quotaWindow, now uint64) *limitWindow {
	if s.current.kind != currentReported {
		return nil
	}
	point := s.current.report.window(kind)
	if point == nil || point.observedAtMs > now || now-point.observedAtMs > 2*limitHourMS || point.resetsAtMs <= now {
		return nil
	}
	balance := point.balance()
	return &balance
}

// retainedCurrent is the last reported window, at its observation time.
func (s limitStanding) retainedCurrent(kind quotaWindow, now uint64) *limitWindow {
	if s.current.kind != currentReported {
		return nil
	}
	point := s.current.report.window(kind)
	if point == nil || point.observedAtMs > now {
		return nil
	}
	balance := point.balance()
	return &balance
}
