package run

import (
	"io"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
)

// All measurements belong to the event loop. Only the duration of a real
// frame write can change pacing. Paint, input and timer lateness cannot.
type frameMeter struct {
	enabled        bool
	input          time.Time
	paint, latency time.Duration
	lastWrite      time.Time
	slow, fast     int
	degraded       bool
	origin         time.Time
	buckets        [10]byteBucket
}

type byteBucket struct {
	tick  int64
	bytes int
}

const bucketDuration = 100 * time.Millisecond

func (m *frameMeter) ready(start, end time.Time) {
	m.paint = end.Sub(start)
	if !m.input.IsZero() {
		m.latency = end.Sub(m.input)
		m.input = time.Time{}
	}
}

func (m *frameMeter) write(out io.StringWriter, text string, now func() time.Time) error {
	if text == "" {
		return nil
	}
	start := now()
	n, err := out.WriteString(text)
	end := now()
	if err != nil {
		return err
	}
	if n != len(text) {
		return io.ErrShortWrite
	}
	if m.enabled {
		if m.origin.IsZero() {
			m.origin = end
		}
		tick := int64(end.Sub(m.origin) / bucketDuration)
		b := &m.buckets[tick%int64(len(m.buckets))]
		if b.tick != tick {
			*b = byteBucket{tick: tick}
		}
		b.bytes += n
	}

	// Three consecutive writes costing a fast frame each trigger coalescing.
	// Recover after three consecutive writes below that frame budget.
	m.expire(start)
	m.lastWrite = end
	elapsed := end.Sub(start)
	if elapsed >= 33*time.Millisecond {
		m.fast = 0
		m.slow = min(m.slow+1, 3)
		if m.slow == 3 {
			m.degraded = true
		}
	} else {
		m.slow = 0
		m.fast = min(m.fast+1, 3)
		if m.fast == 3 {
			m.degraded = false
		}
	}
	return nil
}

func (m *frameMeter) expire(now time.Time) {
	if !m.lastWrite.IsZero() && now.Sub(m.lastWrite) >= 2*time.Second {
		m.slow, m.fast, m.degraded = 0, 0, false
		m.lastWrite = time.Time{}
	}
}

func (m *frameMeter) delay(normal time.Duration, now time.Time) time.Duration {
	m.expire(now)
	if normal > 0 && m.degraded {
		return max(normal, 100*time.Millisecond)
	}
	return normal
}

func (m *frameMeter) sample(now time.Time) ops.FramePerformance {
	m.expire(now)
	s := ops.FramePerformance{Paint: m.paint, Input: m.latency, Degraded: m.degraded}
	if !m.origin.IsZero() {
		tick := int64(now.Sub(m.origin) / bucketDuration)
		for _, b := range m.buckets {
			if tick-b.tick < int64(len(m.buckets)) {
				s.BytesPerSecond += b.bytes
			}
		}
	}
	return s
}
