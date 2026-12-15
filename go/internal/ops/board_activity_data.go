package ops

import (
	"cmp"
	"slices"
	"time"
)

type activityData struct {
	ids             []string
	window          DigestWindow
	rows            map[string][]historySlice
	unavailable     map[string]bool
	next            time.Time
	reading, failed bool
	each, selected  int
	cost            bool
}

func (w DigestWindow) bars() int { return [...]int{24, 7, 30}[w] }

func (a *boardApp) activityReadJob(now time.Time) (LaneJob, bool) {
	d := &a.activityData
	if a.tab != TabActivity || a.flow.open || a.snapshot() == nil || d.reading {
		return LaneJob{}, false
	}
	ids := a.snapshot().Roster.memberIDs()
	window := a.digestWindow
	if d.window != window || !slices.Equal(d.ids, ids) {
		*d = activityData{window: window, ids: ids, selected: -1, each: 1, cost: d.cost}
	}
	if now.Before(d.next) || len(ids) == 0 {
		return LaneJob{}, false
	}
	d.reading = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		rows, missing, ok := readActivitySeries(ids, window, core.APIWithin)
		return func(a *boardApp) {
			d := &a.activityData
			d.reading = false
			if a.snapshot() == nil || a.digestWindow != window || !slices.Equal(ids, a.snapshot().Roster.memberIDs()) {
				return
			}
			d.next = time.Now().Add(30 * time.Second)
			d.failed = !ok
			if ok {
				d.rows, d.unavailable = rows, missing
			}
		}
	}}, true
}

func readActivitySeries(ids []string, w DigestWindow, read func(string, any, time.Duration) (any, *SquadError)) (map[string][]historySlice, map[string]bool, bool) {
	deadline := time.Now().Add(4 * time.Second)
	rows := map[string][]historySlice{}
	missing := map[string]bool{}
	var cut *uint64
	duration, count := w.tokRange().Milliseconds(), w.bars()
	for batch := range slices.Chunk(ids, 32) {
		q := Obj("identityIds", stringsJSON(batch), "windowsMs", []any{Num(duration)}, "maxBuckets", Num(count))
		if cut != nil {
			q.Set("throughMs", Num(*cut))
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, nil, false
		}
		doc, err := read("consumption.history", q, remaining)
		if err != nil {
			return nil, nil, false
		}
		through, ok := U64(Path(doc, "throughMs"))
		asOf, valid := U64(Path(doc, "asOfMs"))
		got, listed := Arr(Path(doc, "identities"))
		if !ok || !valid || !listed || len(batch) != len(got) || through > asOf || cut != nil && *cut != through {
			return nil, nil, false
		}
		cut = &through
		for _, row := range got {
			id, known := Str(Path(row, "id"))
			found, ok := Bool(Path(row, "found"))
			if !known || !ok || !slices.Contains(batch, id) || missing[id] || rows[id] != nil {
				return nil, nil, false
			}
			if !found {
				missing[id] = true
				continue
			}
			windows, _ := Arr(Path(row, "windows"))
			if len(windows) != 1 {
				return nil, nil, false
			}
			series := windows[0]
			from, f := U64(Path(series, "fromMs"))
			to, t := U64(Path(series, "toMs"))
			step, b := U64(Path(series, "bucketMs"))
			length, l := U64(Path(series, "windowMs"))
			if !f || !t || !b || !l || length != duration || to != through/rollupResolution*rollupResolution || from != satSub64(to, duration) || step != duration/uint64(count) {
				return nil, nil, false
			}
			points, ok := readHistorySlices(series, from, to, step, count)
			if !ok || len(points) != count {
				return nil, nil, false
			}
			rows[id] = points
		}
	}
	return rows, missing, true
}

// A partial window proves a lower bound only when something was observed.
// An incomplete zero cannot establish that a member did no work.
func activityUsage(points []historySlice) (*uint64, bool) {
	var tokens uint64
	partial := len(points) == 0
	for _, p := range points {
		tokens += p.inputTokens + p.outputTokens
		partial = partial || !p.complete
	}
	if partial && tokens == 0 {
		return nil, true
	}
	return &tokens, partial
}

func (a *boardApp) activityRows(s *OpsWorkspaceSnapshot) []OpsTreeRow {
	vis := a.workspace.Visibility
	vis.RevealHidden = true
	allowed := vis.memberIDs(&s.Roster, s.Preferences)
	rooms := map[string]string{}
	for _, squad := range s.Roster.Squads {
		if !vis.shows(squad.RoomID, s.Preferences) {
			continue
		}
		for _, id := range squad.Members {
			if _, ok := rooms[id]; !ok {
				rooms[id] = squad.RoomID
			}
			if selected := a.workspace.Selected; selected != nil && selected.Identity == id && selected.Room == squad.RoomID {
				rooms[id] = selected.Room
			}
		}
	}
	var rows []OpsTreeRow
	for _, id := range sortedKeys(s.Roster.Members) {
		member := s.Roster.Members[id]
		if allowed != nil && !allowed[id] || !matchesQuery(member.Name, a.workspace.Query) {
			continue
		}
		var room *string
		if name, ok := rooms[id]; ok {
			room = &name
		}
		row := treeMemberRow(member, room, false, s.Roster.Observation, nil)
		row.Usage = nil
		if a.activityData.window == a.digestWindow {
			row.Usage, _ = activityUsage(a.activityData.rows[id])
		}
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b OpsTreeRow) int {
		if a.Usage != nil && b.Usage == nil {
			return -1
		}
		if b.Usage != nil && a.Usage == nil {
			return 1
		}
		return cmp.Or(cmp.Compare(valueOrZero(b.Usage), valueOrZero(a.Usage)), cmp.Compare(a.Title, b.Title))
	})
	all := OpsTreeRow{Title: "all", Target: OpsTarget{Kind: TargetDigestAll}, Count: ptr(len(rows)), Observation: s.Roster.Observation}
	return append([]OpsTreeRow{all}, rows...)
}
