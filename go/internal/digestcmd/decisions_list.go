package digestcmd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type decisionRow struct {
	AtMs            uint64  `json:"atMs"`
	Identity        string  `json:"identityId"`
	Name            *string `json:"name"`
	Mode            string  `json:"mode"`
	IntervalMs      *uint64 `json:"intervalMs"`
	FlushCount      uint64  `json:"flushCount"`
	Rule            string  `json:"rule"`
	HeldCount       uint64  `json:"heldCount"`
	OldestHeldAgeMs *uint64 `json:"oldestHeldAgeMs"`
	Outcome         *string `json:"outcome"`
}

func (c coreClient) listDecisions(ctx context.Context, since string) ([]byte, *operationError) {
	ctx, cancel := context.WithTimeout(ctx, coreCallTimeout)
	defer cancel()
	root, failure := c.dataRoot(ctx)
	if failure != nil {
		return nil, failure
	}
	stamp := time.Now().UnixMilli()
	if stamp < 0 {
		return nil, &operationError{"DIGEST_CLOCK_INVALID", "Clock predates the Unix epoch"}
	}
	now := uint64(stamp)
	names := c.decisionNames(ctx)
	days := uint64(1)
	switch since {
	case "7d":
		days = 7
	case "30d":
		days = 30
	default:
		since = "24h"
	}
	from := subtract(now, days*86_400_000)
	store, err := digesthistory.Open(ctx, root, false)
	if err != nil {
		return nil, historyFailure(err)
	}
	rows := []decisionRow{}
	if store != nil {
		defer store.Close()
		decisions, err := store.Decisions(ctx, from, now)
		if err != nil {
			return nil, historyFailure(err)
		}
		for _, decision := range decisions {
			rows = append(rows, decisionRow{
				decision.AtMs, decision.Identity, names[decision.Identity], decision.Mode(), decision.IntervalMs,
				decision.FlushCount, decision.Rule, decision.HeldCount, decision.OldestHeldAgeMs, decision.Outcome,
			})
		}
	}
	result, err := output.Marshal(struct {
		Version   int           `json:"version"`
		Since     string        `json:"since"`
		From      uint64        `json:"fromMs"`
		Through   uint64        `json:"throughMs"`
		Decisions []decisionRow `json:"decisions"`
	}{1, since, from, now, rows})
	if err != nil {
		return nil, historyFailure(err)
	}
	return append(result, '\n'), nil
}

func (c coreClient) decisionNames(ctx context.Context) map[string]*string {
	data, failure := c.capture(ctx, []string{"identity", "ls", "--json"}, nil)
	if failure != nil {
		return nil
	}
	var roster struct {
		Identities []struct {
			ID   string  `json:"id"`
			Name *string `json:"name"`
		} `json:"identities"`
	}
	if json.Unmarshal(data, &roster) != nil {
		return nil
	}
	names := make(map[string]*string, len(roster.Identities))
	for _, row := range roster.Identities {
		if !core.ValidUUID(row.ID) || row.Name == nil {
			return nil
		}
		names[row.ID] = row.Name
	}
	return names
}
