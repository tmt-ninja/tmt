package digesthistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const decisionColumns = "at_ms,identity_id,interval_ms,flush_count,rule,held,oldest_age_ms,outcome"

// Preserve the triggering rule and mode in the existing history schema.
// The public projection splits this into outcome and optional reason.
const StaleIdleOutcome = "uncertain_stale_idle_claim"

type Decision struct {
	AtMs            uint64
	Identity        string
	IntervalMs      *uint64
	FlushCount      uint64
	Rule            string
	HeldCount       uint64
	OldestHeldAgeMs *uint64
	Outcome         *string
}

func (d Decision) Mode() string {
	switch d.Rule {
	case "auto_idle_point", "auto_hold", "auto_cap":
		return "auto"
	case "off", "urgent":
		return d.Rule
	default:
		return "interval"
	}
}

func (d Decision) OldestHeldAtMs() *uint64 {
	if d.OldestHeldAgeMs == nil {
		return nil
	}
	value := d.AtMs - min(d.AtMs, *d.OldestHeldAgeMs)
	return &value
}

func (d Decision) validate() error {
	rules := []string{"interval_deadline", "flush_count", "auto_idle_point", "auto_hold", "auto_cap", "off", "not_due", "urgent"}
	outcomes := []string{"delivered", "not_idle", "nothing_due", "unavailable", "uncertain", StaleIdleOutcome, "error"}
	if !slices.Contains(rules, d.Rule) {
		return invalid("Unknown decision rule")
	}
	if d.Outcome != nil && !slices.Contains(outcomes, *d.Outcome) {
		return invalid("Unknown decision outcome")
	}
	if !core.ValidUUID(d.Identity) || !core.ValidJSSafeInteger(d.AtMs) ||
		!core.ValidJSSafeInteger(d.FlushCount) || !core.ValidJSSafeInteger(d.HeldCount) ||
		(d.IntervalMs != nil) != (d.Mode() == "interval") ||
		(d.IntervalMs != nil && !core.ValidJSSafeInteger(*d.IntervalMs)) ||
		(d.OldestHeldAgeMs != nil && !core.ValidJSSafeInteger(*d.OldestHeldAgeMs)) ||
		(d.Outcome != nil) == (d.Rule == "not_due") ||
		(d.HeldCount == 0) != (d.OldestHeldAgeMs == nil) {
		return invalid("Invalid decision record")
	}
	return nil
}

func (s *Store) RecordDecision(ctx context.Context, decision Decision) error {
	if err := decision.validate(); err != nil {
		return err
	}
	return s.write(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, "INSERT INTO decisions("+decisionColumns+") VALUES(?,?,?,?,?,?,?,?)",
			decision.AtMs, decision.Identity, decision.IntervalMs, decision.FlushCount, decision.Rule,
			decision.HeldCount, decision.OldestHeldAgeMs, decision.Outcome)
		return err
	})
}

func scanDecision(row interface{ Scan(...any) error }) (Decision, error) {
	var d Decision
	err := row.Scan(&d.AtMs, &d.Identity, &d.IntervalMs, &d.FlushCount, &d.Rule,
		&d.HeldCount, &d.OldestHeldAgeMs, &d.Outcome)
	if err != nil {
		return Decision{}, err
	}
	return d, d.validate()
}

func (s *Store) LastDecision(ctx context.Context, id string) (*Decision, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT "+decisionColumns+" FROM decisions WHERE identity_id=? ORDER BY at_ms DESC,id DESC LIMIT 1", id)
	decision, err := scanDecision(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &decision, nil
}

// Decisions reads one snapshot in native (from, through] order.
func (s *Store) Decisions(ctx context.Context, from, through uint64) ([]Decision, error) {
	if from > through || !core.ValidJSSafeInteger(through) {
		return nil, invalid("Invalid decision window")
	}
	decisions := []Decision{}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var present bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='decisions')").Scan(&present); err != nil {
		return nil, err
	}
	if !present {
		return decisions, tx.Commit()
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+decisionColumns+" FROM decisions WHERE at_ms>? AND at_ms<=? ORDER BY at_ms,id", from, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		decision, err := scanDecision(rows)
		if err != nil {
			return nil, err
		}
		decisions = append(decisions, decision)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return decisions, tx.Commit()
}

// DeliveryFailure spans recorded failed tries since the last reset.
// The latest outcome can change without restarting the failure period.
type DeliveryFailure struct {
	SinceMs uint64
	Outcome string
}

// DeliveryFailures reads indexed failure windows in one statement per status
// batch. A nil cutoff means no recorded delivery for that seat.
func (s *Store) DeliveryFailures(ctx context.Context, cutoffs map[string]*uint64) (map[string]*DeliveryFailure, error) {
	if len(cutoffs) == 0 {
		return nil, nil
	}
	input, err := json.Marshal(cutoffs)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT d.identity_id,d.at_ms,d.outcome
        FROM json_each(?) AS seat CROSS JOIN decisions AS d
        WHERE d.identity_id=seat.key AND d.at_ms>COALESCE((
            SELECT MAX(at_ms) FROM decisions
            WHERE identity_id=seat.key AND at_ms>COALESCE(seat.value,-1)
              AND outcome IN ('delivered','nothing_due')
        ),seat.value,-1)
          AND d.rule IN ('interval_deadline','flush_count','auto_cap')
          AND d.outcome IN ('not_idle','unavailable','uncertain',?,'error')
        ORDER BY d.at_ms DESC,d.id DESC`, string(input), StaleIdleOutcome)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	failures := make(map[string]*DeliveryFailure)
	for rows.Next() {
		var id, outcome string
		var at uint64
		if err := rows.Scan(&id, &at, &outcome); err != nil {
			return nil, err
		}
		if !core.ValidJSSafeInteger(at) {
			return nil, invalid("Invalid failure time")
		}
		if failures[id] == nil {
			if outcome == StaleIdleOutcome {
				outcome = "uncertain"
			}
			failures[id] = &DeliveryFailure{Outcome: outcome}
		}
		failures[id].SinceMs = at
	}
	return failures, rows.Err()
}
