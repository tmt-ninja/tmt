package run

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type timedWriter struct {
	at     time.Time
	cost   time.Duration
	writes int
}

func (w *timedWriter) now() time.Time { return w.at }
func (w *timedWriter) WriteString(s string) (int, error) {
	w.at = w.at.Add(w.cost)
	w.writes++
	return len(s), nil
}

func TestFrameMeterStallsAndRecovery(t *testing.T) {
	m := frameMeter{enabled: true}
	w := &timedWriter{at: time.Unix(100, 0)}
	write := func(cost time.Duration) {
		w.cost = cost
		if err := m.write(w, "12345", w.now); err != nil {
			t.Fatal(err)
		}
	}
	const normal = 33 * time.Millisecond
	check := func(active bool) {
		t.Helper()
		want := normal
		if active {
			want = 100 * time.Millisecond
		}
		if m.delay(normal, w.at) != want || m.sample(w.at).Degraded != active || m.delay(0, w.at) != 0 || m.delay(time.Second, w.at) != time.Second {
			t.Fatalf("active=%v %+v", active, m)
		}
	}
	m.input = w.at
	m.ready(w.at.Add(time.Millisecond), w.at.Add(301*time.Millisecond))
	check(false)
	for _, cost := range []int{45, 60, 1, 34, 35} {
		write(time.Duration(cost) * time.Millisecond)
		check(false)
	}
	write(41 * time.Millisecond)
	check(true)
	if err := m.write(w, "", w.now); err != nil || w.writes != 6 {
		t.Fatal("empty frame reached PTY")
	}
	m.ready(w.at, w.at.Add(2*time.Millisecond))
	s := m.sample(w.at)
	if s.BytesPerSecond != 30 || s.Paint != 2*time.Millisecond || s.Input != 301*time.Millisecond {
		t.Fatalf("%+v", s)
	}
	for i := range 3 {
		write(time.Millisecond)
		check(i < 2)
	}
	for range 3 {
		write(60 * time.Millisecond)
	}
	check(true)
	w.at = w.at.Add(3 * time.Second)
	check(false)
	if m.sample(w.at).BytesPerSecond != 0 {
		t.Fatal("expired bytes")
	}
	write(time.Millisecond)
	if m.sample(w.at).BytesPerSecond != 5 {
		t.Fatal("expired bucket reused")
	}
}

func TestFrameMeterNoIdleWakeOrInputDelay(t *testing.T) {
	h := newLoopHarness(&fakeBoard{quitAfterInputs: 2})
	w := &timedWriter{at: time.Now().Add(-200 * time.Millisecond), cost: 50 * time.Millisecond}
	for range 3 {
		if err := h.loop.meter.write(w, "x", w.now); err != nil {
			t.Fatal(err)
		}
	}
	h.ticks <- time.Now()
	h.loop.afterIdle = func() bool {
		if len(h.draws) != 1 || h.loop.pulses != 0 || !h.loop.meter.degraded {
			t.Fatal("unexpected idle paint or recovery")
		}
		h.input <- []tui.Event{wheelEvent(), quitKey()}
		return false
	}
	if code := h.loop.run(); code != 0 || len(h.draws) != 2 || h.draws[1] != 1 {
		t.Fatalf("frames %v", h.draws)
	}
}

func TestFrameMeterDisabledAllocations(t *testing.T) {
	var m frameMeter
	w := &timedWriter{at: time.Unix(100, 0), cost: time.Millisecond}
	allocs := testing.AllocsPerRun(100, func() {
		if err := m.write(w, "frame", w.now); err != nil {
			t.Fatal(err)
		}
		if m.delay(33*time.Millisecond, w.at) != 33*time.Millisecond {
			t.Fatal("normal motion slowed")
		}
	})
	if allocs != 0 || !m.origin.IsZero() || w.writes != 101 {
		t.Fatalf("off: %.0f allocs, %d writes, origin %v", allocs, w.writes, m.origin)
	}
	for range 3 {
		w.cost = 50 * time.Millisecond
		_ = m.write(w, "frame", w.now)
	}
	if !m.degraded || !m.origin.IsZero() {
		t.Fatal("stall detection must be independent of readout")
	}
}
