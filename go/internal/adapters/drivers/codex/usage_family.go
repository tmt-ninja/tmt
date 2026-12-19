//go:build darwin || linux

package codex

import (
	"context"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type familyContribution struct {
	counts core.UsageCounts
	rows   []core.UsageModel
	reason string
}

type familyRun struct {
	header       core.UsageFamilyHeader
	members      []core.UsageFamilyMember
	write        core.UsageFamilyWrite
	contribution familyContribution
	changed      map[string]bool
	reads        int
	rowsDropped  bool
}

func (run *familyRun) incomplete(reason string) {
	if run.contribution.reason == "" {
		run.contribution.reason = reason
	}
}

func (run *familyRun) addChildUsage(value core.ConsumptionReading) {
	if value.IncompleteReason != nil {
		run.incomplete(*value.IncompleteReason)
	}
	rows := value.DeltaByModel
	if run.rowsDropped || rows == nil {
		return
	}
	run.contribution.rows = familyMergeRows(run.contribution.rows, rows)
	if run.contribution.rows == nil {
		run.rowsDropped = true
	}
}

func (run *familyRun) fold(member core.UsageFamilyMember) bool {
	closed, ok := familyAddCounts(run.header.Closed, familyMemberContribution(member))
	if ok {
		run.header.Closed = closed
		run.write.Deletes = append(run.write.Deletes, member.File)
	}
	return ok
}

func (run *familyRun) follow(ctx context.Context, files familyScanFiles, now uint64, others map[string]bool) bool {
	departed := departedFamilyMembers(run.members, others)
	kept := run.members[:0]
	for _, member := range run.members {
		if departed[member.Child] {
			if !run.fold(member) {
				return false
			}
			continue
		}
		quiet := now-min(now, member.TouchedMs) > familyQuietMs
		cursor := member.State.Cursor
		if cursor == nil || !files.grew(member.File, *cursor) {
			if quiet {
				if !run.fold(member) {
					return false
				}
			} else {
				kept = append(kept, member)
			}
			continue
		}
		if ctx.Err() != nil || run.reads >= familyReadLimit {
			run.incomplete("family-budget")
			kept = append(kept, member)
			continue
		}
		run.reads++
		source, err := files.tail(ctx, member.File)
		var next *core.UsageCounterState
		if source != nil && err == nil {
			next = readUsageCounter(source, &member.State, counterOptions{child: true}, now)
		}
		if next != nil {
			if next.Value.Gap {
				if !run.fold(member) {
					return false
				}
				continue
			}
			run.addChildUsage(next.Value)
			member.State = familyKeepCounter(*next)
			member.TouchedMs = now
			run.changed[member.File] = true
		} else {
			offset, reason := files.growth(member.File, *cursor)
			switch {
			case reason != "":
				run.incomplete(reason)
			case offset > cursor.Offset:
				advanced := *cursor
				advanced.Offset = offset
				member.State.Cursor = &advanced
				// Growth without a counter may have crossed a turn boundary.
				member.State.Value.ModelID = nil
				member.TouchedMs = now
				run.changed[member.File] = true
			case quiet:
				if !run.fold(member) {
					return false
				}
				continue
			}
		}
		kept = append(kept, member)
	}
	run.members = kept
	return true
}

func (run *familyRun) create(ctx context.Context, files familyScanFiles, candidate familyClassification, now uint64) {
	run.reads++
	cursor, ok := files.baseline(candidate.path)
	if !ok {
		return
	}
	zero := core.UsageCounterState{
		Cursor: &cursor,
		Value:  core.ConsumptionReading{Epoch: usage.Epoch(), Sequence: 1, ObservedAtMs: now, Complete: true},
	}
	member := core.UsageFamilyMember{
		File: candidate.path, Child: candidate.session, Parent: candidate.parent,
		State: zero, TouchedMs: now,
	}
	if source, err := files.tail(ctx, candidate.path); err == nil && source != nil {
		if run.header.Warm {
			if state := readUsageCounter(source, nil, counterOptions{child: true}, now); state != nil {
				member.Base = familyCounts(state.Value.UsageTokens)
				member.State = familyKeepCounter(*state)
			}
		} else if state := readUsageCounter(source, &zero, counterOptions{child: true}, now); state != nil && !state.Value.Gap {
			run.addChildUsage(state.Value)
			member.State = familyKeepCounter(*state)
		}
	}
	run.changed[member.File] = true
	run.members = append(run.members, member)
}

func advanceCodexFamily(ctx context.Context, files familyScanFiles, main, session string,
	now uint64, snapshot core.UsageFamilySnapshot) (*familyContribution, *core.UsageFamilyWrite) {
	if _, id := usage.FamilyRolloutPath(main); id == "" || id != session {
		return nil, nil
	}
	run := familyRun{
		header:  core.UsageFamilyHeader{Session: session, Warm: true},
		changed: make(map[string]bool),
	}
	var before *core.UsageFamilyHeader
	if snapshot.Stored != nil && snapshot.Stored.Header.Session == session && !snapshot.Corrupt {
		run.header = snapshot.Stored.Header
		run.members = slices.Clone(snapshot.Stored.Members)
		before = &snapshot.Stored.Header
	}
	run.write.Reset = before == nil && (snapshot.Stored != nil || snapshot.Corrupt)
	others := make(map[string]bool, len(snapshot.OtherSessions))
	for _, other := range snapshot.OtherSessions {
		others[other] = true
	}
	if !run.follow(ctx, files, now, others) {
		return nil, nil
	}

	known := make(map[string]bool, len(run.header.Edge)+len(run.members))
	for _, path := range run.header.Edge {
		known[path] = true
	}
	for _, member := range run.members {
		known[member.File] = true
	}
	var floor string
	if run.header.Scan != nil {
		floor = *run.header.Scan
	}
	discovery, _ := scanFamily(ctx, files, main, session, floor, known, now, run.header.Warm, familyDayEntries)
	placed, full := placeFamilyClassifications(discovery.classified, session, run.members, others)
	if full {
		run.incomplete("family-members")
	}
	var handled []familyCandidate
	deferring := false
	for i, candidate := range discovery.classified {
		if placed[i] && (deferring || ctx.Err() != nil || run.reads >= familyReadLimit) {
			deferring = true
			discovery.unhandled = earliestFamilyTime(discovery.unhandled, candidate.timestamp)
			continue
		}
		handled = append(handled, candidate.familyCandidate)
		if placed[i] {
			run.create(ctx, files, candidate, now)
		}
	}
	advanceFamilyScan(&run.header, handled, discovery.listingCeiling, discovery.unhandled)
	if discovery.listingCeiling != "" || discovery.unhandled != "" || run.header.Warm {
		run.incomplete("family-scan")
	}
	run.contribution.counts = run.header.Closed
	for _, member := range run.members {
		counts, ok := familyAddCounts(run.contribution.counts, familyMemberContribution(member))
		if !ok {
			return nil, nil
		}
		run.contribution.counts = counts
		if run.changed[member.File] {
			run.write.Upserts = append(run.write.Upserts, member)
		}
	}
	if before == nil || !equalFamilyHeader(run.header, *before) {
		run.write.Header = &run.header
	}
	return &run.contribution, &run.write
}

func equalFamilyHeader(a, b core.UsageFamilyHeader) bool {
	if (a.Scan == nil) != (b.Scan == nil) || a.Scan != nil && *a.Scan != *b.Scan {
		return false
	}
	return a.Session == b.Session && a.Closed == b.Closed && a.Warm == b.Warm && slices.Equal(a.Edge, b.Edge)
}

// placeFamilyClassifications resolves lineage before spending any of the
// shared member read budget. Parent and child may appear in either order.
func placeFamilyClassifications(classified []familyClassification, main string,
	members []core.UsageFamilyMember, others map[string]bool) (accepted []bool, full bool) {
	parents := map[string]bool{main: true}
	for _, member := range members {
		parents[member.Child] = true
	}
	accepted = make([]bool, len(classified))
	remaining := familyMemberLimit - len(members)
	for {
		changed := false
		for i, candidate := range classified {
			if candidate.session == "" || accepted[i] || others[candidate.session] || !parents[candidate.parent] {
				continue
			}
			if remaining <= 0 {
				full = true
				continue
			}
			accepted[i] = true
			parents[candidate.session] = true
			remaining--
			changed = true
		}
		if !changed {
			return accepted, full
		}
	}
}

func advanceFamilyScan(header *core.UsageFamilyHeader, handled []familyCandidate, ceiling, unhandled string) {
	cut := unhandled
	if cut == "" {
		for _, candidate := range handled {
			cut = max(cut, candidate.timestamp)
		}
	}
	if cut != "" {
		cut = earliestFamilyTime(ceiling, cut)
		if header.Scan == nil || cut >= *header.Scan {
			var edge []string
			if header.Scan != nil && cut == *header.Scan {
				edge = slices.Clone(header.Edge)
			}
			for _, candidate := range handled {
				if candidate.timestamp == cut {
					edge = append(edge, candidate.path)
				}
			}
			slices.Sort(edge)
			edge = slices.Compact(edge)
			header.Scan = &cut
			header.Edge = edge[:min(familyEdgeLimit, len(edge))]
		}
	}
	if ceiling == "" && unhandled == "" {
		header.Warm = false
	}
}
