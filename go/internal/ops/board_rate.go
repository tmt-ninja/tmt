package ops

import "maps"

// The board's token rate (board/rate.rs): closed public history and live
// consumption counters share one per-identity ring of five-second buckets.
// No provider files, context-window subtraction or in-flight estimate.
// Provider quota history and retained rollups join with the limits port.

const (
	rateSafe   = uint64(9_007_199_254_740_991)
	rateSlotMS = uint64(5_000)
)

// rateInput is captured from the observed roster before rows are filtered.
type rateInput struct {
	room    string
	resumes map[string]any
	names   map[string]string
}

type rateCounter struct {
	driver, session, epoch          string
	input, output, cached, sequence uint64
	observed                        uint64
	complete, gap                   bool
}

func (c rateCounter) sameKey(o rateCounter) bool {
	return c.driver == o.driver && c.session == o.session && c.epoch == o.epoch
}

func rateNonempty(value any) (string, bool) {
	text, ok := Str(value)
	return text, ok && text != "" && len(text) <= 256
}

// resumeModel is the model a resume record reports: the last completed
// turn's, else the starting hook's.
func resumeModel(resume any) (string, bool) {
	if model, ok := rateNonempty(Path(resume, "consumption", "modelId")); ok {
		return model, true
	}
	return rateNonempty(Path(resume, "model"))
}

func validEpoch(epoch string) bool {
	if len(epoch) != 36 {
		return false
	}
	for i, b := range []byte(epoch) {
		switch i {
		case 8, 13, 18, 23:
			if b != '-' {
				return false
			}
		default:
			if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
				return false
			}
		}
	}
	return true
}

func readRateCounter(resume any) (rateCounter, bool) {
	var c rateCounter
	var ok bool
	value := Path(resume, "consumption")
	number := func(key string) (uint64, bool) {
		n, ok := U64(Path(value, key))
		return n, ok && n <= rateSafe
	}
	if c.driver, ok = rateNonempty(Path(resume, "driver")); !ok {
		return c, false
	}
	if c.session, ok = rateNonempty(Path(resume, "session")); !ok {
		return c, false
	}
	if c.epoch, ok = rateNonempty(Path(value, "epoch")); !ok || !validEpoch(c.epoch) {
		return c, false
	}
	for _, field := range []struct {
		key string
		to  *uint64
	}{{"inputTokens", &c.input}, {"outputTokens", &c.output}, {"cachedInputTokens", &c.cached}, {"sequence", &c.sequence}, {"observedAtMs", &c.observed}} {
		if *field.to, ok = number(field.key); !ok {
			return c, false
		}
	}
	if c.sequence == 0 || c.observed == 0 {
		return c, false
	}
	if c.complete, ok = Bool(Path(value, "complete")); !ok {
		return c, false
	}
	if c.gap, ok = Bool(Path(value, "gap")); !ok {
		return c, false
	}
	return c, c.cached <= c.input && c.input+c.output <= rateSafe && !(c.complete && c.gap)
}

// rateProvider is a ring cell's counted provenance.
type rateProvider struct {
	kind   int // 0 unknown, 1 driver, 2 mixed
	driver uint16
}

var (
	providerUnknown = rateProvider{}
	providerMixed   = rateProvider{kind: 2}
)

func providerDriver(id uint16) rateProvider { return rateProvider{kind: 1, driver: id} }

type rateBucket struct {
	slot       *uint64
	tokens     uint64
	provider   rateProvider
	evidence   bool
	gap        bool
	sourceFrom *uint64
	history    bool    // BucketOrigin::History
	coveredMS  *uint32 // its covered duration, when it fits
}

type rateAttribution struct {
	provider rateProvider
	parts    map[uint16]uint64
}

// Only bucket writes advance the ring generation. A repeated observation in
// the same slot can update the sample time without changing any chart cells.
type rateProjection struct {
	generation, at, through uint64
	window                  TokenWindow
	reading                 rateReading
	covered                 uint64
	evidence                bool
}

