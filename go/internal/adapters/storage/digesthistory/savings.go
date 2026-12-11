package digesthistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/bits"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const fiveMinutes = 300_000

type Savings struct {
	Method   string          `json:"method"`
	Window   string          `json:"window"`
	From     uint64          `json:"fromMs"`
	Through  uint64          `json:"throughMs"`
	Tokens   *uint64         `json:"estimatedInputTokensAvoided"`
	Avoided  *uint64         `json:"avoidedSeparateDeliveries"`
	Complete bool            `json:"complete"`
	Gap      *string         `json:"gap"`
	Cost     *pricing.Quote  `json:"cost"`
	Percent  *SavingsPercent `json:"percent"`
	Series   []SavingsBucket `json:"series"`
}

type SavingsBucket struct {
	From     uint64  `json:"fromMs"`
	To       uint64  `json:"toMs"`
	Tokens   *uint64 `json:"estimatedInputTokensAvoided"`
	Avoided  *uint64 `json:"avoidedSeparateDeliveries"`
	Complete bool    `json:"complete"`
	Gap      *string `json:"gap"`
}

type SavingsPercent struct {
	BasisPoints uint64 `json:"basisPoints"`
	Avoided     uint64 `json:"estimatedInputTokensAvoided"`
	Observed    uint64 `json:"observedInputTokens"`
	From        uint64 `json:"fromMs"`
	Through     uint64 `json:"throughMs"`
}

type figures struct {
	tokens, avoided *uint64
	gap             *string
}

type evidenceSpan struct {
	started, through, rawFrom uint64
}

func gapReason(reason string) *string { return &reason }

func windowWidth(window string, maximum uint64) (duration, width uint64) {
	switch window {
	case "24h":
		duration, width = dayMillis, dayMillis/24
	case "7d":
		duration, width = 7*dayMillis, dayMillis
	case "30d":
		duration, width = 30*dayMillis, dayMillis
	}
	if duration != 0 && maximum != 0 {
		width = divideUp(duration/fiveMinutes, maximum) * fiveMinutes
	}
	return duration, width
}

func divideUp(value, divisor uint64) uint64 {
	return (value + divisor - 1) / divisor
}

