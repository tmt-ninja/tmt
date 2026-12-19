package storage

import (
	"encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Select after fitting the checklist. Rule failures must never prevent the
// original delivery. Only the selected prompt travels to the renderer.
func disciplineAtClaim(r records, seat core.IdentityID, count uint64, summary bool) (string, *string) {
	present, err := digestTables(r, false)
	if err != nil || !present {
		return "", nil
	}
	rows, err := scanRows(r, `SELECT `+ruleColumns+`,team_id FROM digest_rule_revisions h
 WHERE team_id IN (SELECT m.room_id FROM office_meeting_members m JOIN office_meeting_rooms t ON t.room_id=m.room_id
 WHERE m.identity_id=? AND t.retired=0) AND `+currentRuleHead+`
 AND json_extract(document,'$.rule.trigger.kind')='discipline'
 AND json_extract(document,'$.rule.trigger.mode')='passive'
 AND json_extract(document,'$.rule.check.kind')='none'
 ORDER BY team_id,rule_id LIMIT 256`, scanTeamHead, seat)
	if err != nil || len(rows) == 0 {
		return "", nil
	}
	before, err := settledMessages(r, seat)
	if err != nil {
		return "", nil
	}
	var d core.DisciplineHistory
	var prompt string
	for _, row := range rows {
		v, _ := row.head.Document.effective(seat)
		n := uint64(v.Trigger.N)
		if v.Enabled == nil || !*v.Enabled || !v.Applies(seat) || n == 0 || before/n == (before+count)/n {
			continue
		}
		id := string(row.team) + "/" + row.head.ID
		switch {
		case v.Mode == "observe":
			d.Observed = append(d.Observed, id)
		case v.Mode != "enforce":
			continue
		case d.Selected != "":
			d.Skipped = append(d.Skipped, id)
		default:
			d.Selected, d.Result, prompt = id, "unknown", v.Output.Prompt
		}
	}
	if d.Selected == "" && len(d.Observed) == 0 {
		return "", nil
	}
	// Incoming summaries have an exact counts-only wire format.
	if summary && d.Selected != "" {
		d.Result, prompt = "no_space", ""
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return "", nil
	}
	return prompt, new(string(raw))
}

func settledMessages(r records, seat core.IdentityID) (uint64, error) {
	var n uint64
	err := r.one("SELECT COALESCE((SELECT settled_messages FROM digest_counters WHERE identity_id=?),0)", seat).Scan(&n)
	return n, err
}