type rateMember struct {
	generation     uint64
	projection     rateProjection
	activity       activityProjection
	lastBurn       uint64 // Positive live delta only. History is never a new event.
	previous       *rateCounter
	blocked        bool
	reporter       bool
	model          *string
	began, sampled *uint64
	buckets        []rateBucket
	providerSplits map[uint64]map[uint16]uint64
	drivers        []string
	currentDriver  *uint16
	account        *[2]string
	retained       *rateRetained
	// seeded is the cut of the last history seed. Core counted every counter
	// it accepted before it.
	seeded uint64
}

// rateReading is a window's token total and whether it is a lower bound.
type rateReading struct {
	tokens  uint64
	partial bool
	span    uint64
}

type boardRate struct {
	members     map[string]*rateMember
	slots       int
	lastSuccess *uint64
	// unread: a live counter moved after its member's history cut and could
	// not be compared with the one before. Only Core's history has its tokens.
	unread bool
}

func newBoardRate(longest TokenWindow) *boardRate {
	return &boardRate{members: map[string]*rateMember{}, slots: int(uint64(longest) / rateSlotMS)}
}

func (m *rateMember) observeDriver(resume any) {
	driver, ok := Str(Path(resume, "driver"))
	ok = ok && validDriver(driver)
	m.currentDriver = nil
	if ok {
		if provider := m.driver(driver); provider.kind == 1 {
			m.currentDriver = ptr(provider.driver)
		}
	}
	previous := m.account
	m.account = nil
	key, hasKey := Str(Path(resume, "consumption", "rateLimits", "account", "key"))
	label, hasLabel := Str(Path(resume, "consumption", "rateLimits", "account", "label"))
	if ok && hasKey && hasLabel && validAccountKey(key) && validAccountLabel(label) {
		m.account = &[2]string{driver, key}
	}
	if (previous == nil) != (m.account == nil) || previous != nil && *previous != *m.account {
		m.generation++
	}
}

func (m *rateMember) driver(driver string) rateProvider { return m.holding(driver, nil) }

func (m *rateMember) holding(driver string, held []uint16) rateProvider {
	if !validDriver(driver) {
		return providerUnknown
	}
	for index, name := range m.drivers {
		if name == driver {
			return providerDriver(uint16(index))
		}
	}
	for index := range m.drivers {
		id := uint16(index)
		if m.currentDriver != nil && *m.currentDriver == id || containsU16(held, id) || m.references(id) {
			continue
		}
		m.drivers[index] = driver
		return providerDriver(id)
	}
	if len(m.drivers) <= 0xffff {
		m.drivers = append(m.drivers, driver)
		return providerDriver(uint16(len(m.drivers) - 1))
	}
	return providerUnknown
}

func (m *rateMember) references(id uint16) bool {
	for _, bucket := range m.buckets {
		if bucket.provider == providerDriver(id) {
			return true
		}
	}
	for _, parts := range m.providerSplits {
		if _, ok := parts[id]; ok {
			return true
		}
	}
	return false
}

func containsU16(values []uint16, value uint16) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func (m *rateMember) historyProviders(slices []historySlice, latest *rateCounter, linked bool) []rateAttribution {
	var held []uint16
	providers := make([]rateAttribution, len(slices))
	for index := len(slices) - 1; index >= 0; index-- {
		slice := slices[index]
		linked = linked && slice.complete && !slice.gap && !slice.discontinuous
		if len(slice.byDriver) > 0 {
			providers[index] = m.recorded(slice, &held)
		} else if linked && latest != nil {
			providers[index] = rateAttribution{provider: m.named(latest.driver, &held)}
		}
	}
	return providers
}

func (m *rateMember) named(driver string, held *[]uint16) rateProvider {
	provider := m.holding(driver, *held)
	if provider.kind == 1 {
		*held = append(*held, provider.driver)
	}
	return provider
}

func (m *rateMember) recorded(slice historySlice, held *[]uint16) rateAttribution {
	parts := map[uint16]uint64{}
	total := uint64(0)
	for _, part := range slice.byDriver {
		if provider := m.named(part.driver, held); provider.kind == 1 {
			parts[provider.driver] += part.tokens
			total += part.tokens
		}
	}
	switch {
	case len(parts) == 0:
		return rateAttribution{}
	case len(parts) == 1 && total == slice.inputTokens+slice.outputTokens:
		for id := range parts {
			return rateAttribution{provider: providerDriver(id)}
		}
	}
	return rateAttribution{provider: providerMixed, parts: parts}
}

