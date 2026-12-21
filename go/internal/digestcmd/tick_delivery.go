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
	for _, id := range ids {
		if !p.alive(ctx) {
			break
		}
		if _, synced := p.syncModes[id]; !synced && !p.failed[id] {
			p.collectHistory(ctx, id)
		}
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
					p.flush(ctx, row, "off", false)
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
	rule := "off"
	switch mode.kind {
	case "batch":
		now := p.clock.now().wall
		rule = row.rule(now)
		if rule == "not_due" {
			p.record(ctx, row, rule, "")
			return nil
		}
		if rule == "" || !p.alive(ctx) {
			return nil
		}
		// A low deadline is already eligible in storage. Advancing the
		// ordinary watermark here would release younger messages early.
		if when, known := row.batchDeadline(now); known && when <= now {
			if _, failure := p.api(ctx, "digest.checklist.dueNow", map[string]string{"identityId": id}); failure != nil {
				return failure
			}
		}
	case "auto", "urgent":
		p.offer(ctx, row)
		return nil
	case "hold":
		return nil
	}
	p.flush(ctx, row, rule, false)
	return nil
}

func (p *tickObserver) notDue(ctx context.Context, row tickObservation) {
	p.record(ctx, row, "not_due", "")
}
