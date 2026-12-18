package digestcmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
)

type decisionKey struct {
	rule, outcome string
	oldest        uint64
}

func (p *tickObserver) record(ctx context.Context, row tickObservation, rule, outcome string) {
	if p.history == nil || row.heldCount == 0 || row.oldestHeldAt == nil {
		return
	}
	key := decisionKey{rule, outcome, *row.oldestHeldAt}
	prior, found := p.decided[row.id]
	if !found {
		stored, err := p.history.LastDecision(ctx, row.id)
		if err != nil {
			p.historyFailure(row.id, err)
			return
		}
		if stored != nil {
			if at := stored.OldestHeldAtMs(); at != nil {
				prior, found = decisionKey{rule: stored.Rule, oldest: *at}, true
				if stored.Outcome != nil {
					prior.outcome = *stored.Outcome
				}
			}
			// A turn-boundary delivery starts a new episode without
			// recording a decision. Only a duplicate needs this read.
			if found && prior == key {
				last, err := p.history.LastDelivery(ctx, row.id)
				if err != nil {
					p.historyFailure(row.id, err)
					return
				}
				found = last == nil || stored.AtMs >= last.SettledAtMs
			}
		}
	}
	p.decided[row.id] = key
	if found && prior == key {
		return
	}
	now := p.clock.now().wall
	age := subtract(now, key.oldest)
	value := digesthistory.Decision{
		AtMs: now, Identity: row.id, FlushCount: row.flushCount, Rule: rule, HeldCount: row.heldCount, OldestHeldAgeMs: &age,
	}
	if row.mode.kind == "batch" {
		value.IntervalMs = &row.mode.intervalMs
	}
	if outcome != "" {
		value.Outcome = &outcome
	}
	if err := p.history.RecordDecision(ctx, value); err != nil {
		p.historyFailure(row.id, err)
	}
}

func (p *tickObserver) historyFailure(id string, err error) {
	p.noteHistoryFailure(id, historyFailure(err))
}

func (p *tickObserver) noteHistoryFailure(id string, failure *operationError) {
	message := fmt.Sprintf("%s: %s (%s)", id, failure.Message, failure.Code)
	if !slices.Contains(p.errors, message) {
		p.errors = append(p.errors, message)
	}
}

func historyFailure(err error) *operationError {
	if errors.Is(err, digesthistory.ErrInvalid) {
		return &operationError{"DIGEST_HISTORY_INVALID", strings.TrimPrefix(err.Error(), digesthistory.ErrInvalid.Error()+": ")}
	}
	return &operationError{"DIGEST_HISTORY_IO", err.Error()}
}
