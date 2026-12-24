package ops

import (
	"maps"
	"slices"
	"time"
)

const (
	liveHourMS = 3_600_000
	liveSlots  = liveHourMS / rateSlotMS
)

// The chart window is a projection. Switching it never discards the fine ring
// or starts another read. A new roster needs a fresh historical seed, and so
// does a live counter the meter could not compare (a first or a new session).
type liveHistory struct {
	meter        *boardMeter
	roster       []string
	reading, due bool
	retryAt      uint64
}

func (a *boardApp) sampleMeters(now uint64) {
	if a.snapshot() == nil {
		return
	}
	a.nowMS = now
	home := a.view.home
	h := &a.history
	ids := sortedKeys(home.live.input.resumes)
	next := map[string]*boardMeter{}
	for name, v := range a.view.homeRate {
		if !v.settings.Enabled {
			continue
		}
		m := a.homeMeter(name)
		if m == nil {
			m = newBoardMeter(v.settings, v.input, now)
			h.due = true
		} else {
			m.sample(&v.input, now)
		}
		next[name] = m
	}
	a.meters = next
	a.activityData.spend = spendProjection{}
	if !slices.Equal(ids, h.roster) {
		h.roster, h.due, h.retryAt = ids, true, 0
	}
	v := home.live
	if h.meter == nil {
		h.meter = newBoardMeter(v.settings, v.input, now)
	} else if gained := h.meter.sample(&v.input, now); gained > 0 && a.motionEnabled() {
		a.pulse.rail = newPulseRail(now, gained)
	}
	h.readMissed(now)
	burn := make(map[string]*bool, len(ids))
	for id, m := range h.meter.rate.members {
		if !m.blocked {
			burn[id] = ptr(m.lastBurn == now)
		}
	}
	a.observeBurn(burn, now)
	a.projectActivityRing()
}

// readMissed asks once for the usage a live sample could not measure. Core
// answers with closed slots, so the read waits for the current one to end.
func (h *liveHistory) readMissed(now uint64) {
	if !h.meter.rate.unread {
		return
	}
	h.meter.rate.unread = false
	if !h.due {
		h.due, h.retryAt = true, (now/rateSlotMS+1)*rateSlotMS
	}
}

func (a *boardApp) liveHistoryJob() (LaneJob, bool) {
	h := &a.history
	if !h.due || h.reading || len(h.roster) == 0 || a.nowMS < h.retryAt || (len(a.meters) == 0 && !a.liveBoard()) {
		return LaneJob{}, false
	}
	ids := h.roster
	through := a.nowMS / rateSlotMS * rateSlotMS
	h.reading, h.due = true, false
	return LaneJob{work: func(core *Core) func(*boardApp) {
		seeds, ok := readLiveHistory(ids, through, core.APIWithin)
		return func(a *boardApp) {
			h := &a.history
			h.reading = false
			if a.snapshot() == nil || !slices.Equal(ids, h.roster) {
				return
			}
			if !ok {
				// Do not erase good samples or spin the read lane on an unavailable Core.
				h.retryAt, h.due = a.nowMS+30_000, true
				return
			}
			h.meter.seed(a.view.home.live.input, seeds, a.nowMS, true)
			h.readMissed(a.nowMS)
			a.applyHistory(historyRead{seeds: seeds, reseedRecent: true})
			a.projectActivityRing()
		}
	}}, true
}

// Pin one closed cut across pages. Sixteen identities leave space for driver
// splits inside the transport's 16 MiB response cap. All pages share a deadline.
func readLiveHistory(ids []string, through uint64, read func(string, any, time.Duration) (any, *SquadError)) (map[string]*historySeed, bool) {
	return readRecentHistory(ids, through, liveHourMS, liveSlots, read)
}

// readWindowTotals reads one total a member for the closed slots of a window
// that ends in the open slot at through. Slots matter only to a member whose
// tokens are not all split by driver: the rate then decides each slot's owner.
func readWindowTotals(ids []string, through uint64, window TokenWindow, read func(string, any, time.Duration) (any, *SquadError)) (map[string]*historySeed, bool) {
	seeds, ok := readRecentHistory(ids, through, uint64(window)-rateSlotMS, 1, read)
	if !ok {
		return nil, false
	}
	var slots []string
	for _, id := range ids {
		if seed := seeds[id]; seed != nil && !seed.split() {
			slots = append(slots, id)
		}
	}
	fine, ok := readLiveHistory(slots, through, read)
	maps.Copy(seeds, fine)
	return seeds, ok
}

// split says that every token of the seed has a recorded driver.
func (s *historySeed) split() bool {
	for _, slice := range s.buckets {
		tokens := slice.inputTokens + slice.outputTokens
		for _, part := range slice.byDriver {
			tokens -= part.tokens
		}
		if tokens != 0 {
			return false
		}
	}
	return true
}

func readRecentHistory(ids []string, through, window, slots uint64, read func(string, any, time.Duration) (any, *SquadError)) (map[string]*historySeed, bool) {
	deadline := time.Now().Add(4 * time.Second)
	seeds := map[string]*historySeed{}
	for page := range slices.Chunk(ids, 16) {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, false
		}
		response, err := read("consumption.history", Obj("identityIds", stringsJSON(page), "windowsMs", []any{Num(window)}, "maxBuckets", Num(slots), "throughMs", Num(through)), remaining)
		if err != nil {
			return nil, false
		}
		rows, ok := Arr(Path(response, "identities"))
		if !ok || len(rows) != len(page) {
			return nil, false
		}
		seen := map[string]bool{}
		for _, row := range rows {
			id, ok := Str(Path(row, "id"))
			found, valid := Bool(Path(row, "found"))
			if !ok || !valid || seen[id] || !slices.Contains(page, id) {
				return nil, false
			}
			seen[id] = true
			if !found {
				continue
			}
			seed, ok := readHistoryCut(response, row, window, int(slots), &through)
			if !ok {
				return nil, false
			}
			seeds[id] = seed
		}
	}
	return seeds, true
}
