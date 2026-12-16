package ops

import "strconv"

// boardMeter is one squad's token meter (board/meter.rs) over its rate,
// on the frame clock in milliseconds. The meter keeps measured totals.
// Visible tree digits ease independently in homeCounters.
type boardMeter struct {
	settings TokenRate
	room     string
	rate     *boardRate
	reading  *rateReading
	window   TokenWindow
	trend    []*float64
	trendMS  uint64
}

func (w TokenWindow) available(windows [3]TokenWindow) TokenWindow {
	for _, candidate := range windows {
		if candidate == w {
			return w
		}
	}
	return windows[0]
}

func newBoardMeter(settings TokenRate, input rateInput, now uint64) *boardMeter {
	longest := TokenWindow(3_600_000)
	if settings.Windows[2] >= longest {
		longest = settings.Windows[2]
	}
	meter := &boardMeter{settings: settings, room: input.room, rate: newBoardRate(longest), window: settings.Window}
	meter.sample(&input, now)
	return meter
}

// seed consumes a history payload into the rate, then settles.
func (m *boardMeter) seed(input rateInput, seeds map[string]*historySeed, now uint64, observe bool) {
	m.rate.seed(input, seeds, now)
	if observe {
		m.rate.sample(input, now)
	}
	m.settle(now)
}

// sample is one read; a nil input is a failed read.
func (m *boardMeter) sample(input *rateInput, now uint64) uint64 {
	var gained uint64
	if input != nil {
		gained = m.rate.sample(*input, now)
	} else {
		m.rate.failed(now, uint64(m.settings.Every.Milliseconds()))
	}
	m.settle(now)
	return gained
}

func (m *boardMeter) settle(now uint64) {
	m.reading = nil
	if reading, ok := m.rate.reading(now, m.window); ok {
		m.reading = &reading
	}
	m.trend, m.trendMS = m.rate.trend(now, m.window, 8), now
}

func (m *boardMeter) selectWindow(window TokenWindow, now uint64) {
	if window = window.available(m.settings.Windows); m.window != window {
		m.window = window
		m.settle(now)
	}
}

// digits is the shown total, "~" when it is a lower bound.
func (m *boardMeter) digits() (string, bool) {
	if m.reading == nil {
		return "", false
	}
	number, ok := renderValue(Number(strconv.FormatUint(m.reading.tokens, 10)), FormatTokens, 0)
	if !ok {
		return "", false
	}
	if m.reading.partial {
		number = "~" + number
	}
	return number, true
}

func (m *boardMeter) observation(id string, window TokenWindow, now uint64) (rateReading, uint64, bool) {
	return m.rate.observation(id, now, window)
}

func (m *boardMeter) memberTrend(id string, now uint64, bars int) []*float64 {
	return m.rate.memberTrend(id, now, 3_600_000, bars)
}

// Each member holds only the most recently displayed window and geometry.
type activityProjection struct {
	generation, slot, openStart uint64
	window                      TokenWindow
	known                       bool
	cells                       []*float64
}

// memberTrendWindow keeps cells on interval boundaries, with observed
// activity in the open rightmost cell.
func (m *boardMeter) memberTrendWindow(id string, now uint64, window TokenWindow, cells int) []*float64 {
	cellMS := uint64(window) / uint64(cells)
	openStart := now / cellMS * cellMS
	openEnd := satSub64(openStart+cellMS, rateSlotMS)
	member := m.rate.members[id]
	if member == nil {
		return make([]*float64, cells)
	}
	known := member.reporter && !member.blocked && member.previous != nil && member.previous.complete &&
		member.began != nil && *member.began <= openStart && member.sampled != nil
	p := &member.activity
	if p.generation == member.generation && p.window == window && p.slot == now/rateSlotMS &&
		p.openStart == openStart && p.known == known && len(p.cells) == cells {
		return p.cells
	}
	trend := m.rate.memberActivity(id, openEnd, window, cells)
	if trend[cells-1] == nil && known && !member.hasGap(openStart, now) {
		zero := 0.0
		trend[cells-1] = &zero
	}
	*p = activityProjection{generation: member.generation, slot: now / rateSlotMS, openStart: openStart, window: window, known: known, cells: trend}
	return trend
}

func (m *boardMeter) total(index int, now uint64) (rateReading, bool) {
	return m.rate.reading(now, m.settings.Windows[index])
}

func (m *boardMeter) model(id string) (string, bool) {
	model, ok := m.rate.model(id)
	if !ok {
		return "", false
	}
	return modelName(model), true
}

// excluded are the members whose sessions report no consumption.
func (m *boardMeter) excluded(input rateInput) []string {
	var ids []string
	for _, id := range sortedKeys(input.resumes) {
		if !m.rate.reporter(id) {
			ids = append(ids, id)
		}
	}
	return ids
}
