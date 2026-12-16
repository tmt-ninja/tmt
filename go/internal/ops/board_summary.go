package ops

import (
	"maps"
	"slices"
)

// The summary and the matrix share one visible roster and Digest snapshot.
// Meter changes refresh the matrix independently of the roster.
type overviewProjection struct {
	generation                   uint64
	scope                        []string
	hidden                       map[string]bool
	reveal, stale, held, matches bool
	status                       *digestStatus
	summary                      overviewSummary
	ids                          []string
	matrix                       matrixProjection
	exchanges                    *exchangeRanking
}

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
	p := &a.overview
	status, stale, held := a.labels.digest()
	if a.rosterGen != 0 && p.generation == a.rosterGen && p.status == status && p.stale == stale && p.held == held &&
		p.summary.window == a.digestWindow && p.matches == a.digestMatches() && p.summary.unit == snapshot.Preferences.SavingsUnit &&
		p.reveal == visibility.RevealHidden && slices.Equal(p.scope, visibility.Scope) && maps.Equal(p.hidden, snapshot.Preferences.Hidden) {
		return p.summary
	}
	*p = overviewProjection{generation: a.rosterGen, status: status, stale: stale, held: held, matches: a.digestMatches(), scope: slices.Clone(visibility.Scope), hidden: maps.Clone(snapshot.Preferences.Hidden), reveal: visibility.RevealHidden}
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
	summary.savings = a.digestSavings(ids)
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
	p.ids, p.summary = ids, summary
	return summary
}
