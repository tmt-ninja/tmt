package ops

import "math"

// The tree's disposable TOK digits (home/counters.rs): each counter eases
// from what it shows to a new reading while its cell stays on screen.
// Evidence stays with the meters; these hold only the shown value.

const counterFrameMS = uint64(250)

type counterAnimation struct {
	from, to    float64
	start, next uint64
	duration    uint64
}

func (a counterAnimation) value(now uint64) float64 {
	t := math.Min(float64(satSub64(now, a.start))/float64(a.duration), 1)
	return a.from + (a.to-a.from)*(1-math.Pow(1-t, 3))
}

type counterField struct {
	target               *uint64
	displayed            float64
	animation            *counterAnimation
	partial              bool
	requested            bool
	visible, nextVisible bool
	last                 *rateReading
}

func (f *counterField) settle(target *uint64) {
	f.target, f.animation = target, nil
	f.displayed = 0
	if target != nil {
		f.displayed = float64(*target)
	}
}

func (f *counterField) retarget(target *uint64, immediate bool, now, duration uint64) {
	if target == nil {
		f.target, f.animation, f.displayed = nil, nil, 0
		return
	}
	if immediate || f.target == nil {
		f.settle(target)
		return
	}
	if *f.target != *target {
		f.animation = nil
		if to := float64(*target); f.displayed != to {
			f.animation = &counterAnimation{from: f.displayed, to: to, start: now, next: now + counterFrameMS, duration: duration}
		}
	}
	f.target = target
}

func (f *counterField) shown() *uint64 {
	if f.target == nil {
		return nil
	}
	value := uint64(math.Round(f.displayed))
	return &value
}

func (f *counterField) digits() string {
	value := f.shown()
	if value == nil {
		return "–"
	}
	return map[bool]string{true: "~", false: ""}[f.partial] + sourceTokens(*value)
}

type homeCounters struct{ fields map[string]*counterField }

func (c *homeCounters) begin() {
	for _, field := range c.fields {
		field.requested, field.nextVisible = false, false
	}
}

// live is live_digits for an agents key: a decrease jumps, a rise eases.
func (c *homeCounters) live(key string, reading *rateReading, reduced bool, now uint64) *counterField {
	if c.fields == nil {
		c.fields = map[string]*counterField{}
	}
	field := c.fields[key]
	if field == nil {
		field = &counterField{}
		c.fields[key] = field
	}
	decrease := field.last != nil && reading != nil && reading.tokens < field.last.tokens
	field.requested = true
	field.partial = reading != nil && reading.partial
	var target *uint64
	if reading != nil {
		target = ptr(reading.tokens)
	}
	field.retarget(target, reduced || decrease || !field.visible, now, 800)
	if reading != nil {
		copy := *reading
		field.last = &copy
	} else {
		field.last = nil
	}
	return field
}

// finish ends the frame's counters; a shown counter still easing reports
// its next step to the frame clock.
func (c *homeCounters) finish(clock *frameClock) {
	for key, field := range c.fields {
		if !field.requested {
			delete(c.fields, key)
			continue
		}
		field.visible = field.nextVisible
		if !field.visible {
			field.settle(field.target)
		}
		if field.visible && field.animation != nil && clock != nil {
			clock.changesAt(field.animation.next)
		}
	}
}

func (c *homeCounters) tick(now uint64) {
	for _, field := range c.fields {
		if animation := field.animation; field.visible && animation != nil && now >= animation.next {
			field.displayed = animation.value(now)
			if end := animation.start + animation.duration; now >= end {
				field.displayed, field.animation = animation.to, nil
			} else {
				animation.next = min(now+counterFrameMS, end)
			}
		}
	}
}
