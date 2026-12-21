package ops

import (
	"cmp"
	"slices"
	"time"
)

type activityRowsProjection struct {
	generation uint64
	query      string
	scope      []string
	selected   OpsTarget
	impact     bool
	window     DigestWindow
	rows       []OpsTreeRow
	ids        []string
	total      *uint64
	partial    bool
	spark      string
	sparkWidth int
	visible    []int
	failed     bool
	bars       *activityBarProjection
}
type activityData struct {
	projection      activityRowsProjection
	spend           spendProjection
	ids             []string
	retained        *boardRate
	span            TokenWindow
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
	if a.snapshot() == nil || d.reading || a.liveWindow() <= liveHourMS {
		return LaneJob{}, false
	}
	ids := a.snapshot().Roster.memberIDs()
	window, span := a.digestWindow, a.liveWindow()
	if d.span != span || d.window != window || !slices.Equal(d.ids, ids) {
		*d = activityData{span: span, window: window, ids: ids, selected: -1, each: 1, cost: d.cost}
	}
	if now.Before(d.next) || len(ids) == 0 {
		return LaneJob{}, false
	}
	d.reading = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		rows, missing, ok := readActivitySeries(ids, span, core.APIWithin)
		return func(a *boardApp) {
			d := &a.activityData
			d.reading = false
			if a.snapshot() == nil || a.liveWindow() != span || a.digestWindow != window || !slices.Equal(ids, a.snapshot().Roster.memberIDs()) {
				return
			}
			d.next = time.Now().Add(30 * time.Second)
			d.failed = !ok
			if ok {
				d.unavailable = missing
				a.holdActivitySeries(rows, nowMS())
				a.chart.observed = nil
			}
		}
	}}, true
}

func (a *boardApp) holdActivitySeries(rows map[string][]historySlice, now uint64) {
	span := a.liveWindow()
	seeds := map[string]*rollupSeed{}
	for id, points := range rows {
		seeds[id] = &rollupSeed{request: rollupRequest{uint64(span) / uint64(len(points)), uint64(span)}, through: points[len(points)-1].toMS, buckets: points}
	}
	a.holdRollups(seeds, now)
}

func readActivitySeries(ids []string, w TokenWindow, read func(string, any, time.Duration) (any, *SquadError)) (map[string][]historySlice, map[string]bool, bool) {
	deadline := time.Now().Add(4 * time.Second)
	rows := map[string][]historySlice{}
	missing := map[string]bool{}
	var cut *uint64
	duration := uint64(w)
	// Finest common divisor for Usage, twelve cells and aligned Digest bars.
	stepMS := uint64(rollupResolution)
	for duration/stepMS > rollupMaxBars {
		stepMS += rollupResolution
	}
	count := int(duration / stepMS)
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
	p := &a.activityData.projection
	var selected OpsTarget
	if a.workspace.Selected != nil {
		selected = *a.workspace.Selected
	}
	impact := a.orch.section == sectionChart && !a.showImpact()
	if a.rosterGen != 0 && p.impact == impact && p.generation == a.rosterGen && p.query == a.workspace.Query && p.window == a.digestWindow && p.failed == a.activityData.failed && p.selected == selected && slices.Equal(p.scope, vis.Scope) {
		return p.rows
	}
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
	partial := false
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
			var incomplete bool
			row.Usage, incomplete = activityUsage(a.activityData.rows[id])
			partial = partial || incomplete
		}
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b OpsTreeRow) int {
		if !impact {
			return cmp.Compare(a.Title, b.Title)
		}
		if a.Usage != nil && b.Usage == nil {
			return -1
		}
		if b.Usage != nil && a.Usage == nil {
			return 1
		}
		return cmp.Or(cmp.Compare(valueOrZero(b.Usage), valueOrZero(a.Usage)), cmp.Compare(a.Title, b.Title))
	})
	all := OpsTreeRow{Title: "all", Target: OpsTarget{Kind: TargetDigestAll}, Count: ptr(len(rows)), Observation: s.Roster.Observation}
	*p = activityRowsProjection{impact: impact, generation: a.rosterGen, query: a.workspace.Query, window: a.digestWindow, selected: selected, scope: slices.Clone(vis.Scope), rows: append([]OpsTreeRow{all}, rows...)}
	p.partial, p.failed = partial, a.activityData.failed
	for _, row := range rows {
		p.ids = append(p.ids, row.Target.Identity)
		if row.Usage != nil {
			addBucket(&p.total, *row.Usage)
		}
	}
	return p.rows
}

func (a *boardApp) activityBars() int {
	if a.digestMatches() {
		return a.digestWindow.bars()
	}
	return 12
}

func (a *boardApp) holdRollups(seeds map[string]*rollupSeed, now uint64) {
	d := &a.activityData
	d.spend = spendProjection{}
	d.span = a.liveWindow()
	d.projection = activityRowsProjection{}
	d.rows = map[string][]historySlice{}
	d.retained = newBoardRate(liveHourMS)
	input := rateInput{resumes: map[string]any{}}
	for id, seed := range seeds {
		if seed == nil || seed.request.rangeMS != uint64(d.span) || seed.through > now {
			continue
		}
		input.resumes[id] = nil
		d.rows[id] = groupActivity(seed.buckets, a.activityBars())
	}
	d.retained.seedRetained(input, seeds, now)
}

func groupActivity(points []historySlice, n int) []historySlice {
	bins := make([]historySlice, n)
	for i, p := range points {
		b := &bins[i*n/len(points)]
		if b.toMS == 0 {
			b.fromMS = p.fromMS
			b.complete = true
		}
		b.toMS = p.toMS
		b.inputTokens += p.inputTokens
		b.outputTokens += p.outputTokens
		b.coveredMS += p.coveredMS
		b.complete = b.complete && p.complete && !p.gap && !p.discontinuous
	}
	return bins
}

// Reproject on a meter sample or range selection, never on animation ticks.
func (a *boardApp) projectActivityRing() {
	if a.liveWindow() > liveHourMS || a.history.meter == nil || a.snapshot() == nil {
		return
	}
	u := a.liveUsageAt(a.nowMS)
	d := &a.activityData
	d.window, d.span = a.digestWindow, a.liveWindow()
	d.projection = activityRowsProjection{}
	d.rows = make(map[string][]historySlice, len(u.rows))
	for id, trend := range u.trends {
		points := make([]historySlice, len(trend))
		for i, v := range trend {
			if v != nil {
				points[i] = historySlice{inputTokens: *v, complete: !u.rows[id].partial}
			}
		}
		d.rows[id] = points
	}
}

func (a *boardApp) retainedMember(id string) *rateMember {
	d := &a.activityData
	if d.retained == nil || d.span != a.liveWindow() {
		return nil
	}
	m := d.retained.members[id]
	if m == nil || m.retained == nil {
		return nil
	}
	return m
}

func (a *boardApp) retainedTrend(id string, n int) []*float64 {
	m := a.retainedMember(id)
	values := make([]*float64, n)
	if m != nil {
		for i, b := range m.retained.buckets {
			if !b.evidence && b.tokens == 0 {
				continue
			}
			j := i * n / len(m.retained.buckets)
			if values[j] == nil {
				values[j] = ptr(0.0)
			}
			*values[j] += float64(b.tokens)
		}
	}
	return values
}
