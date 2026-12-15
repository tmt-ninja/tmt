package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type flowRoute struct{ from, to string }
type flowGain struct{ at, n uint64 }
type liveFlow struct {
	view                           flowView
	viewHit                        tui.Rect
	rotation                       int
	rotate                         [2]tui.Rect
	open, history, failed, reading bool
	traffic                        *exchangeTraffic
	halfHours                      []uint64
	total                          uint64
	next                           time.Time
	first                          uint64
	sampled                        uint64
	flights                        map[flowRoute]uint64
	recent                         map[string]uint64
	gains                          map[flowRoute][]flowGain
	page, pages                    int
	heat                           flowHeat
}

const flowBucketMS = 30 * 60 * 1000

func readFlow(doc any) (*exchangeTraffic, []uint64) {
	since, ok := U64(Path(doc, "sinceMs"))
	at, valid := U64(Path(doc, "observedAtMs"))
	rows, listed := Arr(Path(doc, "rows"))
	if !ok || !valid || !listed || at < since {
		return nil, nil
	}
	// Core rounds the start down to a UTC half-hour boundary. Keep each
	// bucket (including the current partial one) at its actual resolution.
	var halfHours []uint64
	if step, ok := U64(Path(doc, "bucketMs")); ok && step == flowBucketMS && at-since < liveHourMS+step {
		halfHours = make([]uint64, (at-since)/step+1)
	}
	var pairs []trafficFlow
	participant := func(v any) (*string, bool) {
		if v == nil {
			return nil, true
		}
		s, ok := Str(v)
		return &s, ok
	}
	for _, row := range rows {
		start, ok := U64(Path(row, "bucketStartMs"))
		from, f := participant(Path(row, "senderIdentityId"))
		to, t := participant(Path(row, "recipientIdentityId"))
		kind, k := Str(Path(row, "kind"))
		count, c := U64(Path(row, "count"))
		if !ok || start < since || start > at || !f || !t || !k || !c {
			return nil, nil
		}
		if kind == "talk" || kind == "reply" {
			if len(halfHours) > 0 {
				bin := (start - since) / flowBucketMS
				if (start-since)%flowBucketMS != 0 || count+halfHours[bin] < count {
					return nil, nil
				}
				halfHours[bin] += count
			}
			pairs = append(pairs, trafficFlow{from, to, count})
		}
	}
	traffic, err := newExchangeTraffic(since, at, pairs)
	if err != nil {
		return nil, nil
	}
	return traffic, halfHours
}

func (f *liveFlow) apply(next *exchangeTraffic, now uint64) bool {
	f.flights = nil
	for id, at := range f.recent {
		if satSub64(now, at) >= burnCueMS {
			delete(f.recent, id)
		}
	}
	if next == nil {
		f.failed = true
		return false
	}
	if f.traffic == nil {
		f.first = now
		f.gains = map[flowRoute][]flowGain{}
	}
	changed := false
	for route, bins := range f.gains {
		for len(bins) > 0 && satSub64(now, bins[0].at) >= liveHourMS {
			bins = bins[1:]
		}
		if len(bins) == 0 {
			delete(f.gains, route)
		} else {
			f.gains[route] = bins
		}
	}
	// A slow read can still establish a gain. Only fresh comparisons
	// animate a delivery. Never bridge a failed read or a long absence.
	elapsed := satSub64(now, f.sampled)
	if f.traffic != nil && !f.failed && elapsed < 60_000 {
		for _, edge := range next.flows {
			if edge.sender == nil || edge.recipient == nil {
				continue
			}
			key := flowRoute{*edge.sender, *edge.recipient}
			old, _ := f.traffic.count(key.from, key.to)
			if edge.count <= old {
				continue
			}
			changed = true
			if elapsed < 5000 {
				if f.flights == nil {
					f.flights = map[flowRoute]uint64{}
				}
				f.flights[key] = now
				if f.recent == nil {
					f.recent = map[string]uint64{}
				}
				f.recent[key.from], f.recent[key.to] = now, now
			}
			bins := f.gains[key]
			if len(bins) > 0 && bins[len(bins)-1].at/5000 == now/5000 {
				bins[len(bins)-1].n += edge.count - old
				bins[len(bins)-1].at = now
			} else {
				bins = append(bins, flowGain{now, edge.count - old})
			}
			f.gains[key] = bins
		}
	}
	f.traffic, f.failed = next, false
	f.total = 0
	for _, edge := range next.flows {
		f.total += edge.count
	}
	f.sampled = now
	return changed
}

func (a *boardApp) showsTraffic() bool {
	return !a.isFramed() && (a.flow.open || a.instruments(a.screen))
}

func (a *boardApp) flowJob(now time.Time) (LaneJob, bool) {
	f := &a.flow
	if !a.showsTraffic() || f.reading || now.Before(f.next) {
		return LaneJob{}, false
	}
	f.reading = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		start := time.Now()
		doc, err := core.JSONWithin([]string{"x", "flow", "--since", "1h", "--bucket", "30m"}, 2*time.Second)
		var result *exchangeTraffic
		var halfHours []uint64
		if err == nil {
			result, halfHours = readFlow(doc)
		}
		elapsed := time.Since(start)
		return func(a *boardApp) {
			f := &a.flow
			f.reading = false
			if !a.showsTraffic() {
				return
			}
			if result != nil {
				f.halfHours = halfHours
			}
			delay := time.Second
			if f.apply(result, nowMS()) {
				delay = 650 * time.Millisecond
			}
			f.next = time.Now().Add(max(delay, 4*elapsed))
		}
	}}, true
}

func (a *boardApp) flowKey(k tui.KeyEvent) bool {
	if !a.flow.open {
		return false
	}
	if k.Modifiers.Intersects(tui.KeyModControl | tui.KeyModAlt) {
		return true
	}
	switch {
	case k.Code == tui.CharKey('v') && a.bindings()["v"] == nil:
		a.openFlowView()
	case a.flow.view == flowGlobe && k.Code.Kind == tui.KeyUp:
		a.flow.turn(-1)
	case a.flow.view == flowGlobe && k.Code.Kind == tui.KeyDown:
		a.flow.turn(1)
	case k.Code == tui.CharKey('q'):
		a.quit = true
	case k.Code.Kind == tui.KeyEsc || k.Code == tui.CharKey('1') || k.Code == tui.CharKey('2'):
		a.flow.open = false
		if k.Code == tui.CharKey('1') {
			a.selectTab(TabAgents)
		}
		if k.Code == tui.CharKey('2') {
			a.selectTab(TabActivity)
		}
	case k.Code == tui.CharKey('H'):
		a.flow.history = !a.flow.history
		a.flow.first = 0
		a.flow.page = 0
	case k.Code.Kind == tui.KeyRight:
		a.flow.page = min(a.flow.page+1, max(0, a.flow.pages-1))
	case k.Code.Kind == tui.KeyLeft:
		a.flow.page = max(0, a.flow.page-1)
	}
	return true
}
