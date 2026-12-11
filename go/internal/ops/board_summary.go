package ops

// The Overview summary (overview/summary.rs): counts over the held roster
// and typed observations, restricted to the visible squads. Missing is not
// zero.

type overviewSummary struct {
	total                         int
	complete, digestAvailable     bool
	working, unknownActivity      int
	auto, timed, off, unknownMode int
	held                          uint64
	unknownHeld                   int
	savings                       savingsSummary
	window                        DigestWindow
	unit                          SavingsUnit
}

func (v OpsVisibility) unrestricted(roster *OpsRoster, preferences OpsPreferences) bool {
	if len(v.Scope) > 0 {
		return false
	}
	if v.RevealHidden {
		return true
	}
	for _, squad := range roster.Squads {
		if preferences.Hidden[squad.RoomID] {
			return false
		}
	}
	return true
}

// memberIDs are the visible identities, or nil when nothing is restricted.
func (v OpsVisibility) memberIDs(roster *OpsRoster, preferences OpsPreferences) map[string]bool {
	if v.unrestricted(roster, preferences) {
		return nil
	}
	visible := map[string]bool{}
	for _, squad := range roster.Squads {
		if !v.shows(squad.RoomID, preferences) {
			continue
		}
		for _, id := range squad.Members {
			if roster.Members[id] != nil {
				visible[id] = true
			}
		}
	}
	if len(v.Scope) == 0 {
		for _, member := range roster.pool() {
			visible[member.ID] = true
		}
	}
	return visible
}

func (a *boardApp) overviewSummary() overviewSummary {
	snapshot := a.snapshot()
	roster := &snapshot.Roster
	visibility := a.workspace.Visibility
	visible := visibility.memberIDs(roster, snapshot.Preferences)
	summary := overviewSummary{total: len(roster.Members), window: a.digestWindow, unit: snapshot.Preferences.SavingsUnit}
	if visible != nil {
		summary.total = len(visible)
	}
	summary.complete = roster.Observation == ObservationComplete && roster.MembershipComplete
	for _, squad := range roster.Squads {
		if visibility.shows(squad.RoomID, snapshot.Preferences) && squad.Observation != ObservationComplete {
			summary.complete = false
		}
	}
	status, stale, held := a.labels.digest()
	if stale {
		status = nil
	}
	summary.digestAvailable = held && !stale
	var ids []string
	for _, id := range sortedKeys(roster.Members) {
		if visible == nil || visible[id] {
			ids = append(ids, id)
		}
	}
	all, allStale, allHeld := a.labels.digest()
	summary.savings = summarizeSavings(all, allStale, allHeld, ids, summary.window)
	activityStale := a.activityStale()
	for _, id := range ids {
		member := roster.Members[id]
		switch {
		case activityStale || member.Activity.Phase == PhaseUnknown:
			summary.unknownActivity++
		case member.Activity.Phase == PhaseWorking:
			summary.working++
		}
		digest, ok := digestMember{}, false
		if status != nil {
			digest, ok = status.members[id]
		}
		if !ok {
			summary.unknownMode++
			summary.unknownHeld++
			continue
		}
		switch digest.mode {
		case digestAuto:
			summary.auto++
		case digestInterval:
			summary.timed++
		default:
			summary.off++
		}
		if digest.heldCount != nil {
			summary.held += *digest.heldCount
		} else {
			summary.unknownHeld++
		}
	}
	return summary
}
