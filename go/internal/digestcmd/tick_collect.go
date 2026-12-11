package digestcmd

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
)

func (p *tickObserver) collectHistory(ctx context.Context, id string) {
	if p.history == nil {
		return
	}
	if failure := p.collectSettlements(ctx, id); failure != nil {
		p.noteHistoryFailure(id, failure)
	}
	if failure := p.collectUsage(ctx, id); failure != nil {
		p.noteHistoryFailure(id, failure)
	}
}

func (p *tickObserver) collectUsage(ctx context.Context, id string) *operationError {
	if ctx.Err() != nil || p.clock.now().elapsed >= p.minute.elapsedEnd {
		return nil
	}
	cursor, err := p.history.Cursor(ctx, id)
	if err != nil {
		return historyFailure(err)
	}
	if cursor == nil {
		return nil
	}
	input := struct {
		Identities []string `json:"identityIds"`
		Windows    []uint64 `json:"windowsMs"`
		MaxBuckets int      `json:"maxBuckets"`
	}{[]string{id}, []uint64{600_000}, 120}
	data, failure := p.core.api(ctx, "consumption.history", input)
	if failure != nil {
		return failure
	}
	if err := p.history.CaptureUsage(ctx, id, data); err != nil {
		return historyFailure(err)
	}
	return nil
}

func (p *tickObserver) collectSettlements(ctx context.Context, id string) *operationError {
	within := func() bool { return ctx.Err() == nil && p.clock.now().elapsed < p.minute.elapsedEnd }
	if !within() {
		return nil
	}
	read := func(input map[string]any) (digesthistory.Page, *operationError) {
		data, failure := p.core.api(ctx, "digest.checklist.history", input)
		if failure != nil {
			return digesthistory.Page{}, failure
		}
		page, err := digesthistory.ParsePage(data, id)
		if err != nil {
			return digesthistory.Page{}, historyFailure(err)
		}
		return page, nil
	}
	cursor, err := p.history.Cursor(ctx, id)
	if err != nil {
		return historyFailure(err)
	}
	if cursor == nil {
		page, failure := read(map[string]any{"identityId": id, "limit": 1})
		if failure != nil {
			return failure
		}
		if err := p.history.Baseline(ctx, id, page.ObservedAtMs, page.Through, page.Delivered); err != nil {
			return historyFailure(err)
		}
		return nil
	}
	after := *cursor
	for range 4 {
		if !within() {
			return nil
		}
		page, failure := read(map[string]any{"identityId": id, "after": after, "limit": 32})
		if failure != nil {
			return failure
		}
		if page.Through < after {
			return invalidHistory("History watermark moved backwards")
		}
		for _, event := range page.Checklists {
			if event.SettlementSequence <= after {
				return invalidHistory("History cursor did not advance")
			}
			for range 32 {
				if event.NextItemAfter == nil {
					break
				}
				if !within() {
					return nil
				}
				checklistAfter := *event.NextItemAfter
				if len(event.Items) == 0 || event.Items[len(event.Items)-1].Sequence != checklistAfter {
					return invalidHistory("Invalid member continuation")
				}
				continuation, failure := read(map[string]any{
					"identityId": id, "checklistId": event.ChecklistID, "after": checklistAfter, "limit": 128,
				})
				if failure != nil {
					return failure
				}
				if len(continuation.Checklists) != 1 {
					return invalidHistory("Checklist disappeared during collection")
				}
				next := continuation.Checklists[0]
				if next.ChecklistID != event.ChecklistID || next.SettlementSequence != event.SettlementSequence ||
					!sameOptionalNumber(next.SealedCount, event.SealedCount) || next.Outcome != event.Outcome ||
					!sameOptionalNumber(next.SettledAtMs, event.SettledAtMs) ||
					(len(next.Items) != 0 && next.Items[0].Sequence <= checklistAfter) {
					return invalidHistory("Checklist changed during continuation")
				}
				event.MembershipComplete = event.MembershipComplete && next.MembershipComplete && event.RetainedCount == next.RetainedCount
				event.RetainedCount = max(event.RetainedCount, next.RetainedCount)
				event.NextItemAfter = next.NextItemAfter
				event.Items = append(event.Items, next.Items...)
			}
			if err := p.history.Record(ctx, id, event, page.ObservedAtMs); err != nil {
				return historyFailure(err)
			}
			after = event.SettlementSequence
		}
		if page.NextAfter == nil {
			if err := p.history.Checkpoint(ctx, id, page.ObservedAtMs, page.Through, page.Delivered); err != nil {
				return historyFailure(err)
			}
			return nil
		}
		if *page.NextAfter != after {
			return invalidHistory("Invalid settlement continuation")
		}
	}
	return nil
}

func sameOptionalNumber(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func invalidHistory(message string) *operationError {
	return &operationError{"DIGEST_HISTORY_INVALID", message}
}
