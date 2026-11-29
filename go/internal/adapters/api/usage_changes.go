package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const consumptionChanges = "consumption.changes"

func decodeConsumptionChanges(raw jsontext.Value, now uint64) (uint64, core.ConsumptionHistoryQuery, bool) {
	var input struct {
		Since      *uint64        `json:"since"`
		Windows    jsontext.Value `json:"windowsMs"`
		MaxBuckets jsontext.Value `json:"maxBuckets"`
	}
	query := core.ConsumptionHistoryQuery{NowMs: now, MaxBuckets: 120}
	if !decodeObject(raw, &input) || input.Since == nil || !core.ValidJSSafeInteger(*input.Since) {
		return 0, query, false
	}
	if input.Windows != nil && (input.Windows.Kind() != '[' || json.Unmarshal(input.Windows, &query.WindowsMs) != nil) {
		return 0, query, false
	}
	if input.MaxBuckets != nil && (input.MaxBuckets.Kind() != '0' || json.Unmarshal(input.MaxBuckets, &query.MaxBuckets) != nil) {
		return 0, query, false
	}
	return *input.Since, query, validUsageWindowBudget(query.WindowsMs, query.MaxBuckets, 32)
}

// consumptionChangesDocument keeps the stamp page's cursor even when the
// current display and history reads observe a more recent provider sample.
func consumptionChangesDocument(ctx context.Context, store *storage.Storage,
	since uint64, query core.ConsumptionHistoryQuery,
) (any, error) {
	page, err := store.ReadUsageChanges(ctx, since)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(page.IdentityIDs))
	if len(page.IdentityIDs) == 0 {
		return map[string]any{"usage": page.Usage, "reset": page.Reset, "identities": rows}, nil
	}

	history := make(map[core.IdentityID]any)
	if len(query.WindowsMs) != 0 {
		query.IdentityIDs = page.IdentityIDs
		view, err := store.ConsumptionHistory(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, identity := range view.Identities {
			history[identity.ID] = consumptionIdentityDocument(identity)
		}
	}

	err = store.Read(ctx, func(tx ports.StoreTx) error {
		for _, id := range page.IdentityIDs {
			display, err := tx.Bindings().ReadRuntimeDisplay(id)
			if err != nil {
				return err
			}
			row := map[string]any{"identityId": id, "consumption": nil}
			if display != nil {
				row["consumption"] = display.Consumption
				if display.Usage != nil {
					usage := map[string]any{"tokens": display.Usage.Tokens, "observedAtMs": display.Usage.ObservedAtMs}
					if display.Usage.WindowTokens != nil {
						usage["windowTokens"] = *display.Usage.WindowTokens
					}
					row["usage"] = usage
				}
			}
			if entry, found := history[id]; found {
				row["history"] = entry
			}
			rows = append(rows, row)
		}
		return nil
	})
	return map[string]any{"usage": page.Usage, "reset": page.Reset, "identities": rows}, err
}
