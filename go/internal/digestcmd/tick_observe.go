package digestcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const holdFloorMs = 120_000
const reofferMs = 15_000

type offeredBacklog struct {
	count, oldest, elapsed uint64
	hasOldest, lowDue      bool
}

type tickObserver struct {
	core      coreClient
	token     string
	path      string
	clock     minuteClock
	minute    tickMinute
	syncModes map[string]receivingMode
	revision  *uint64
	receiving *bool
	wake      bool
	cursor    *uint64
	cursorOK  *bool
	rosterIDs []string
	offers    map[string]offeredBacklog
	failed    map[string]bool
	history   *digesthistory.Store
	decided   map[string]decisionKey
	errors    []string
}

type tickDocument map[string]json.RawMessage

func invalidObservation() *operationError {
	return &operationError{"CORE_RESPONSE_INVALID", "Core returned an incomplete or mismatched digest observation"}
}

func (p *tickObserver) api(ctx context.Context, operation string, input any) (tickDocument, *operationError) {
	data, failure := p.core.api(ctx, operation, input)
	if failure != nil {
		return nil, failure
	}
	var document tickDocument
	if json.Unmarshal(data, &document) != nil || document == nil {
		return nil, invalidObservation()
	}
	return document, nil
}

func (doc tickDocument) number(name string) (uint64, bool) {
	var value *uint64
	if json.Unmarshal(doc[name], &value) != nil || value == nil || *value > settings.MaxMillis {
		return 0, false
	}
	return *value, true
}

func (doc tickDocument) text(name string) string {
	var value string
	_ = json.Unmarshal(doc[name], &value)
	return value
}

func orderedDigestRows(doc tickDocument, name string, ids []string) ([]tickDocument, *operationError) {
	var rows []tickDocument
	if json.Unmarshal(doc[name], &rows) != nil || rows == nil || len(rows) != len(ids) {
		return nil, invalidObservation()
	}
	for i, row := range rows {
		if row.text("identityId") != ids[i] {
			return nil, invalidObservation()
		}
	}
	return rows, nil
}

func (p *tickObserver) alive(ctx context.Context) bool {
	return ctx.Err() == nil && p.minute.active(p.clock.now())
}

func (p *tickObserver) roster(ctx context.Context) ([]string, *operationError) {
	var cursor *uint64
	if p.core.session.ndjson && (p.cursorOK == nil || *p.cursorOK) {
		value, failure := p.api(ctx, "changes.cursor", struct{}{})
		switch {
		case failure == nil:
			n, ok := value.number("cursor")
			p.cursorOK = &ok
			if ok {
				cursor = &n
			}
		case failure.Code == "API_INPUT_INVALID":
			no := false
			p.cursorOK = &no
		}
	}
	if cursor != nil && p.cursor != nil && *cursor == *p.cursor {
		return p.rosterIDs, nil
	}
	data, failure := p.core.capture(ctx, []string{"identity", "ls", "--json"}, nil)
	if failure != nil {
		return nil, failure
	}
	var roster struct {
		Identities []struct {
			ID string `json:"id"`
		} `json:"identities"`
	}
	if json.Unmarshal(data, &roster) != nil || roster.Identities == nil {
		return nil, invalidObservation()
	}
	ids := make([]string, 0, len(roster.Identities))
	for _, member := range roster.Identities {
		if !core.ValidUUID(member.ID) {
			return nil, invalidObservation()
		}
		ids = append(ids, member.ID)
	}
	slices.Sort(ids)
	if len(slices.Compact(slices.Clone(ids))) != len(ids) {
		return nil, invalidObservation()
	}
	p.cursor, p.rosterIDs = cursor, ids
	return ids, nil
}

type receivingWire struct {
	Mode       string `json:"mode"`
	IntervalMs uint64 `json:"intervalMs,omitempty"`
}

func configuredReceiving(mode string) receivingWire {
	switch mode {
	case "off":
		return receivingWire{Mode: "direct"}
	case "auto":
		return receivingWire{Mode: "auto"}
	default:
		ms, _ := settings.DurationMillis(mode)
		return receivingWire{Mode: "batch", IntervalMs: ms}
	}
}

