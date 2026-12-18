package ops

// A roster revision owns the group order and status marks. Unread counts
// are sampled only as each mark reaches the visible strip.
type groupProjections struct {
	generation uint64
	groups     map[string]*groupProjection
}

type groupProjection struct {
	ids     []string
	strip   []stripMember
	over    int
	working bool
	usage   *groupUsage
}

func (a *boardApp) group(squad *OpsSquad) *groupProjection {
	cache := &a.groups
	if cache.generation != a.rosterGen || cache.groups == nil || a.rosterGen == 0 {
		*cache = groupProjections{generation: a.rosterGen, groups: map[string]*groupProjection{}}
	}
	room := ""
	if squad != nil {
		room = squad.RoomID
	}
	if p := cache.groups[room]; p != nil {
		return p
	}
	snapshot := a.snapshot()
	p := &groupProjection{}
	cache.groups[room] = p
	seen := map[string]bool{}
	add := func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		p.ids = append(p.ids, id)
		entry := stripMember{id: id}
		if member := snapshot.Roster.Members[id]; member != nil {
			state := member.State
			activity := MemberActivity{Activity: member.Activity, Waiting: member.Waiting}
			if squad != nil {
				if membership, ok := squad.MemberStates[id]; ok {
					state = membership.State
					activity.Waiting, activity.IdleOver = membership.Waiting, membership.IdleOver
				}
			}
			label := agentSummary(state, activity.Waiting, activity.label(a.activityStale(), a.nowMS))
			entry.state, entry.over = &label.state, label.idleOver
			if entry.over {
				p.over++
			}
			p.working = p.working || label.state == "working"
		}
		p.strip = append(p.strip, entry)
	}
	if squad == nil {
		for _, member := range snapshot.Roster.pool() {
			add(member.ID)
		}
	} else {
		if squad.Lead != nil {
			for _, id := range squad.Members {
				if id == *squad.Lead {
					add(id)
					break
				}
			}
		}
		for _, id := range squad.Members {
			add(id)
		}
	}
	return p
}

type groupReading struct {
	id, key string
	reading rateReading
	known   bool
}
type groupUsage struct {
	window         TokenWindow
	values         []groupReading
	total          uint64
	partial, known bool
}

func (p *groupUsage) current(a *boardApp) bool {
	if p == nil || p.window != a.liveWindow() {
		return false
	}
	for _, old := range p.values {
		if r, ok := a.memberUsageNow(old.id); ok != old.known || r.tokens != old.reading.tokens || r.partial != old.reading.partial {
			return false
		}
	}
	return true
}

func (a *boardApp) squadReadings(squad *OpsSquad) *groupUsage {
	g := a.group(squad)
	p := g.usage
	if !p.current(a) {
		p = &groupUsage{window: a.liveWindow(), partial: squad.Observation != ObservationComplete, values: make([]groupReading, 0, len(g.ids))}
		for _, id := range g.ids {
			r, ok := a.memberUsageNow(id)
			p.values = append(p.values, groupReading{id, a.memberCounterKey(id), r, ok})
			p.partial = p.partial || !ok || r.partial
			if ok {
				p.total += r.tokens
				p.known = true
			}
		}
		g.usage = p
	}
	if a.clock.marking() {
		a.markAt("", func() string {
			if !p.current(a) {
				return "changed"
			}
			return ""
		})
	}
	return p
}
