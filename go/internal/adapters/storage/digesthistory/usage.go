package digesthistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	usageStep   = 5000
	usageMinute = 60_000
	lookback    = 600_000
)

type usageEvidence struct {
	Observed, Through uint64
	Model             *string
	ModelObserved     *uint64
	Minutes           []minuteEvidence
}

type minuteEvidence struct {
	Start uint64
	Input *uint64
}

type usageBucket struct {
	From          *uint64 `json:"fromMs"`
	To            *uint64 `json:"toMs"`
	Input         *uint64 `json:"inputTokens"`
	Covered       *uint64 `json:"coveredMs"`
	Complete      *bool   `json:"complete"`
	Gap           *bool   `json:"gap"`
	Discontinuous *bool   `json:"discontinuous"`
}

func parseUsagePage(data []byte, id string) (usageEvidence, error) {
	var doc struct {
		AsOf       *uint64 `json:"asOfMs"`
		Through    *uint64 `json:"throughMs"`
		Resolution *uint64 `json:"resolutionMs"`
		Retained   *uint64 `json:"retainedFromMs"`
		Identities []struct {
			ID        string `json:"id"`
			Found     *bool  `json:"found"`
			Reporting *bool  `json:"reporting"`
			Latest    struct {
				Consumption json.RawMessage `json:"consumption"`
			} `json:"latest"`
			Windows []struct {
				Window  *uint64       `json:"windowMs"`
				From    *uint64       `json:"fromMs"`
				To      *uint64       `json:"toMs"`
				Bucket  *uint64       `json:"bucketMs"`
				Buckets []usageBucket `json:"buckets"`
			} `json:"windows"`
		} `json:"identities"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return usageEvidence{}, invalid(err.Error())
	}
	if !requiredNumbers(doc.AsOf, doc.Through, doc.Resolution, doc.Retained) || *doc.Resolution != usageStep ||
		*doc.Through%usageStep != 0 || *doc.AsOf < *doc.Through || *doc.AsOf-*doc.Through >= usageStep ||
		*doc.Retained != *doc.Through-min(*doc.Through, 7_200_000) {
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
	if len(row.Windows) != 1 {
		return usageEvidence{}, invalid("Invalid usage window")
	}
	window := row.Windows[0]
	from := page.Through - min(page.Through, lookback)
	if !requiredNumbers(window.Window, window.From, window.To, window.Bucket) ||
		*window.Window != lookback || *window.From != from || *window.To != page.Through || *window.Bucket != usageStep {
		return usageEvidence{}, invalid("Invalid base usage window")
	}
	if window.Buckets == nil || uint64(len(window.Buckets)) != (page.Through-from)/usageStep {
		return usageEvidence{}, invalid("Incomplete usage bucket inventory")
	}
	start, count := from/usageMinute*usageMinute, 0
	total := uint64(0)
	known := true
	for i, bucket := range window.Buckets {
		at := from + uint64(i)*usageStep
		if !requiredNumbers(bucket.From, bucket.To) || *bucket.From != at || *bucket.To != at+usageStep {
			return usageEvidence{}, invalid("Noncontiguous closed usage buckets")
		}
		if !requiredNumbers(bucket.Input) {
			return usageEvidence{}, invalid("Invalid usage inputTokens")
		}
		if !requiredNumbers(bucket.Covered) || *bucket.Covered > usageStep {
			return usageEvidence{}, invalid("Invalid usage coverage duration")
		}
		if bucket.Complete == nil || bucket.Gap == nil || bucket.Discontinuous == nil {
			return usageEvidence{}, invalid("Invalid usage coverage flags")
		}
		if *bucket.Complete && (*bucket.Covered != usageStep || *bucket.Gap) {
			return usageEvidence{}, invalid("Contradictory usage coverage")
		}
		count++
		if known && *row.Reporting && *bucket.Complete && !*bucket.Gap && !*bucket.Discontinuous {
			total += *bucket.Input
			known = core.ValidJSSafeInteger(total)
		} else {
			known = false
		}
		if (at+usageStep)%usageMinute == 0 {
			if count == usageMinute/usageStep {
				minute := minuteEvidence{Start: start}
				if known {
					value := total
					minute.Input = &value
				}
				page.Minutes = append(page.Minutes, minute)
			}
			start, count, total, known = at+usageStep, 0, 0, true
		}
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

// CaptureUsage validates one closed Core observation and atomically replaces
// overlapping minute snapshots. It neither counts deltas nor grades delivery.
func (s *Store) CaptureUsage(ctx context.Context, id string, data []byte) error {
	if !core.ValidUUID(id) {
		return invalid("Invalid usage snapshot")
	}
	page, err := parseUsagePage(data, id)
	if err != nil {
		return err
	}
	return s.write(ctx, func(conn *sql.Conn) error {
		var started uint64
		err := conn.QueryRowContext(ctx, "SELECT started FROM members WHERE id=?", id).Scan(&started)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var previous uint64
		err = conn.QueryRowContext(ctx, "SELECT through FROM usage_state WHERE id=?", id).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if previous > page.Through {
			return invalid("Usage watermark moved backwards")
		}
		for _, minute := range page.Minutes {
			if minute.Start < started {
				continue
			}
			if _, err := conn.ExecContext(ctx, `INSERT INTO usage_minutes VALUES(?,?,?,?)
				ON CONFLICT(identity_id,minute) DO UPDATE SET input_tokens=excluded.input_tokens`,
				id, minute.Start, page.Observed, minute.Input); err != nil {
				return err
			}
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO usage_state VALUES(?,?,?,?) ON CONFLICT(id)
			DO UPDATE SET through=excluded.through,model_id=excluded.model_id,observed=excluded.observed`,
			id, page.Through, page.Model, page.ModelObserved); err != nil {
			return err
		}
		return prune(ctx, conn, page.Observed, rawLimit)
	})
}