func (p *tickObserver) publishReceiving(ctx context.Context, config settings.TickSettings, ids []string) (map[string]receivingMode, *operationError) {
	if !p.alive(ctx) {
		return nil, nil
	}
	if p.receiving == nil {
		caps, failure := p.api(ctx, "capabilities", struct{}{})
		if failure != nil {
			return nil, failure
		}
		var operations []string
		if json.Unmarshal(caps["operations"], &operations) != nil || operations == nil {
			return nil, invalidObservation()
		}
		supported := slices.Contains(operations, "digest.receiving.sync")
		p.receiving = &supported
		p.wake = slices.Contains(operations, "digest.wake.step")
	}
	if !*p.receiving {
		modes := make(map[string]receivingMode, len(ids))
		for _, id := range ids {
			wire := configuredReceiving(config.Effective(id))
			modes[id] = receivingMode{kind: wire.Mode, intervalMs: wire.IntervalMs}
		}
		return modes, nil
	}
	if !p.alive(ctx) {
		return nil, nil
	}
	if p.revision == nil {
		doc, failure := p.api(ctx, "orchestration.read", map[string]string{"view": "overview"})
		if failure != nil {
			return nil, failure
		}
		revision, ok := doc.number("receivingRevision")
		if !ok {
			return nil, invalidObservation()
		}
		p.revision = &revision
	}
	type member struct {
		Identity  string        `json:"identityId"`
		Receiving receivingWire `json:"receiving"`
	}
	rows, failure := config.ConfiguredMembers()
	if failure != nil {
		return nil, &operationError{failure.Code, failure.Message}
	}
	members := make([]member, 0, len(rows))
	for _, row := range rows {
		members = append(members, member{row.Identity, configuredReceiving(row.Mode)})
	}
	if !p.alive(ctx) {
		return nil, nil
	}
	doc, apiFailure := p.api(ctx, "digest.receiving.sync", struct {
		Revision uint64        `json:"expectedRevision"`
		Enabled  bool          `json:"enabled"`
		Default  receivingWire `json:"defaultReceiving"`
		Members  []member      `json:"members"`
	}{*p.revision, config.Enabled, configuredReceiving(config.Default), members})
	if apiFailure != nil {
		p.revision = nil
		return nil, apiFailure
	}
	revision, ok := doc.number("revision")
	if !ok {
		return nil, invalidObservation()
	}
	p.revision = &revision
	var projection struct {
		Members []struct {
			ID        string `json:"identityId"`
			Effective struct {
				Receiving struct {
					Available bool          `json:"available"`
					Value     receivingWire `json:"value"`
				} `json:"receiving"`
			} `json:"effective"`
		} `json:"members"`
	}
	if json.Unmarshal(doc["projection"], &projection) != nil || projection.Members == nil {
		return nil, invalidObservation()
	}
	modes := make(map[string]receivingMode, len(projection.Members))
	for _, member := range projection.Members {
		id, receiving := member.ID, member.Effective.Receiving
		if _, duplicate := modes[id]; duplicate || !core.ValidUUID(id) || !receiving.Available {
			return nil, invalidObservation()
		}
		mode := receiving.Value
		switch mode.Mode {
		case "direct", "auto", "urgent", "hold":
			modes[id] = receivingMode{kind: mode.Mode}
		case "batch":
			if mode.IntervalMs == 0 || mode.IntervalMs > settings.MaxMillis {
				return nil, invalidObservation()
			}
			modes[id] = receivingMode{kind: mode.Mode, intervalMs: mode.IntervalMs}
		default:
			return nil, invalidObservation()
		}
	}
	return modes, nil
}

