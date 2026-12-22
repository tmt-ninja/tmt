package storage

import (
	"context"
	"encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type rhythmWake struct {
	Priority string `json:"priority"`
	Source   string `json:"source"`
	Count    int    `json:"count"`
}
type seatRhythm struct {
	Coverage  map[string]*int           `json:"observations"`
	Missing   map[string]string         `json:"missingReasons"`
	Wakes     []rhythmWake              `json:"wakes"`
	NoWork    int                       `json:"noWorkTurns"`
	Unknown   int                       `json:"unknownTurns"`
	HookHits  map[string]int            `json:"hookHits"`
	WouldAct  map[string]int            `json:"wouldAct"`
	TimerRuns int                       `json:"timerRuns"`
	Skips     int                       `json:"skippedByCheck"`
	Errors    int                       `json:"checkErrors"`
	Purposes  map[string]map[string]int `json:"priorityByPurpose"`
}

// rhythmWakesSQL looks up each turn's requests by the turn's start (request_turns_by_start).
func rhythmWakesSQL(priorityRows string) string {
	return `WITH jobs AS (
 SELECT json_extract(i.value,'$.requestId') AS request_id FROM orchestration_job_runs j
 JOIN office_dispatch_operations d USING(operation_id), json_each(d.receipt,'$.items') i
 WHERE j.recorded_ms BETWEEN ?1-2592000000 AND ?2
 ), wakes AS (
 SELECT w.identity_id,w.started_ms,w.ended_ms,w.measured,w.output_tokens,
 (SELECT a.request_id FROM request_turns t JOIN request_attempts a USING(request_id)
 WHERE t.started_ms=w.started_ms AND a.recipient_identity_id=w.identity_id ORDER BY a.prepared_at_ms,a.request_id LIMIT 1) request_id
 FROM wake_turns w WHERE w.started_ms>=?1 AND w.started_ms<?2 AND w.identity_id IN (SELECT value FROM json_each(?3))
 )
 SELECT w.identity_id,COALESCE(p.effective,CASE WHEN d.urgent THEN 'urgent' WHEN a.request_kind='announcement' THEN 'low' WHEN a.request_id IS NOT NULL THEN 'normal' ELSE 'unknown' END),
 CASE WHEN w.request_id IN (SELECT request_id FROM jobs) THEN 'timer' WHEN a.origin='automation' THEN 'automation' WHEN a.request_id IS NOT NULL THEN 'talk' ELSE 'unknown' END,
 COUNT(*),SUM(CASE WHEN w.measured=1 AND w.output_tokens=0 AND a.response_submitted_at_ms<w.started_ms
 AND NOT EXISTS (SELECT 1 FROM request_turns t JOIN request_attempts b USING(request_id)
 WHERE t.started_ms=w.started_ms AND b.recipient_identity_id=w.identity_id AND (b.response_submitted_at_ms IS NULL OR b.response_submitted_at_ms>=w.started_ms)) THEN 1 ELSE 0 END),
 SUM(CASE WHEN a.response_submitted_at_ms BETWEEN w.started_ms AND w.ended_ms THEN 1 ELSE 0 END)
 FROM wakes w LEFT JOIN request_attempts a USING(request_id) LEFT JOIN ` + priorityRows + ` p USING(request_id)
 LEFT JOIN request_delivery_policies d USING(request_id) GROUP BY 1,2,3 ORDER BY 1,2,3`
}