func (m *rateMember) reset(index int, slot uint64) {
	if old := m.buckets[index].slot; old != nil {
		delete(m.providerSplits, *old)
	}
	m.generation++
	m.buckets[index] = rateBucket{slot: ptr(slot)}
}

func (m *rateMember) observeSlot(index int, evidence, gap bool) {
	bucket := &m.buckets[index]
	if evidence && !bucket.evidence || gap && !bucket.gap {
		m.generation++
		bucket.evidence = bucket.evidence || evidence
		bucket.gap = bucket.gap || gap
	}
}

func (m *rateMember) interval(sampled *uint64, now uint64, evidence, gap bool, tokens uint64, provider rateProvider, slots int) {
	m.sampled = ptr(now)
	if !m.reporter {
		return
	}
	if len(m.buckets) == 0 {
		m.buckets = make([]rateBucket, slots)
	}
	end := now / rateSlotMS
	start := end
	if sampled != nil {
		start = *sampled/rateSlotMS + 1
	}
	if floor := satSub64(end, uint64(slots)-1); start < floor {
		start = floor
	}
	for slot := start; slot <= end; slot++ {
		index := int(slot % uint64(slots))
		if bucket := m.buckets[index]; bucket.slot == nil || *bucket.slot != slot {
			m.reset(index, slot)
		}
		m.observeSlot(index, evidence, gap)
	}
	index := int(end % uint64(slots))
	if bucket := m.buckets[index]; bucket.slot == nil || *bucket.slot != end {
		m.reset(index, end)
	}
	bucket := &m.buckets[index]
	m.observeSlot(index, evidence, gap)
	if tokens > 0 {
		m.generation++
		if bucket.tokens == 0 || bucket.provider == provider {
			bucket.provider = provider
		} else {
			portions := maps.Collect(providerTokensIn(*bucket, m.providerSplits))
			if provider.kind == 1 {
				portions[provider.driver] += tokens
			}
			if m.providerSplits == nil {
				m.providerSplits = map[uint64]map[uint16]uint64{}
			}
			m.providerSplits[end] = portions
			bucket.provider = providerMixed
		}
	}
	bucket.tokens += tokens
}

