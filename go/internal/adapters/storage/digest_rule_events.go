package storage

import (
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

// Store comparisons, never raw commands, model prompts or script stdout.
type ruleObservation struct {
	Trigger   string `json:"trigger"`
	Check     string `json:"check"`
	Triggered bool   `json:"triggered"`
	Match     *bool  `json:"match"`
	Mode      string `json:"mode"`
	Kind      string `json:"kind"`
}

func ruleFingerprint(value any) string {
	b, _ := json.Marshal(value, json.Deterministic(true))
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func ruleDue(trigger core.DigestRuleTrigger, now uint64) (bool, error) {
	schedule, err := jobcalendar.Parse(jobcalendar.Cron(trigger.Cron), trigger.Zone, int64(now))
	if err != nil {
		return false, err
	}
	minute := int64(now - now%60000)
	tick, ok, err := schedule.NextAfter(minute - 1)
	return ok && tick == minute, err
}

func ruleEvidence(r records, team *core.MeetingRoom, seat, actor core.IdentityID, h ruleRevision, op string, q core.DigestRuleInput, now uint64) (any, error) {
	if op == "dry-run" && q.Rule != nil {
		h.Document.Rule = *q.Rule
		h.Document.Overrides = nil
	}
	if h.Document.Rule.Trigger.Mode == "compact" && op != "effect" {
		return nil, ruleInvalid("After-compaction reminders require a verified hook.")
	}
	if h.Document.Rule.Trigger.Matcher != "" {
		return nil, ruleInvalid("Polling observations require a verified hook. Use rules show for counts.")
	}
	if op == "effect" {
		return ruleEffect(r, team, h, q.WindowMs, now)
	}
	if op == "dry-run" {
		if err := validRule(&h.Document.Rule, now); err != nil {
			return nil, err
		}
		return replayRule(r, team, h, seat, q.SinceMs, now)
	}
	if seat == "" {
		seat = actor
	}
	if seat != actor {
		return nil, ruleDenied()
	}
	e := q.Event
	if e == nil || len(e.Id) == 0 || len(e.Id) > 128 || len(e.Command) > 16384 || len(e.Tool) > 128 || e.Kind != h.Document.Rule.Trigger.Kind {
		return nil, ruleInvalid("Expected a bounded event ID and matching trigger kind.")
	}
	v, _ := h.Document.effective(seat)
	result := map[string]any{"action": "allow", "message": "", "revision": h.Revision}
	if !v.Applies(seat) || !*v.Enabled {
		result["reason"] = "inactive"
		return result, nil
	}
	if q.IfRevision == nil || *q.IfRevision != h.Revision {
		return nil, requestFailure("DIGEST_RULE_CONFLICT", "Refresh the rule before evaluating.", 5)
	}
	matched := v.Matches(*e)
	if v.Trigger.Cron != "" {
		due, err := ruleDue(v.Trigger, now)
		if err != nil {
			return nil, err
		}
		matched = due
		if !matched {
			result["reason"] = "not_due"
			return result, nil
		}
		e.Id = fmt.Sprint(now - now%60000)
	}
	obs := ruleObservation{Trigger: ruleFingerprint(v.Trigger), Check: ruleFingerprint(v.Check), Triggered: matched, Mode: v.Mode, Kind: e.Kind}
	outcome := "miss"
	if matched {
		obs.Match = e.Match
		switch {
		case v.Check.Kind != "none" && e.CheckError:
			outcome = "error"
			obs.Match = nil
		case v.Check.Kind != "none" && e.Match == nil:
			outcome = "unknown"
		case v.Check.Kind != "none" && !*e.Match:
			outcome = "skip"
		case e.Kind == "hook":
			outcome = v.Output.Action
			if e.Action != "" && e.Action != outcome && e.Action != "allow" {
				return nil, ruleInvalid("Hook action differs from policy.")
			}
			if e.Action == "allow" {
				outcome = "allow"
				no := false
				obs.Match = &no
			}
		default:
			outcome = "deliver"
		}
	}
	data, err := json.Marshal(obs)
	if err != nil {
		return nil, err
	}
	res, err := r.exec("INSERT INTO digest_rule_events(team_id,rule_id,revision,seat_id,event_id,observed_ms,outcome,evidence) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING", team.ID, h.ID, h.Revision, seat, e.Id, now, outcome, string(data))
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		result["reason"] = "duplicate"
		return result, nil
	}
	if v.Mode == "observe" {
		result["wouldAct"] = outcome
		return result, nil
	}
	switch outcome {
	case "warn", "block", "digest":
		result["action"] = outcome
		result["message"] = v.Output.Message
	case "deliver":
		result["deliver"] = true
		result["prompt"] = v.Output.Prompt
		result["includeStdout"] = v.Check.Kind == "script"
	default:
		result["reason"] = outcome
	}
	return result, nil
}

func replayRule(r records, team *core.MeetingRoom, h ruleRevision, seat core.IdentityID, since, now uint64) (any, error) {
	if since == 0 || since > 30*86400000 {
		return nil, ruleInvalid("Choose a replay window of at most 30 days.")
	}
	present, err := digestTables(r, false)
	if err != nil {
		return nil, err
	}
	if !present {
		return map[string]any{"coverage": "unknown", "examined": 0, "matched": 0, "unknown": 0, "reasons": map[string]int{"no_history": 1}, "wouldAct": map[string]int{}, "seats": map[string]any{}, "truncated": false}, nil
	}
	rows, err := r.query("SELECT seat_id,event_id,evidence FROM digest_rule_events WHERE team_id=? AND observed_ms>=? AND observed_ms<=? ORDER BY observed_ms DESC LIMIT 10001", team.ID, subtractUsageMs(now, since), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{"examined": 0, "matched": 0, "unknown": 0}
	perSeat := map[core.IdentityID]map[string]int{}
	reasons := map[string]int{}
	actions := map[string]int{}
	type sample struct {
		obs   ruleObservation
		rule  core.DigestRule
		score int
	}
	samples := map[[2]string]sample{}
	total := 0
	for rows.Next() {
		total++
		if total > 10000 {
			break
		}
		var id core.IdentityID
		var event, raw string
		if err := rows.Scan(&id, &event, &raw); err != nil {
			return nil, err
		}
		if seat != "" && id != seat || !slices.Contains(team.MemberIDs, id) {
			continue
		}
		v, _ := h.Document.effective(id)
		if !v.Applies(id) {
			continue
		}
		var obs ruleObservation
		if err := json.Unmarshal([]byte(raw), &obs); err != nil {
			return nil, err
		}
		if obs.Kind != v.Trigger.Kind {
			continue
		}
		key := [2]string{string(id), event}
		score := 1
		if obs.Trigger == ruleFingerprint(v.Trigger) {
			score++
			if obs.Check == ruleFingerprint(v.Check) && obs.Match != nil {
				score++
			}
		}
		if samples[key].score < score {
			samples[key] = sample{obs, v, score}
		}
	}
	for key, entry := range samples {
		id := core.IdentityID(key[0])
		obs, v := entry.obs, entry.rule
		if perSeat[id] == nil {
			perSeat[id] = map[string]int{}
		}
		inc := func(k string) { counts[k]++; perSeat[id][k]++ }
		inc("examined")
		switch {
		case obs.Trigger != ruleFingerprint(v.Trigger):
			inc("unknown")
			reasons["trigger_evidence_missing"]++
		case !obs.Triggered:
			continue
		case v.Check.Kind != "none" && (obs.Check != ruleFingerprint(v.Check) || obs.Match == nil):
			inc("unknown")
			reasons["check_evidence_missing"]++
		case v.Check.Kind != "none" && !*obs.Match:
			continue
		default:
			inc("matched")
			a := v.Output.Action
			if a == "" {
				a = "deliver"
			}
			actions[a]++
		}
	}
	coverage := "observed"
	if counts["examined"] == 0 {
		coverage = "unknown"
		reasons["no_history"]++
	}
	return map[string]any{"coverage": coverage, "examined": counts["examined"], "matched": counts["matched"], "unknown": counts["unknown"], "reasons": reasons, "wouldAct": actions, "seats": perSeat, "truncated": total > 10000}, rows.Err()
}

func ruleEffect(r records, team *core.MeetingRoom, h ruleRevision, window, now uint64) (any, error) {
	if window == 0 || window > 15*86400000 {
		return nil, ruleInvalid("Expected a window up to 15 days.")
	}
	start := subtractUsageMs(h.Changed, window)
	end := h.Changed + window
	items := []any{}
	for _, id := range h.Document.Members {
		if !slices.Contains(team.MemberIDs, id) || !h.Document.Rule.Applies(id) || h.Seat != "" && id != h.Seat {
			continue
		}
		totals := func(from, to uint64) (map[string]any, error) {
			var turns, measured int64
			var input, output, cached *int64
			err := r.one("SELECT COUNT(*),COUNT(CASE WHEN measured=1 THEN input_tokens END),SUM(input_tokens),SUM(output_tokens),SUM(cached_input_tokens) FROM wake_turns WHERE identity_id=? AND started_ms>=? AND started_ms<?", id, from, to).Scan(&turns, &measured, &input, &output, &cached)
			if err != nil {
				return nil, err
			}
			m := map[string]any{"fromMs": from, "toMs": to, "turns": turns, "measured": measured}
			if turns != measured || to > now || from < subtractUsageMs(now, 30*86400000) {
				m["coverage"] = "partial"
				return m, nil
			}
			m["coverage"] = "complete"
			for k, v := range map[string]*int64{"input": input, "output": output, "cached": cached} {
				m[k] = int64(0)
				if v != nil {
					m[k] = *v
				}
			}
			return m, nil
		}
		before, err := totals(start, h.Changed)
		if err != nil {
			return nil, err
		}
		after, err := totals(h.Changed, end)
		if err != nil {
			return nil, err
		}
		var delta map[string]int64
		if before["coverage"] == "complete" && after["coverage"] == "complete" {
			delta = map[string]int64{}
			for _, k := range strings.Fields("turns input output cached") {
				delta[k] = after[k].(int64) - before[k].(int64)
			}
		}
		items = append(items, map[string]any{"seat": id, "before": before, "after": after, "delta": delta})
	}
	var changes int
	err := r.one("SELECT COUNT(*) FROM digest_rule_revisions WHERE team_id=? AND changed_ms>=? AND changed_ms<? AND NOT(rule_id=? AND revision=?)", team.ID, start, end, h.ID, h.Revision).Scan(&changes)
	return map[string]any{"revision": h.Revision, "effectiveAtMs": h.Changed, "items": items, "otherChanges": changes, "basis": "observed_wake_turns"}, err
}