func (p *tickObserver) synchronize(ctx context.Context, id string, config settings.TickSettings, policy tickDocument, mode receivingMode) *operationError {
	revision, ok := policy.number("revision")
	var active *bool
	if !ok || json.Unmarshal(policy["active"], &active) != nil || active == nil {
		return invalidObservation()
	}
	recorded := config.RecordedSetter(id)
	if recorded == id {
		recorded = ""
	}
	var horizon uint64
	var maxHold *uint64
	switch mode.kind {
	case "batch":
		horizon = max(holdFloorMs, mode.intervalMs)
		maxHold = &mode.intervalMs
	case "auto":
		horizon = holdFloorMs
		wait := config.AutoCaps(id).WaitMs
		maxHold = &wait
	case "urgent", "hold":
		horizon = holdFloorMs
	}
	owner, setter := policy.text("ownerIdentityId"), policy.text("setterIdentityId")
	adopts := revision > 0 && recorded != "" && (owner == id || setter == id)
	oldHold, hasHold := policy.number("maxHoldMs")
	holdChanged := hasHold != (maxHold != nil) || (maxHold != nil && oldHold != *maxHold)
	op := ""
	if horizon != 0 && (p.syncModes[id] != mode || !*active || adopts || holdChanged) {
		op = "digest.policy.set"
	} else if horizon == 0 && *active {
		op = "digest.policy.clear"
	}
	if op != "" {
		if !p.alive(ctx) {
			return nil
		}
		if revision == 0 {
			owner, setter = id, id
			if recorded != "" {
				owner, setter = recorded, recorded
			}
		} else {
			if !core.ValidUUID(owner) || !core.ValidUUID(setter) {
				return invalidObservation()
			}
			if recorded != "" {
				if owner == id {
					owner = recorded
				}
				if setter == id {
					setter = recorded
				}
			}
		}
		input := map[string]any{"identityId": id, "expectedRevision": revision, "ownerIdentityId": owner, "setterIdentityId": setter}
		if horizon != 0 {
			input["untilMs"] = min(settings.MaxMillis, p.clock.now().wall+horizon)
			input["maxHoldMs"] = maxHold
		}
		if _, failure := p.api(ctx, op, input); failure != nil {
			return failure
		}
	}
	p.syncModes[id] = mode
	return nil
}

func digestObservation(id string, config settings.TickSettings, stats tickDocument, mode receivingMode) (tickObservation, *operationError) {
	observed, observedOK := stats.number("observedAtMs")
	held, heldOK := stats.number("heldCount")
	age, ageOK := stats.number("oldestHeldAgeMs")
	if !observedOK || !heldOK || (!ageOK && string(stats["oldestHeldAgeMs"]) != "null") {
		return tickObservation{}, invalidObservation()
	}
	var oldest *uint64
	if ageOK {
		at := subtract(observed, age)
		oldest = &at
	}
	caps := config.AutoCaps(id)
	row := tickObservation{id: id, mode: mode, heldCount: held, oldestHeldAt: oldest,
		flushCount: uint64(config.FlushCount), autoMaxCount: caps.Count, autoMaxWaitMs: caps.WaitMs}
	if _, present := stats["lowCount"]; present {
		count, validCount := stats.number("lowCount")
		deadline, validDeadline := stats.number("lowDeadlineMs")
		at, validAt := stats.number("oldestNonLowAtMs")
		if !validCount || count == 0 || count > held || !validDeadline || (!validAt && string(stats["oldestNonLowAtMs"]) != "null") {
			return tickObservation{}, invalidObservation()
		}
		row.lowCount, row.lowDeadline = count, deadline
		if validAt {
			row.oldestNonLowAt = &at
		}
	}
	return row, nil
}

func (p *tickObserver) fail(id string, failure *operationError) {
	p.failed[id] = true
	p.errors = append(p.errors, fmt.Sprintf("%s: %s (%s)", id, failure.Message, failure.Code))
}