func satSub64(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

func (m *rateMember) reading(now uint64, window TokenWindow) (rateReading, uint64, bool) {
	if m.began == nil {
		return rateReading{}, 0, false
	}
	windowMS := uint64(window)
	span := min(satSub64(now, *m.began), windowMS)
	end, count := now/rateSlotMS, windowMS/rateSlotMS
	p := &m.projection
	if p.generation == m.generation && p.window == window && p.at <= now && now <= p.through {
		reading := p.reading
		reading.span, reading.partial = span, reading.partial || span < windowMS
		return reading, p.covered, p.evidence
	}
	// A history interval may cross the rolling cutoff before the slot ends.
	through := now + (rateSlotMS - 1 - now%rateSlotMS)
	reading := rateReading{}
	evidence := false
	observed, covered := uint64(0), uint64(0)
	for _, bucket := range m.buckets {
		if bucket.slot == nil || *bucket.slot > end || end-*bucket.slot >= count {
			continue
		}
		cut := bucket.sourceFrom != nil && *bucket.sourceFrom < satSub64(now, windowMS)
		if !cut {
			if bucket.sourceFrom != nil && *bucket.sourceFrom <= now {
				through = min(through, *bucket.sourceFrom+windowMS)
			}
			reading.tokens += bucket.tokens
			evidence = evidence || bucket.tokens > 0
		}
		reading.partial = reading.partial || cut || bucket.gap
		evidence = evidence || bucket.evidence
		if bucket.evidence {
			covered++
		}
		observed++
	}
	reading.partial = reading.partial || observed < count
	*p = rateProjection{generation: m.generation, window: window, at: now, through: through, reading: reading, covered: covered, evidence: evidence}
	reading.span, reading.partial = span, reading.partial || span < windowMS
	return reading, covered, evidence
}

// currentDriverOf is the driver the member is on, when a limit names it.
func (r *boardRate) currentDriverOf(id string) (string, bool) {
	member := r.members[id]
	if member == nil || member.currentDriver == nil || int(*member.currentDriver) >= len(member.drivers) {
		return "", false
	}
	return member.drivers[*member.currentDriver], true
}

func (r *boardRate) member(id string) *rateMember {
	member := r.members[id]
	if member == nil {
		member = &rateMember{}
		r.members[id] = member
	}
	return member
}

// seed replaces the authoritative recent range, keeping older observations.
func (r *boardRate) seed(input rateInput, seeds map[string]*historySeed, now uint64) {
	r.retain(input)
	for _, id := range sortedKeys(input.resumes) {
		state := r.member(id)
		state.observeDriver(input.resumes[id])
		seed := seeds[id]
		if seed == nil {
			state.seeded = now
			state.previous, state.blocked = nil, true
			state.interval(state.sampled, now, false, state.reporter, 0, providerUnknown, r.slots)
			continue
		}
		if seed.through > now {
			state.seeded = now
			state.previous, state.blocked = nil, true
			continue
		}
		state.generation++
		state.seeded = seed.through
		state.reporter = state.reporter || seed.reporting
		if seed.available != nil {
			began := *seed.available
			if state.began != nil {
				began = min(began, *state.began)
			}
			state.began = &began
		}
		if len(state.buckets) == 0 {
			state.buckets = make([]rateBucket, r.slots)
		}
		for index, bucket := range state.buckets {
			if bucket.slot != nil && *bucket.slot >= seed.from/rateSlotMS {
				delete(state.providerSplits, *bucket.slot)
				state.buckets[index] = rateBucket{}
			}
		}
		latest, hasLatest := readRateCounter(seed.latest)
		var latestRef *rateCounter
		if hasLatest {
			latestRef = &latest
		}
		linked := hasLatest && latest.complete && seed.sampled != nil
		providers := state.historyProviders(seed.buckets, latestRef, linked)
		for i, slice := range seed.buckets {
			attribution := providers[i]
			first, last := slice.fromMS/rateSlotMS, (slice.toMS-1)/rateSlotMS
			for slot := first; slot <= last; slot++ {
				index := int(slot % uint64(r.slots))
				if old := state.buckets[index].slot; old != nil {
					delete(state.providerSplits, *old)
				}
				state.buckets[index] = rateBucket{slot: ptr(slot), evidence: slice.complete,
					gap: !slice.complete || slice.gap || slice.discontinuous, history: true, coveredMS: ptr(uint32(0))}
			}
			bucket := &state.buckets[int(last%uint64(r.slots))]
			bucket.tokens = slice.inputTokens + slice.outputTokens
			bucket.provider = attribution.provider
			bucket.sourceFrom = ptr(slice.fromMS)
			bucket.history, bucket.coveredMS = true, nil
			if slice.coveredMS <= 0xffffffff {
				bucket.coveredMS = ptr(uint32(slice.coveredMS))
			}
			bucket.evidence = bucket.evidence || slice.coveredMS > 0
			if attribution.provider == providerMixed {
				if state.providerSplits == nil {
					state.providerSplits = map[uint64]map[uint16]uint64{}
				}
				state.providerSplits[last] = attribution.parts
			}
		}
		state.previous = latestRef
		state.blocked = latestRef == nil || latestRef.gap
		state.sampled = seed.sampled
	}
}

// sample returns only positive deltas between comparable live counters.
func (r *boardRate) sample(input rateInput, now uint64) uint64 {
	var gained uint64
	r.lastSuccess = ptr(now)
	r.retain(input)
	for _, id := range sortedKeys(input.resumes) {
		resume := input.resumes[id]
		state := r.member(id)
		state.observeDriver(resume)
		state.model = nil
		if model, ok := resumeModel(resume); ok {
			state.model = &model
		}
		if _, ok := Path(resume, "consumption").(*Object); ok {
			state.reporter = true
		}
		next, ok := readRateCounter(resume)
		if !ok {
			state.blocked = true
			state.interval(state.sampled, now, false, state.reporter, 0, providerUnknown, r.slots)
			continue
		}
		state.reporter = true
		if previous := state.previous; previous != nil && previous.sameKey(next) &&
			(next.sequence < previous.sequence || next.observed < previous.observed || next.sequence == previous.sequence && next != *previous) {
			state.blocked = true
			state.interval(state.sampled, now, false, true, 0, providerUnknown, r.slots)
			continue
		}
		if next.gap {
			state.previous, state.blocked = &next, true
			state.interval(state.sampled, now, false, true, 0, providerUnknown, r.slots)
			continue
		}
		previous := state.previous
		continuous := previous != nil && !state.blocked && !previous.gap && previous.sameKey(next) &&
			next.input >= previous.input && next.output >= previous.output && next.cached >= previous.cached &&
			next.cached-previous.cached <= next.input-previous.input
		evidence, gap, tokens := false, previous != nil || state.sampled != nil && *state.sampled < now, uint64(0)
		if continuous {
			evidence, gap = previous.complete && next.complete, !previous.complete || !next.complete
			tokens = next.input - previous.input + next.output - previous.output
			if tokens > 0 {
				gained += tokens
				state.lastBurn = now
			}
		} else if next.observed >= state.seeded {
			r.unread = true
		}
		if state.began == nil {
			state.began = ptr(now)
		}
		provider := state.driver(next.driver)
		state.previous, state.blocked = &next, false
		state.interval(state.sampled, now, evidence, gap, tokens, provider, r.slots)
	}
	return gained
}

func (r *boardRate) retain(input rateInput) {
	for id := range r.members {
		if _, ok := input.resumes[id]; !ok {
			delete(r.members, id)
		}
	}
}

// failed marks a failed read: it cannot bridge unobserved intervals.
func (r *boardRate) failed(now, everyMS uint64) {
	gap := r.lastSuccess != nil && satSub64(now, *r.lastSuccess) >= everyMS*2
	for _, id := range sortedKeys(r.members) {
		member := r.members[id]
		member.blocked = true
		member.interval(member.sampled, now, false, gap, 0, providerUnknown, r.slots)
	}
}

func (r *boardRate) observation(id string, now uint64, window TokenWindow) (rateReading, uint64, bool) {
	member := r.members[id]
	if member == nil {
		return rateReading{}, 0, false
	}
	return member.reading(now, window)
}

func (r *boardRate) model(id string) (string, bool) {
	if member := r.members[id]; member != nil && member.model != nil {
		return *member.model, true
	}
	return "", false
}

// reading sums every member's reading in the window.
func (r *boardRate) reading(now uint64, window TokenWindow) (rateReading, bool) {
	sum := rateReading{span: uint64(window)}
	evidence := false
	for _, id := range sortedKeys(r.members) {
		if reading, _, ok := r.members[id].reading(now, window); ok {
			sum.tokens += reading.tokens
			sum.partial = sum.partial || reading.partial
			sum.span = min(sum.span, reading.span)
			evidence = true
		} else {
			sum.partial = true
		}
	}
	return sum, evidence
}

func (r *boardRate) reporter(id string) bool {
	member := r.members[id]
	return member != nil && member.reporter
}

// rateBarEnd is the end of bar index of eight bucket-aligned bars.
func rateBarEnd(now uint64, window TokenWindow, index int) uint64 {
	slots := ceilDiv(uint64(window)/rateSlotMS, 8)
	return (satSub64(now/rateSlotMS, uint64(7-min(index, 7))*slots) + 1) * rateSlotMS
}

func ceilDiv(a, b uint64) uint64 { return (a + b - 1) / b }

func (r *boardRate) trend(now uint64, window TokenWindow, bars int) []*float64 {
	var members []*rateMember
	for _, id := range sortedKeys(r.members) {
		members = append(members, r.members[id])
	}
	return rateTrend(members, now, window, bars, false)
}

func (r *boardRate) memberTrend(id string, now uint64, window TokenWindow, bars int) []*float64 {
	var members []*rateMember
	if member := r.members[id]; member != nil {
		members = append(members, member)
	}
	return rateTrend(members, now, window, bars, false)
}

func (r *boardRate) memberActivity(id string, now uint64, window TokenWindow, bars int) []*float64 {
	var members []*rateMember
	if member := r.members[id]; member != nil {
		members = append(members, member)
	}
	return rateTrend(members, now, window, bars, true)
}

func (member *rateMember) hasGap(from, now uint64) bool {
	for _, bucket := range member.buckets {
		if bucket.gap && bucket.slot != nil && *bucket.slot >= from/rateSlotMS && *bucket.slot <= now/rateSlotMS {
			return true
		}
	}
	return false
}

func rateTrend(members []*rateMember, now uint64, window TokenWindow, bars int, wholeCells bool) []*float64 {
	trend := make([]*float64, bars)
	if bars == 0 {
		return trend
	}
	barSlots := max(1, ceilDiv(uint64(window)/rateSlotMS, uint64(bars)))
	end, from := now/rateSlotMS, satSub64(now, uint64(window))
	// Distance from the open slot assigns each bucket to exactly one bar.
	// Keep integer sums until all members have contributed.
	type bin struct {
		tokens uint64
		value  float64
	}
	bins := make([]bin, bars)
	for _, member := range members {
		for i := range member.buckets {
			bucket := &member.buckets[i]
			if bucket.slot == nil || *bucket.slot > end {
				continue
			}
			back := (end - *bucket.slot) / barSlots
			if back >= uint64(bars) {
				continue
			}
			if wholeCells && bucket.history {
				first := satSub64(end-back*barSlots, barSlots-1)
				if bucket.sourceFrom == nil || *bucket.sourceFrom < first*rateSlotMS {
					continue
				}
			}
			index := bars - 1 - int(back)
			if bucket.sourceFrom == nil || *bucket.sourceFrom >= from {
				bins[index].tokens += bucket.tokens
			}
			if bucket.evidence || bins[index].tokens > 0 {
				trend[index] = &bins[index].value
			}
		}
	}
	for i := range bins {
		bins[i].value = float64(bins[i].tokens)
	}
	return trend
}

// historySlice is one closed bucket of Core's consumption history.
type historySlice struct {
	fromMS, toMS                            uint64
	inputTokens, outputTokens, cachedTokens uint64
	coveredMS                               uint64
	complete, gap, discontinuous            bool
	byDriver                                []driverTokens
}

type driverTokens struct {
	driver string
	tokens uint64
}

// historySeed is one identity's recent window of consumption history.
type historySeed struct {
	from, through      uint64
	available, sampled *uint64
	latest             any
	reporting          bool
	buckets            []historySlice
}

const historyMaxDrivers = 4

// readHistorySeed is Seed::read: one identity's window from a
// consumption-history response, or nothing when any field is off-contract.
func readHistorySeed(response, row any, window uint64) (*historySeed, bool) {
	return readHistoryCut(response, row, window, 120, nil)
}

func readHistoryCut(response, row any, window uint64, maximum int, cut *uint64) (*historySeed, bool) {
	asOf, ok := U64(Path(response, "asOfMs"))
	if !ok || asOf > rateSafe {
		return nil, false
	}
	through, ok := U64(Path(response, "throughMs"))
	if !ok || through%rateSlotMS != 0 || through > asOf || asOf-through > 60_000 ||
		(cut == nil && through != asOf/rateSlotMS*rateSlotMS) || (cut != nil && through != *cut) {
		return nil, false
	}
	if resolution, ok := U64(Path(response, "resolutionMs")); !ok || resolution != rateSlotMS {
		return nil, false
	}
	retained, ok := U64(Path(response, "retainedFromMs"))
	if found, _ := Bool(Path(row, "found")); !ok || retained != satSub64(through, 7_200_000) || !found {
		return nil, false
	}
	windows, _ := Arr(Path(row, "windows"))
	var reading any
	for _, candidate := range windows {
		if n, ok := U64(Path(candidate, "windowMs")); ok && n == window {
			reading = candidate
			break
		}
	}
	if reading == nil {
		return nil, false
	}
	from, ok1 := U64(Path(reading, "fromMs"))
	to, ok2 := U64(Path(reading, "toMs"))
	bucketMS, ok3 := U64(Path(reading, "bucketMs"))
	if !ok1 || !ok2 || !ok3 || from != satSub64(through, window) || to != through || bucketMS != ceilDiv(window/rateSlotMS, uint64(maximum))*rateSlotMS {
		return nil, false
	}
	buckets, ok := readHistorySlices(reading, from, through, bucketMS, maximum)
	if !ok {
		return nil, false
	}
	timestamp := func(key string) (*uint64, bool) {
		value := Path(row, key)
		if value == nil {
			return nil, true
		}
		at, ok := U64(value)
		if !ok || at < retained || at >= through {
			return nil, false
		}
		return &at, true
	}
	seed := &historySeed{from: from, through: through, latest: Path(row, "latest"), buckets: buckets}
	if seed.available, ok = timestamp("availableFromMs"); !ok {
		return nil, false
	}
	if seed.sampled, ok = timestamp("lastSampleAtMs"); !ok {
		return nil, false
	}
	if seed.reporting, ok = Bool(Path(row, "reporting")); !ok {
		return nil, false
	}
	return seed, true
}

func readByDriver(bucket any) []driverTokens {
	rows, _ := Arr(Path(bucket, "byDriver"))
	if len(rows) < 1 || len(rows) > historyMaxDrivers {
		return nil
	}
	input, output := uint64(0), uint64(0)
	var parts []driverTokens
	seen := map[string]bool{}
	for _, row := range rows {
		i, ok1 := U64(Path(row, "inputTokens"))
		o, ok2 := U64(Path(row, "outputTokens"))
		c, ok3 := U64(Path(row, "cachedInputTokens"))
		driver, ok4 := Str(Path(row, "driver"))
		if !ok1 || !ok2 || !ok3 || !ok4 || len(driver) < 1 || len(driver) > 64 || c > i || seen[driver] ||
			input+i < input || output+o < output {
			return nil
		}
		seen[driver] = true
		input, output = input+i, output+o
		parts = append(parts, driverTokens{driver, i + o})
	}
	bucketInput, ok1 := U64(Path(bucket, "inputTokens"))
	bucketOutput, ok2 := U64(Path(bucket, "outputTokens"))
	if !ok1 || !ok2 || input > bucketInput || output > bucketOutput {
		return nil
	}
	return parts
}

func readHistorySlices(reading any, from, through, bucketMS uint64, maximum int) ([]historySlice, bool) {
	rows, ok := Arr(Path(reading, "buckets"))
	if !ok || len(rows) > maximum {
		return nil, false
	}
	var slices []historySlice
	cursor := from
	for _, row := range rows {
		var s historySlice
		fields := []struct {
			key string
			to  *uint64
		}{{"fromMs", &s.fromMS}, {"toMs", &s.toMS}, {"inputTokens", &s.inputTokens}, {"outputTokens", &s.outputTokens}, {"cachedInputTokens", &s.cachedTokens}, {"coveredMs", &s.coveredMS}}
		for _, field := range fields {
			if *field.to, ok = U64(Path(row, field.key)); !ok {
				return nil, false
			}
		}
		flags := []struct {
			key string
			to  *bool
		}{{"complete", &s.complete}, {"gap", &s.gap}, {"discontinuous", &s.discontinuous}}
		for _, flag := range flags {
			if *flag.to, ok = Bool(Path(row, flag.key)); !ok {
				return nil, false
			}
		}
		s.byDriver = readByDriver(row)
		if s.fromMS != cursor || s.toMS != min(cursor+bucketMS, through) || s.toMS <= cursor ||
			s.coveredMS > s.toMS-cursor || s.inputTokens > rateSafe || s.outputTokens > rateSafe-s.inputTokens ||
			s.cachedTokens > s.inputTokens || s.complete && (s.gap || s.coveredMS != s.toMS-cursor) {
			return nil, false
		}
		cursor = s.toMS
		slices = append(slices, s)
	}
	return slices, cursor == through
}
