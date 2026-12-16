package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// A missing cell is not a measured zero. Only compare closed cells.
type liveTrend [12]*uint64

func (t liveTrend) closed() (last *uint64, delta *int64) {
	sum := func(cells []*uint64) *uint64 {
		var total uint64
		for _, v := range cells {
			if v == nil {
				return nil
			}
			total += *v
		}
		return &total
	}
	last = sum(t[8:11])
	if prev := sum(t[5:8]); last != nil && prev != nil {
		delta = ptr(int64(*last) - int64(*prev))
	}
	return
}

func (t liveTrend) spark(width int) string {
	cells := t[len(t)-min(len(t), max(0, width)):]
	peak := uint64(1)
	for _, v := range cells {
		if v != nil {
			peak = max(peak, *v)
		}
	}
	var out strings.Builder
	for _, v := range cells {
		switch {
		case v == nil:
			out.WriteRune('·')
		case *v == 0:
			out.WriteRune('╌')
		default:
			out.WriteRune([]rune(" ▁▂▃▄▅▆")[ceilDiv(*v*6, peak)])
		}
	}
	return out.String()
}

type liveProvider struct {
	latest, burn uint64
	id           string
	tokens       uint64
	members      int
	trend        liveTrend
	limit        *limitStanding
}

type liveUsage struct {
	latest      map[string]uint64
	rows        map[string]rateReading
	trends      map[string]liveTrend
	leaders     []string
	providers   []*liveProvider
	total, peak uint64
	expected    int
	partial     bool
}

// text is every value the live panels show from u, for the frame clock's
// mark: the same text later means the same panels.
func (u liveUsage) text() string {
	var b strings.Builder
	cells := func(t liveTrend) {
		for _, v := range t {
			if v == nil {
				b.WriteString("-,")
			} else {
				fmt.Fprintf(&b, "%d,", *v)
			}
		}
	}
	fmt.Fprintf(&b, "%d %d %d %v %v|", u.total, u.peak, u.expected, u.partial, u.leaders)
	for _, id := range sortedKeys(u.rows) {
		fmt.Fprintf(&b, "%s=%v/%d;", id, u.rows[id], u.latest[id])
		cells(u.trends[id])
	}
	for _, p := range u.providers {
		fmt.Fprintf(&b, "|%s %d %d %d %d ", p.id, p.latest, p.burn, p.tokens, p.members)
		cells(p.trend)
	}
	return b.String()
}

// The live ring and retained rollups are different sources. Keep one
// projection for the visible source. A member can change inside a slot.
type usageProjection struct {
	window                 TokenWindow
	at, through, rosterGen uint64
	rate                   *boardRate
	versions               map[string]uint64
	limits                 []limitStanding
	usage                  liveUsage
}

func (p *usageProjection) current(a *boardApp, rate *boardRate, now uint64) bool {
	if rate == nil || p.rate != rate || p.window != a.liveWindow() || p.rosterGen != a.rosterGen ||
		now < p.at || now > p.through || len(p.limits) != len(a.limits) ||
		len(p.limits) != 0 && &p.limits[0] != &a.limits[0] || len(p.versions) != len(rate.members) {
		return false
	}
	for id, m := range rate.members {
		if version, ok := p.versions[id]; !ok || version != m.generation {
			return false
		}
	}
	return true
}

func (a *boardApp) liveUsageAt(now uint64) liveUsage {
	var rate *boardRate
	w := a.liveWindow()
	if w > liveHourMS {
		if a.activityData.span == w {
			rate = a.activityData.retained
		}
	} else if a.history.meter != nil {
		rate = a.history.meter.rate
	}
	if rate == nil || a.snapshot() == nil {
		return a.buildLiveUsage(now)
	}
	if a.usageCache.current(a, rate, now) {
		return a.usageCache.usage
	}
	u := a.buildLiveUsage(now)
	p := usageProjection{rate: rate, window: w, rosterGen: a.rosterGen, at: now, through: now + (rateSlotMS - 1 - now%rateSlotMS),
		limits: a.limits, versions: make(map[string]uint64, len(rate.members)), usage: u}
	for id, m := range rate.members {
		p.versions[id] = m.generation
		if w <= liveHourMS && m.began != nil {
			p.through = min(p.through, m.projection.through)
			// Before the member fills a window its measured span still advances.
			if satSub64(now, *m.began) < uint64(w) {
				p.through = now
			}
		}
	}
	a.usageCache = p
	return u
}

