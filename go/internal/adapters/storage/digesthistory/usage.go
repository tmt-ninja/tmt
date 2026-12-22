package digesthistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type usageEvidence struct {
	Observed, Through uint64
	Model             *string
	ModelObserved     *uint64
}

// parseUsagePage keeps only the watermark and latest model, which price the
// saved-token estimate. Token history belongs to Core.
func parseUsagePage(data []byte, id string) (usageEvidence, error) {
	var doc struct {
		AsOf       *uint64 `json:"asOfMs"`
		Through    *uint64 `json:"throughMs"`
		Identities []struct {
			ID        string `json:"id"`
			Found     *bool  `json:"found"`
			Reporting *bool  `json:"reporting"`
			Latest    struct {
				Consumption json.RawMessage `json:"consumption"`
			} `json:"latest"`
		} `json:"identities"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return usageEvidence{}, invalid(err.Error())
	}
	if !requiredNumbers(doc.AsOf, doc.Through) || *doc.AsOf < *doc.Through {
		return usageEvidence{}, invalid("Invalid closed usage watermark")
	}
	if len(doc.Identities) != 1 || doc.Identities[0].ID != id {
		return usageEvidence{}, invalid("Mismatched usage identity")
	}
	row := doc.Identities[0]
	page := usageEvidence{Observed: *doc.AsOf, Through: *doc.Through}
	if row.Found == nil {
		return usageEvidence{}, invalid("Invalid usage found")
	}
	if !*row.Found {
		return page, nil
	}
	if row.Reporting == nil {
		return usageEvidence{}, invalid("Invalid usage reporting")
	}
	var model struct {
		ID       string  `json:"modelId"`
		Observed *uint64 `json:"observedAtMs"`
	}
	if *row.Reporting && json.Unmarshal(row.Latest.Consumption, &model) == nil &&
		model.Observed != nil && *model.Observed <= page.Through &&
		model.ID != "" && len(model.ID) <= 128 && ascii(model.ID) {
		page.Model, page.ModelObserved = &model.ID, model.Observed
	}
	return page, nil
}

func requiredNumbers(values ...*uint64) bool {
	for _, n := range values {
		if n == nil || !core.ValidJSSafeInteger(*n) {
			return false
		}
	}
	return true
}

func ascii(text string) bool {
	for i := range len(text) {
		if text[i] >= 128 {
			return false
		}
	}
	return true
}

// CaptureUsage validates one closed Core observation and records its watermark
// and latest model.
func (s *Store) CaptureUsage(ctx context.Context, id string, data []byte) error {
	if !core.ValidUUID(id) {
		return invalid("Invalid usage snapshot")
	}
	page, err := parseUsagePage(data, id)
	if err != nil {
		return err
	}
	return s.write(ctx, func(conn *sql.Conn) error {
		var known bool
		if err := conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM members WHERE id=?)", id).Scan(&known); err != nil || !known {
			return err
		}
		var previous uint64
		err := conn.QueryRowContext(ctx, "SELECT through FROM usage_state WHERE id=?", id).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if previous > page.Through {
			return invalid("Usage watermark moved backwards")
		}
		_, err = conn.ExecContext(ctx, `INSERT INTO usage_state VALUES(?,?,?,?) ON CONFLICT(id)
			DO UPDATE SET through=excluded.through,model_id=excluded.model_id,observed=excluded.observed`,
			id, page.Through, page.Model, page.ModelObserved)
		return err
	})
}
