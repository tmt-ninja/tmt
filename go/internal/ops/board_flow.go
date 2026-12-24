package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type flowRoute struct{ from, to string }
type flowGain struct{ at, n uint64 }
type liveFlow struct {
	members                        []flowMemberHit
	routes                         *flowRoutes
	view                           flowView
	viewHit, captionHit            tui.Rect
	sky, lamp                      tui.Rect
	onScreen                       []flowRoute
	choices                        [2]tui.Rect
	rotation                       int
	rotate                         [2]tui.Rect
	open, history, failed, reading bool
	traffic                        *exchangeTraffic
	buckets                        []uint64
	span                           uint64
	total                          uint64
	next                           time.Time
	sampled                        uint64
	flights                        map[flowRoute]uint64
	recent                         map[string]uint64
	gains                          map[flowRoute][]flowGain
	page, pages                    int
	heat                           flowHeat
	echo                           *flowEchoFeed
	held                           []flowHeld
}

const flowBucketMS = 30 * 60 * 1000

// Only the coarse tier includes the entire first UTC bucket.
func (a *boardApp) flowLabel() string {
	if a.liveWindow() > liveHourMS {
		return "~" + a.liveWindowLabel()
	}
	return a.liveWindowLabel()
}
func readBoardFlow(doc any, window ActivityWindow) (*exchangeTraffic, []uint64) {
	span := uint64(window.tokenWindow())
	step := uint64(flowBucketMS)
	if span <= liveHourMS {
		step = span / 60
	}
	got, ok := U64(Path(doc, "bucketMs"))
	at, _ := U64(Path(doc, "observedAtMs"))
	since, _ := U64(Path(doc, "sinceMs"))
	kinds, _ := Arr(Path(doc, "kinds"))
	talk, reply := false, false
	for _, kind := range kinds {
		talk = talk || kind == "talk"
		reply = reply || kind == "reply"
	}
	if !ok || got != step || !talk || !reply || since != satSub64(at, span)/step*step {
		return nil, nil
	}
	return readFlow(doc)
}

func readFlow(doc any) (*exchangeTraffic, []uint64) {
	since, ok := U64(Path(doc, "sinceMs"))
	at, valid := U64(Path(doc, "observedAtMs"))
	rows, listed := Arr(Path(doc, "rows"))
	if !ok || !valid || !listed || at < since {
		return nil, nil
	}
	step, _ := U64(Path(doc, "bucketMs"))
	var buckets []uint64
	if step > 0 && (at-since)/step <= 1440 {
		buckets = make([]uint64, (at-since)/step+1)
	}
	latest := map[flowRoute]uint64{}
	signals := map[flowRoute]flowSignal{}
	var total uint64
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
			if len(buckets) > 0 {
				bin := (start - since) / step
				if (start-since)%step != 0 || count+buckets[bin] < count {
					return nil, nil
				}
				buckets[bin] += count
			}
			if count+total < total {
				return nil, nil
			}
			total += count
			if from != nil && to != nil && count > 0 {
				key := flowRoute{*from, *to}
				latest[key] = max(latest[key], start)
				if step > 0 {
					existing := signals[key]
					if start > existing.at || (start == existing.at && (count > existing.n || count == existing.n && kind == "reply")) {
						signals[key] = flowSignal{at: start, step: step, n: count, reply: kind == "reply"}
					}
				}
			}
			pairs = append(pairs, trafficFlow{from, to, count})
		}
	}
	traffic, err := newExchangeTraffic(since, at, pairs)
	if err != nil {
		return nil, nil
	}
	traffic.latest = latest
	traffic.signals = signals
	return traffic, buckets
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
		f.gains = map[flowRoute][]flowGain{}
	}
	// Keep at most 720 observation intervals per route even on 30d.
	horizon := max(uint64(liveHourMS), f.span)
	interval := horizon / 720
	changed := false
	for route, bins := range f.gains {
		for len(bins) > 0 && satSub64(now, bins[0].at) >= horizon {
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
			if len(bins) > 0 && bins[len(bins)-1].at/interval == now/interval {
				bins[len(bins)-1].n += edge.count - old
				bins[len(bins)-1].at = now
			} else {
				bins = append(bins, flowGain{now, edge.count - old})
			}
			f.gains[key] = bins
		}
	}
	f.routes = nil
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
	window := a.liveWindowChoice()
	f.reading = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		start := time.Now()
		doc, err := core.BoardAPI().APIWithin("board.flow", Obj("window", window.liveLabel()), 2*time.Second)
		var result *exchangeTraffic
		var buckets []uint64
		if err == nil {
			result, buckets = readBoardFlow(doc, window)
		}
		elapsed := time.Since(start)
		return func(a *boardApp) {
			f := &a.flow
			f.reading = false
			if !a.showsTraffic() || window != a.liveWindowChoice() {
				return
			}
			if result != nil {
				f.buckets = buckets
				f.span = uint64(window.tokenWindow())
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
	if a.digest.held != nil {
		a.heldKey(k)
		return true
	}
	if k.Modifiers.Intersects(tui.KeyModControl | tui.KeyModAlt) {
		return true
	}
	switch {
	case k.Code == tui.CharKey('h'):
		a.openFlowHeld()
	case a.flow.view == flowGlobe && k.Code == tui.CharKey('c'):
		a.toggleFlowText()
	case a.flowSwitchKey(k):
		a.flow.chooseView(flowGlobe - a.flow.view)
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
		a.flow.echo = nil
		if k.Code == tui.CharKey('1') {
			a.selectTab(TabAgents)
		}
		if k.Code == tui.CharKey('2') {
			a.selectTab(TabActivity)
		}
	case k.Modifiers&^tui.KeyModShift == 0 && k.Code.Kind == tui.KeyChar && a.helpKey(string(k.Code.Char)):
		a.openHelp(false)
	case k.Code == tui.CharKey('H'):
		a.flow.history = !a.flow.history
		a.flow.page = 0
	case k.Code.Kind == tui.KeyRight:
		a.flow.page = min(a.flow.page+1, max(0, a.flow.pages-1))
	case k.Code.Kind == tui.KeyLeft:
		a.flow.page = max(0, a.flow.page-1)
	}
	return true
}