func (p *tickObserver) flush(ctx context.Context, row tickObservation, rule string, whenBusy bool) {
	if p.failed[row.id] || !p.alive(ctx) {
		return
	}
	input := map[string]any{"identityId": row.id}
	if whenBusy {
		input["whenBusy"] = true
	}
	doc, failure := p.api(ctx, "digest.checklist.flush", input)
	if failure == nil {
		if doc.text("identityId") != row.id {
			failure = invalidObservation()
		} else {
			switch doc.text("state") {
			case "nothing_due":
				failure = p.checkNothingDue(ctx, row.id)
				if failure == nil {
					p.record(ctx, row, rule, "nothing_due")
				}
			case "delivered", "not_idle", "unavailable":
				p.record(ctx, row, rule, doc.text("state"))
			case "uncertain":
				if doc.text("reason") == "stale_idle_claim" {
					p.record(ctx, row, rule, digesthistory.StaleIdleOutcome)
					p.fail(row.id, &operationError{"DIGEST_DELIVERY_UNCERTAIN", "Core closed a stalled idle claim as uncertain; inspect the retained input before any retry"})
				} else {
					failure = &operationError{"DIGEST_DELIVERY_UNCERTAIN", "Core retained an uncertain checklist; inspect it before any retry"}
				}
			default:
				failure = invalidObservation()
			}
		}
	}
	if failure != nil {
		p.refuse(ctx, row, rule, failure)
	}
	p.collectHistory(ctx, row.id)
}

// Held includes sealed work and restricted arrivals. Only a fresh positive
// due count contradicts nothing_due. Never retry a transport on this signal.
func (p *tickObserver) checkNothingDue(ctx context.Context, id string) *operationError {
	if !p.alive(ctx) {
		return nil
	}
	ids := []string{id}
	doc, failure := p.api(ctx, "digest.stats.show", map[string][]string{"identities": ids})
	if failure != nil {
		return failure
	}
	rows, failure := orderedDigestRows(doc, "stats", ids)
	if failure != nil {
		return failure
	}
	due, ok := rows[0].number("dueCount")
	if !ok {
		return invalidObservation()
	}
	if due > 0 {
		return &operationError{"DIGEST_DUE_PENDING", "Core still reports eligible items after an empty flush"}
	}
	return nil
}

func (p *tickObserver) refuse(ctx context.Context, row tickObservation, rule string, failure *operationError) {
	outcome := "error"
	if failure.Code == "DIGEST_DELIVERY_UNCERTAIN" {
		outcome = "uncertain"
	}
	p.record(ctx, row, rule, outcome)
	p.fail(row.id, failure)
}

func (p *tickObserver) offer(ctx context.Context, row tickObservation) {
	now := p.clock.now()
	rule := row.rule(now.wall)
	if rule == "" {
		delete(p.offers, row.id)
		return
	}
	if p.failed[row.id] || !p.alive(ctx) {
		return
	}
	offer := offeredBacklog{count: row.heldCount, elapsed: now.elapsed, lowDue: row.lowCount > 0 && row.lowDeadline <= now.wall}
	if row.oldestHeldAt != nil {
		offer.oldest, offer.hasOldest = *row.oldestHeldAt, true
	}
	if prior, found := p.offers[row.id]; found && prior.count == offer.count && prior.oldest == offer.oldest &&
		prior.hasOldest == offer.hasOldest && prior.lowDue == offer.lowDue && subtract(now.elapsed, prior.elapsed) < reofferMs {
		return
	}
	p.offers[row.id] = offer
	if _, failure := p.api(ctx, "digest.checklist.dueNow", map[string]string{"identityId": row.id}); failure != nil {
		p.refuse(ctx, row, rule, failure)
		return
	}
	p.flush(ctx, row, rule, rule == "auto_cap")
}

func (p *tickObserver) readSettings() (settings.TickSettings, *operationError) {
	config, failure := settings.LoadForTick(p.path)
	if failure != nil {
		return settings.TickSettings{}, &operationError{failure.Code, failure.Message}
	}
	return config, nil
}

func (p *tickObserver) finish() *operationError {
	if len(p.errors) == 0 {
		return nil
	}
	return &operationError{"DIGEST_TICK_PARTIAL", strings.Join(p.errors, "; ")}
}