// Wake attribution is per recorded turn. Never multiply one batch by the
// number of requests it carried. The earliest handoff wins ties by ID.
func (s *Storage) DigestRhythm(ctx context.Context, ids []core.IdentityID, from, to uint64) (map[core.IdentityID]*seatRhythm, error) {
	b, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	out := map[core.IdentityID]*seatRhythm{}
	for _, id := range ids {
		out[id] = &seatRhythm{Coverage: map[string]*int{"wake": nil, "hook": nil, "timer": nil, "discipline": nil}, Missing: map[string]string{}, Wakes: []rhythmWake{}, HookHits: map[string]int{"allow": 0, "warn": 0, "block": 0, "digest": 0}, WouldAct: map[string]int{}, Purposes: map[string]map[string]int{}}
	}
	err = s.transact(ctx, true, func(r records) error {
		present, err := digestTables(r, false)
		if err != nil {
			return err
		}
		priorityRows := "digest_priorities"
		if !present {
			priorityRows = "(SELECT NULL AS request_id,NULL AS effective WHERE 0)"
		}
		rows, err := r.query(rhythmWakesSQL(priorityRows), from, to, string(b))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id core.IdentityID
			var wake rhythmWake
			var noWork, productive int
			if err := rows.Scan(&id, &wake.Priority, &wake.Source, &wake.Count, &noWork, &productive); err != nil {
				return err
			}
			v := out[id]
			v.record("wake", wake.Count)
			v.Wakes = append(v.Wakes, wake)
			v.NoWork += noWork
			v.Unknown += wake.Count - productive - noWork
		}
		if err := rows.Err(); err != nil {
			return err
		}
		attempts, err := r.query(`SELECT a.recipient_identity_id,COALESCE(p.effective,CASE WHEN d.urgent THEN 'urgent' WHEN a.request_kind='announcement' THEN 'low' ELSE 'normal' END),d.kind,COUNT(*)
 FROM request_attempts a JOIN request_delivery_policies d USING(request_id) LEFT JOIN `+priorityRows+` p USING(request_id)
 WHERE a.prepared_at_ms>=? AND a.prepared_at_ms<? AND a.recipient_identity_id IN (SELECT value FROM json_each(?)) GROUP BY 1,2,3`, from, to, string(b))
		if err != nil {
			return err
		}
		defer attempts.Close()
		for attempts.Next() {
			var id core.IdentityID
			var priority, kind string
			var count int
			if err := attempts.Scan(&id, &priority, &kind, &count); err != nil {
				return err
			}
			v := out[id]
			if v.Purposes[priority] == nil {
				v.Purposes[priority] = map[string]int{}
			}
			v.Purposes[priority][kind] = count
		}
		if err := attempts.Err(); err != nil {
			return err
		}
		if present {
			events, err := r.query(`SELECT seat_id,json_extract(evidence,'$.kind'),json_extract(evidence,'$.mode'),outcome,COUNT(*) FROM digest_rule_events
 WHERE observed_ms>=? AND observed_ms<? AND seat_id IN (SELECT value FROM json_each(?)) GROUP BY 1,2,3,4`, from, to, string(b))
			if err != nil {
				return err
			}
			defer events.Close()
			for events.Next() {
				var id core.IdentityID
				var kind, mode, action string
				var count int
				if err := events.Scan(&id, &kind, &mode, &action, &count); err != nil {
					return err
				}
				v := out[id]
				v.record(kind, count)
				if action == "error" {
					v.Errors += count
				}
				if mode == "observe" {
					if action != "miss" {
						v.WouldAct[action] += count
					}
					continue
				}
				if kind == "hook" {
					if _, ok := v.HookHits[action]; ok {
						v.HookHits[action] += count
					}
				}
				if kind == "timer" {
					v.TimerRuns += count
					if action == "skip" {
						v.Skips += count
					}
				}
			}
			if err := events.Err(); err != nil {
				return err
			}
		}
		for _, v := range out {
			for kind, n := range v.Coverage {
				if n == nil {
					v.Missing[kind] = "no_recorded_events"
				}
			}
		}
		shared, err := scanRows(r, sharedCodexSeats+" AND b.identity_id IN (SELECT value FROM json_each(?))", scanHookSeat, string(b))
		if err != nil {
			return err
		}
		for _, id := range shared {
			if v := out[id]; v.Coverage["hook"] == nil {
				v.Missing["hook"] = "shared_codex_app_server"
			}
		}
		return nil
	})
	return out, err
}

func (v *seatRhythm) record(kind string, n int) {
	if v.Coverage[kind] == nil {
		v.Coverage[kind] = new(int)
	}
	*v.Coverage[kind] += n
}