func (s *Store) Savings(ctx context.Context, id, window string, buckets, now uint64, observedCounter *uint64, prices *pricing.Table) (*Savings, error) {
	if !core.ValidJSSafeInteger(now) || buckets > 720 {
		return nil, invalid("Invalid savings window")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var span evidenceSpan
	var counter, pending uint64
	var saved figures
	err = tx.QueryRowContext(ctx, "SELECT started,through,counter,pending,tokens,avoided,gap,raw_from FROM members WHERE id=?", id).
		Scan(&span.started, &span.through, &counter, &pending, &saved.tokens, &saved.avoided, &saved.gap, &span.rawFrom)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !validNumbers(&span.started, &span.through, &span.rawFrom, &counter, &pending) {
		return nil, invalid("Unsafe history watermark")
	}
	duration, width := windowWidth(window, buckets)
	from := span.started
	if duration != 0 {
		from = span.through - min(span.through, duration)
		saved, err = spanFigures(ctx, tx, id, from, span)
		if err != nil {
			return nil, err
		}
	}
	if now < span.through {
		saved.gap = gapReason("clock_discontinuity")
	}
	if pending > 0 || (observedCounter != nil && *observedCounter != counter) {
		saved.gap = gapReason("uncollected_deliveries")
	}
	if !validNumbers(saved.tokens, saved.avoided) {
		saved.gap = gapReason("unsafe_arithmetic")
	}
	if saved.gap != nil {
		saved.tokens = nil
		switch *saved.gap {
		case "missing_deliveries", "uncollected_deliveries", "before_collection", "history_evicted", "clock_or_store_discontinuity", "clock_discontinuity":
			saved.avoided = nil
		}
	}
	series, err := savingsSeries(ctx, tx, id, now, duration, width, span)
	if err != nil {
		return nil, err
	}
	out := &Savings{EstimateMethod, window, from, span.through, saved.tokens, saved.avoided,
		saved.gap == nil && saved.tokens != nil && saved.avoided != nil, saved.gap, nil, nil, series}
	if saved.tokens != nil {
		out.Cost = savedCost(ctx, tx, id, now, *saved.tokens, prices)
		if duration != 0 {
			out.Percent = savedPercent(ctx, tx, id, from, span.through)
		}
	}
	return out, tx.Commit()
}

func spanFigures(ctx context.Context, tx *sql.Tx, id string, from uint64, span evidenceSpan) (figures, error) {
	var result figures
	err := tx.QueryRowContext(ctx, `SELECT CASE WHEN COUNT(tokens)=COUNT(*) THEN COALESCE(SUM(tokens),0) END,
		CASE WHEN COUNT(avoided)=COUNT(*) THEN COALESCE(SUM(avoided),0) END, MIN(gap)
		FROM events WHERE identity_id=? AND settled>? AND settled<=?`, id, from, span.through).
		Scan(&result.tokens, &result.avoided, &result.gap)
	if err != nil {
		return result, err
	}
	result.gap = coverageGap(from, span, result.gap)
	var gap string
	err = tx.QueryRowContext(ctx, "SELECT reason FROM gaps WHERE identity_id=? AND from_ms<=? AND through_ms>=? ORDER BY reason LIMIT 1",
		id, span.through, from).Scan(&gap)
	if err == nil {
		result.gap = &gap
	} else if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	return result, nil
}

func coverageGap(start uint64, span evidenceSpan, fallback *string) *string {
	switch {
	case start < span.started:
		return gapReason("before_collection")
	case start < span.rawFrom:
		return gapReason("history_evicted")
	default:
		return fallback
	}
}

func savingsSeries(ctx context.Context, tx *sql.Tx, id string, now, duration, width uint64, span evidenceSpan) ([]SavingsBucket, error) {
	if duration == 0 {
		return nil, nil
	}
	end := now - now%fiveMinutes
	first := end - min(end, duration)
	zero := uint64(0)
	sums := slices.Repeat([]figures{{tokens: &zero, avoided: &zero}}, int(divideUp(end-first, width)))
	rows, err := tx.QueryContext(ctx, `SELECT (settled-?2-1)/?4, CASE WHEN COUNT(tokens)=COUNT(*) THEN COALESCE(SUM(tokens),0) END,
		CASE WHEN COUNT(avoided)=COUNT(*) THEN COALESCE(SUM(avoided),0) END, MIN(gap) FROM events
		WHERE identity_id=?1 AND settled>?2 AND settled<=?3 GROUP BY 1`, id, first, end, width)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var index int
		var row figures
		if err := rows.Scan(&index, &row.tokens, &row.avoided, &row.gap); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if index >= 0 && index < len(sums) {
			sums[index] = row
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	gaps, err := tx.QueryContext(ctx, "SELECT from_ms,through_ms,reason FROM gaps WHERE identity_id=? ORDER BY reason", id)
	if err != nil {
		return nil, err
	}
	defer gaps.Close()
	type gapSpan struct {
		from, end uint64
		reason    string
	}
	var recorded []gapSpan
	for gaps.Next() {
		var row gapSpan
		if err := gaps.Scan(&row.from, &row.end, &row.reason); err != nil {
			return nil, err
		}
		recorded = append(recorded, row)
	}
	if err := gaps.Err(); err != nil {
		return nil, err
	}
	result := make([]SavingsBucket, 0, len(sums))
	for i, sum := range sums {
		start := first + uint64(i)*width
		stop := min(start+width, end)
		gap := coverageGap(start, span, sum.gap)
		for _, record := range recorded {
			if record.from <= stop && record.end >= start {
				gap = gapReason(record.reason)
				break
			}
		}
		if gap == nil && stop > span.through {
			gap = gapReason("uncollected_deliveries")
		}
		if gap != nil {
			sum.tokens = nil
			switch *gap {
			case "uncollected_deliveries", "before_collection", "history_evicted":
				sum.avoided = nil
			}
		}
		result = append(result, SavingsBucket{start, stop, sum.tokens, sum.avoided,
			gap == nil && sum.tokens != nil && sum.avoided != nil, gap})
	}
	return result, nil
}

func savedCost(ctx context.Context, tx *sql.Tx, id string, now, tokens uint64, prices *pricing.Table) *pricing.Quote {
	var model *string
	var observed *uint64
	if tx.QueryRowContext(ctx, "SELECT model_id,observed FROM usage_state WHERE id=?", id).Scan(&model, &observed) != nil ||
		model == nil || observed == nil || *observed > now {
		return nil
	}
	zero := uint64(0)
	quote, reason := prices.Quote(*model, *observed, pricing.Tokens{Input: tokens, Write: &zero})
	if reason != "" {
		return nil
	}
	return &quote
}

func savedPercent(ctx context.Context, tx *sql.Tx, id string, from, through uint64) *SavingsPercent {
	from, through = divideUp(from, usageMinute)*usageMinute, through/usageMinute*usageMinute
	if from >= through {
		return nil
	}
	var count, known uint64
	var observed, avoided *uint64
	if tx.QueryRowContext(ctx, "SELECT COUNT(*),COUNT(input_tokens),SUM(input_tokens) FROM usage_minutes WHERE identity_id=? AND minute>=? AND minute<?",
		id, from, through).Scan(&count, &known, &observed) != nil || count != (through-from)/usageMinute || known != count || observed == nil {
		return nil
	}
	if tx.QueryRowContext(ctx, "SELECT CASE WHEN COUNT(tokens)=COUNT(*) THEN COALESCE(SUM(tokens),0) END FROM events WHERE identity_id=? AND settled>? AND settled<=?",
		id, from, through).Scan(&avoided) != nil || avoided == nil {
		return nil
	}
	denominator, carry := bits.Add64(*avoided, *observed, 0)
	if carry != 0 || denominator == 0 || !core.ValidJSSafeInteger(denominator) {
		return nil
	}
	hi, lo := bits.Mul64(*avoided, 10_000)
	lo, carry = bits.Add64(lo, denominator/2, 0)
	points, _ := bits.Div64(hi+carry, lo, denominator)
	return &SavingsPercent{points, *avoided, *observed, from, through}
}

type LastDelivery struct {
	SettledAtMs uint64 `json:"settledAtMs"`
	Messages    uint64 `json:"messages"`
	Batches     uint64 `json:"batches"`
}

func (s *Store) LastDelivery(ctx context.Context, id string) (*LastDelivery, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT inputs FROM events WHERE identity_id=? AND delivered=1 AND settled IS NOT NULL ORDER BY settled DESC,sequence DESC LIMIT 64", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result *LastDelivery
	var claim uint64
	for rows.Next() {
		var inputs []byte
		var event Settlement
		if rows.Scan(&inputs) != nil || json.Unmarshal(inputs, &event) != nil || event.SettledAtMs == nil {
			continue
		}
		count := uint64(len(event.Items))
		if event.SealedCount != nil {
			count = *event.SealedCount
		}
		if result == nil {
			result = &LastDelivery{SettledAtMs: *event.SettledAtMs, Messages: count, Batches: 1}
			claim = event.ClaimedAtMs
			continue
		}
		if *event.SettledAtMs > ^uint64(0)-120_000 || *event.SettledAtMs+120_000 >= claim {
			claim = min(claim, event.ClaimedAtMs)
			sum, carry := bits.Add64(result.Messages, count, 0)
			if carry != 0 {
				sum = ^uint64(0)
			}
			result.Messages = sum
			result.Batches++
		} else {
			break
		}
	}
	if result != nil {
		result.Messages = min(result.Messages, 9_007_199_254_740_991)
	}
	return result, rows.Err()
}
