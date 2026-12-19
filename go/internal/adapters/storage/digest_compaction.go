package storage

import (
	"context"
	"encoding/json/v2"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// DigestCompaction consumes an already admitted hook. The event key belongs
// to the callback, not the session (a session can compact repeatedly).
func (s *Storage) DigestCompaction(ctx context.Context, b core.Binding, driver core.DriverName, event string, remaining int, now uint64) (string, error) {
	session := b.Session.ProviderSessionID
	if session == nil || *session == "" || event == "" {
		return "", ruleDenied()
	}
	supported := driver == core.DriverClaude || driver == core.DriverCodex
	if !supported && driver != "pi" && driver != core.DriverAgy && driver != core.DriverGemini {
		return "", ruleDenied()
	}
	var text strings.Builder
	err := s.transact(ctx, false, func(r records) error {
		present, err := digestTables(r, false)
		if err != nil || !present {
			return err
		}
		current, err := r.Bindings().FindByIdentity(b.IdentityID)
		if err != nil {
			return err
		}
		if !matchBinding(current, &b, false) {
			return ruleDenied()
		}
		rows, err := scanRows(r, `SELECT `+ruleColumns+`,team_id FROM digest_rule_revisions h
 WHERE team_id IN (SELECT m.room_id FROM office_meeting_members m JOIN office_meeting_rooms t ON t.room_id=m.room_id
 WHERE m.identity_id=? AND t.retired=0) AND `+currentRuleHead+`
 AND json_extract(document,'$.rule.trigger.kind')='discipline'
 AND json_extract(document,'$.rule.trigger.mode')='compact'
 ORDER BY team_id,rule_id LIMIT 257`, scanTeamHead, b.IdentityID)
		if err != nil {
			return err
		}
		if len(rows) > 256 {
			return ruleInvalid("Too many compaction reminders.")
		}
		for _, row := range rows {
			h := row.head
			v, _ := h.Document.effective(b.IdentityID)
			if !v.Applies(b.IdentityID) || v.Enabled == nil || !*v.Enabled || v.Mode != "enforce" || v.Check.Kind != "none" {
				continue
			}
			line := "Reminder: " + v.Output.Prompt + "\n"
			outcome := "injected"
			if !supported {
				outcome = "skipped_unsupported"
			} else if len(line) > remaining-text.Len() {
				outcome = "no_space"
			}
			id := "compact:" + ruleFingerprint([]any{h.Revision, driver, *session, event})
			evidence, err := json.Marshal(map[string]any{"kind": "compact", "driver": driver, "session": *session, "hookEvent": event})
			if err != nil {
				return err
			}
			res, err := r.exec("INSERT OR IGNORE INTO digest_rule_events(team_id,rule_id,revision,seat_id,event_id,observed_ms,outcome,evidence) VALUES(?,?,?,?,?,?,?,?)", row.team, h.ID, h.Revision, b.IdentityID, id, now, outcome, string(evidence))
			if err != nil {
				return err
			}
			count, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if count == 1 && outcome == "injected" {
				text.WriteString(line)
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return text.String(), nil
}
