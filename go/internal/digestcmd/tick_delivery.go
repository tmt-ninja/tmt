package digestcmd

import (
	"context"
	"os"
	"slices"
)

func (p *tickObserver) observe(ctx context.Context) ([]tickObservation, *operationError) {
	if failure := p.core.verifyClock(ctx, p.token, os.Getppid()); failure != nil {
		return nil, failure
	}
	if !p.alive(ctx) {
		return nil, nil
	}
	config, failure := p.readSettings()
	if failure != nil {
		return nil, failure
	}
	if !p.alive(ctx) {
		return nil, nil
	}
	ids, failure := p.roster(ctx)
	if failure != nil {
		return nil, failure
	}
	modes, failure := p.publishReceiving(ctx, config, ids)
	if modes == nil || failure != nil {
		return nil, failure
	}
	var observations []tickObservation
	for batch := range slices.Chunk(ids, 256) {
		if !p.alive(ctx) {
			return observations, nil
		}
		selectIDs := map[string][]string{"identities": batch}
		doc, failure := p.api(ctx, "digest.policy.show", selectIDs)
		if failure != nil {
			return nil, failure
		}
		policies, failure := orderedDigestRows(doc, "policies", batch)
		if failure != nil {
			return nil, failure
		}
		for i, id := range batch {
			if p.failed[id] {
				continue
			}
			mode, ok := modes[id]
			if !ok {
				p.fail(id, invalidObservation())
				continue
			}
			if failure := p.synchronize(ctx, id, config, policies[i], mode); failure != nil {
				p.fail(id, failure)
			}
		}
		if !p.alive(ctx) {
			return observations, nil
		}
		doc, failure = p.api(ctx, "digest.stats.show", selectIDs)
		if failure != nil {
			return nil, failure
		}
		stats, failure := orderedDigestRows(doc, "stats", batch)
		if failure != nil {
			return nil, failure
		}
		for i, id := range batch {
			if p.failed[id] {
				continue
			}
			row, failure := digestObservation(id, config, stats[i], modes[id])
			if failure != nil {
				return nil, failure
			}
			switch row.mode.kind {
			case "auto", "urgent":
				p.offer(ctx, row)
			case "direct":
				if row.heldCount != 0 {
					p.flush(ctx, row, false)
				}
			}
			observations = append(observations, row)
		}
	}
	if p.wake && p.alive(ctx) {
		budget := min(observationMillis, subtract(p.minute.elapsedEnd, p.clock.now().elapsed))
		if budget > 0 {
			doc, failure := p.api(ctx, "digest.wake.step", map[string]uint64{"budgetMs": budget, "limit": 256})
			if failure != nil {
				return nil, failure
			}
			switch doc.text("state") {
			case "delivered", "nothing_due", "unavailable":
			case "uncertain":
				return nil, &operationError{"DIGEST_DELIVERY_UNCERTAIN", "Core retained an uncertain summary; inspect it before any retry"}
			default:
				return nil, invalidObservation()
			}
		}
	}
	return observations, nil
}

func (p *tickObserver) deliverIfCurrent(ctx context.Context, id string) *operationError {
	if p.failed[id] || !p.alive(ctx) {
		return nil
	}
	if failure := p.core.verifyClock(ctx, p.token, os.Getppid()); failure != nil {
		return failure
	}
	config, failure := p.readSettings()
	if failure != nil {
		return failure
	}
	ids := []string{id}
	modes, failure := p.publishReceiving(ctx, config, ids)
	if modes == nil || failure != nil {
		return failure
	}
	mode, ok := modes[id]
	if !ok {
		return invalidObservation()
	}
	if !p.alive(ctx) {
		return nil
	}
	selectIDs := map[string][]string{"identities": ids}
	doc, failure := p.api(ctx, "digest.policy.show", selectIDs)
	if failure != nil {
		return failure
	}
	policies, failure := orderedDigestRows(doc, "policies", ids)
	if failure != nil {
		return failure
	}
	if failure := p.synchronize(ctx, id, config, policies[0], mode); failure != nil {
		return failure
	}
	if !p.alive(ctx) {
		return nil
	}
	doc, failure = p.api(ctx, "digest.stats.show", selectIDs)
	if failure != nil {
		return failure
	}
	stats, failure := orderedDigestRows(doc, "stats", ids)
	if failure != nil {
		return failure
	}
	row, failure := digestObservation(id, config, stats[0], mode)
	if failure != nil {
		return failure
	}
	switch mode.kind {
	case "batch":
		rule := row.rule(p.clock.now().wall)
		if rule == "" || rule == "not_due" || !p.alive(ctx) {
			return nil
		}
		if _, failure := p.api(ctx, "digest.checklist.dueNow", map[string]string{"identityId": id}); failure != nil {
			return failure
		}
	case "auto", "urgent":
		p.offer(ctx, row)
		return nil
	case "hold":
		return nil
	}
	p.flush(ctx, row, false)
	return nil
}

// History observes postponements separately from delivery. This port starts
// with the scheduling path; the retained decision store is wired in its slice.
func (p *tickObserver) notDue(tickObservation) {}
