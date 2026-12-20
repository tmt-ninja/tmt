package digesthistory

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// RuleCounts is restricted to the current team heads admitted by Core.
// Nil measurements are unavailable or suppressed, never inferred zeroes.
type RuleCounts struct {
	ID            string  `json:"id"`
	Kind          string  `json:"kind"`
	Revision      uint64  `json:"revision"`
	Matches       *uint64 `json:"matches"`
	MatchingSeats *uint64 `json:"matchingSeats"`
	LastRun       *uint64 `json:"lastRunMs"`
	Run           *uint64 `json:"run"`
	Queued        *uint64 `json:"queued"`
	Skipped       *uint64 `json:"skipped"`
}

type TeamCounts struct {
	Team    string       `json:"teamId"`
	From    uint64       `json:"fromMs"`
	Through uint64       `json:"throughMs"`
	Items   []RuleCounts `json:"items"`
}

func ReadRuleCounts(ctx context.Context, root, team string, rules []RuleCounts, now uint64) (TeamCounts, error) {
	out := TeamCounts{team, now - min(now, dayMillis), now, rules}
	if len(rules) == 0 {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	s, err := Open(ctx, root, false)
	if err != nil {
		return TeamCounts{}, invalid("Digest counts unavailable")
	}
	if s == nil {
		return out, nil
	}
	defer s.Close()
	if err := out.read(ctx, s.db); err != nil {
		return TeamCounts{}, invalid("Digest counts unavailable")
	}
	return out, nil
}

func (out TeamCounts) read(ctx context.Context, db *sql.DB) error {
	byKey := make(map[string]*RuleCounts, len(out.Items))
	var hooks, timers []string
	for i := range out.Items {
		r := &out.Items[i]
		key := out.Team + "/" + r.ID
		byKey[key] = r
		if r.Kind == "hook" {
			hooks = append(hooks, key)
		} else {
			timers = append(timers, key)
		}
	}
	// Both tables are optional in older v3 histories. Restrict the two
	// queries to authorized, exactly qualified keys, even for renamed teams.
	read := func(table string, keys []string, query string, from uint64, scan func(*sql.Rows) error) error {
		if len(keys) == 0 {
			return nil
		}
		var exists bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", table).Scan(&exists); err != nil || !exists {
			return err
		}
		ids, err := json.Marshal(keys)
		if err != nil {
			return err
		}
		rows, err := db.QueryContext(ctx, query, string(ids), from, out.Through)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	err := read("polling_events", hooks, `SELECT rule, count(*), count(DISTINCT seat)
 FROM polling_events WHERE rule IN (SELECT value FROM json_each(?1))
 AND at_ms BETWEEN ?2 AND ?3 AND matcher='polling' AND decision='would_block' AND seat<>''
 GROUP BY rule HAVING count(DISTINCT seat)>=2`, out.From, func(rows *sql.Rows) error {
		var key string
		var matches, seats uint64
		if err := rows.Scan(&key, &matches, &seats); err != nil {
			return err
		}
		r := byKey[key]
		r.Matches, r.MatchingSeats = &matches, &seats
		return nil
	})
	if err != nil {
		return err
	}
	return read("timer_runs", timers, `SELECT rule, minute, result FROM timer_runs
 WHERE rule IN (SELECT value FROM json_each(?1)) AND minute BETWEEN ?2 AND ?3`,
		out.Through-min(out.Through, retention), func(rows *sql.Rows) error {
			var key string
			var minute uint64
			var raw []byte
			if err := rows.Scan(&key, &minute, &raw); err != nil {
				return err
			}
			byKey[key].recordTimer(minute, out.From, raw)
			return nil
		})
}

func (r *RuleCounts) recordTimer(minute, from uint64, raw []byte) {
	var v struct {
		RuleID    string `json:"ruleId"`
		TriggerID string `json:"triggerId"`
		Check     string `json:"check"`
		Sent      *bool  `json:"sent"`
		Reason    string `json:"reason"`
	}
	if minute%60000 != 0 || json.Unmarshal(raw, &v, json.RejectUnknownMembers(true)) != nil || v.RuleID != r.ID || v.TriggerID != strconv.FormatUint(minute, 10) || (v.Check != "none" && v.Check != "script") || v.Sent == nil || *v.Sent != (v.Reason == string(core.DispatchQueued)) {
		return
	}
	skip := false
	switch v.Reason {
	case "observe", "script_unapproved", "empty_stdout":
		skip = true
	case "send_failed", "expired", "lease_lost", "script_failed", "cleanup_unconfirmed", "timeout", "unsupported_check":
		// Settled evaluation errors are neither skips nor queued requests.
	default:
		if !core.DispatchAcceptance(v.Reason).Valid() {
			return
		}
	}
	if r.LastRun == nil || minute > *r.LastRun {
		r.LastRun = &minute
	}
	if minute < from {
		return
	}
	if r.Run == nil {
		r.Run, r.Queued, r.Skipped = new(uint64), new(uint64), new(uint64)
	}
	*r.Run++
	if *v.Sent {
		*r.Queued++
	}
	if skip {
		*r.Skipped++
	}
}