// buildLiveUsage uses the same window for ranking, distinct consumers, coverage,
// attribution and trend cells. Driver changes within a cell keep both portions.
func (a *boardApp) buildLiveUsage(now uint64) liveUsage {
	u := liveUsage{rows: map[string]rateReading{}, trends: map[string]liveTrend{}, latest: map[string]uint64{}}
	if a.snapshot() == nil {
		return u
	}
	roster := a.snapshot().Roster.Members
	u.expected = len(roster)
	several := map[string]bool{}
	groups := map[string]*liveProvider{}
	group := func(name string) *liveProvider {
		if groups[name] == nil {
			groups[name] = &liveProvider{id: name}
		}
		return groups[name]
	}
	for i := range a.limits {
		l := &a.limits[i]
		if l.provider.namesAccount() {
			several[l.provider.driver] = true
		}
		group(l.provider.boardName()).limit = l
	}
	w := a.liveWindow()
	var covered [12]bool
	for _, id := range sortedKeys(roster) {
		var reading rateReading
		var m *rateMember
		var ok bool
		if w > liveHourMS {
			m = a.retainedMember(id)
			reading, ok = a.memberUsageNow(id)
		} else {
			meter := a.history.meter
			if meter == nil {
				meter, _, _ = a.memberUsageObservation(id, w)
			}
			if meter != nil {
				m = meter.rate.members[id]
				reading, _, ok = meter.observation(id, w, now)
			}
		}
		if !ok || m == nil {
			continue
		}
		u.rows[id] = reading
		u.total += reading.tokens
		u.partial = u.partial || reading.partial
		if reading.tokens > 0 {
			u.leaders = append(u.leaders, id)
			u.peak = max(u.peak, reading.tokens)
		}
		buckets, splits := m.buckets, m.providerSplits
		seen := map[string]bool{}
		var trend liveTrend
		end, count := now/rateSlotMS, uint64(w)/rateSlotMS
		if w > liveHourMS {
			buckets, splits = m.retained.buckets, m.retained.splits
			end = m.retained.through/rateSlotMS - 1
		}
		for _, b := range buckets {
			if b.slot == nil || *b.slot > end || end-*b.slot >= count || (w <= liveHourMS && b.sourceFrom != nil && *b.sourceFrom < satSub64(now, uint64(w))) {
				continue
			}
			cell := 11 - int((end-*b.slot)/(count/12))
			exact := !b.history || b.sourceFrom != nil && *b.sourceFrom >= satSub64(end, (uint64(12-cell)*count/12)-1)*rateSlotMS
			if exact && b.evidence && !b.gap {
				covered[cell] = true
				if trend[cell] == nil {
					trend[cell] = ptr(uint64(0))
				}
			}
			if b.tokens == 0 {
				continue
			}
			at := *b.slot * rateSlotMS
			u.latest[id] = max(u.latest[id], at)
			if exact {
				trend[cell] = ptr(b.tokens + valueOrZero(trend[cell]))
			}
			add := func(name string, n uint64) {
				if n == 0 {
					return
				}
				g := group(name)
				g.latest = max(g.latest, at)
				if m.lastBurn/rateSlotMS == *b.slot {
					g.burn = max(g.burn, m.lastBurn)
				}
				if !seen[name] {
					g.members++
					seen[name] = true
				}
				g.tokens += n
				if exact {
					g.trend[cell] = ptr(n + valueOrZero(g.trend[cell]))
				}
			}
			remaining := b.tokens
			for driver, n := range providerTokensIn(b, splits) {
				if name, valid := m.nameOf(driver, several); valid && n <= remaining {
					add(name, n)
					remaining -= n
				}
			}
			add("", remaining)
		}
		u.trends[id] = trend
	}
	u.partial = u.partial || len(u.rows) < u.expected
	for _, id := range sortedKeys(groups) {
		g := groups[id]
		for i, known := range covered {
			if known && g.trend[i] == nil {
				g.trend[i] = ptr(uint64(0))
			}
		}
		u.providers = append(u.providers, g)
	}
	slices.SortStableFunc(u.providers, func(a, b *liveProvider) int { return cmp.Compare(b.tokens, a.tokens) })
	slices.SortStableFunc(u.leaders, func(a, b string) int { return cmp.Compare(u.rows[b].tokens, u.rows[a].tokens) })
	return u
}

func valueOrZero(v *uint64) uint64 {
	if v == nil {
		return 0
	}
	return *v
}
