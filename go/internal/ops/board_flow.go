package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type flowRoute struct{ from, to string }
type flowGain struct{ at, n uint64 }
type liveFlow struct {
	open, history, failed, reading bool
	traffic                        *exchangeTraffic
	next                           time.Time
	first                          uint64
	gains                          map[flowRoute][]flowGain
	page, pages                    int
	heat                           flowHeat
}

func readFlow(doc any) *exchangeTraffic {
	since, ok := U64(Path(doc, "sinceMs"))
	at, valid := U64(Path(doc, "observedAtMs"))
	rows, listed := Arr(Path(doc, "rows"))
	if !ok || !valid || !listed || at < since {
		return nil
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
			return nil
		}
		if kind == "talk" || kind == "reply" {
			pairs = append(pairs, trafficFlow{from, to, count})
		}
	}
	traffic, err := newExchangeTraffic(since, at, pairs)
	if err != nil {
		return nil
	}
	return traffic
}

func (f *liveFlow) apply(next *exchangeTraffic, now uint64) bool {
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
		for len(bins) > 0 && satSub64(now, bins[0].at) >= 120000 {
			bins = bins[1:]
		}
		if len(bins) == 0 {
			delete(f.gains, route)
		} else {
			f.gains[route] = bins
		}
	}
	if f.traffic != nil && !f.failed {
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
			bins := f.gains[key]
			if len(bins) > 0 && bins[len(bins)-1].at/5000 == now/5000 {
				bins[len(bins)-1].n += edge.count - old
			} else {
				bins = append(bins, flowGain{now, edge.count - old})
			}
			f.gains[key] = bins
		}
	}
	f.traffic, f.failed = next, false
	return changed
}

func (a *boardApp) flowJob(now time.Time) (LaneJob, bool) {
	f := &a.flow
	if !f.open || f.reading || now.Before(f.next) {
		return LaneJob{}, false
	}
	f.reading = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		start := time.Now()
		doc, err := core.JSONWithin([]string{"x", "flow", "--since", "1h", "--bucket", "1h"}, 2*time.Second)
		var result *exchangeTraffic
		if err == nil {
			result = readFlow(doc)
		}
		elapsed := time.Since(start)
		return func(a *boardApp) {
			f := &a.flow
			f.reading = false
			if !f.open {
				return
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
