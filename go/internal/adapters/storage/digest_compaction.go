package storage

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ErrCompactStartUsed reports a compact start that showed no boundary and whose
// start key already served a reminder, so it gets none.
var ErrCompactStartUsed = errors.New("no boundary and start key already used")

// DigestCompaction consumes a verified compact start. A provider boundary
// survives hook process retries and advances within the same session.
func (s *Storage) DigestCompaction(ctx context.Context, b core.Binding, driver core.DriverName, event string, remaining int, now uint64) (string, error) {
	session := b.Session.ProviderSessionID
	if session == nil || *session == "" || driver != core.DriverClaude && driver != core.DriverCodex {
		return "", ruleDenied()
	}
	var text strings.Builder
	unbounded, used := event == "", false
	err := s.transact(ctx, false, func(r records) error {
		if _, err := digestTables(r, true); err != nil {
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
		if len(rows) != 0 && event == "" {
			// A transcript may be absent or unconsented. Compact starts preserve
			// the last provider activity. Collapse indistinguishable retries
			// until there is evidence of another turn or tool activity.
			snapshot, err := (bindingRows{r}).readResumeSelection(core.Identity{ID: b.IdentityID})
			if err != nil {
				return err
			}
			event = "initial"
			if selected := snapshot.Selected; selected != nil && selected.Driver == driver && selected.ProviderSession == *session {
				if state := readDriverState(selected.State); state != nil && state.activity != nil && state.activity.Session == *session {
					event = "activity:" + ruleFingerprint(state.activity)
				}
			}
		}
		for _, row := range rows {
			h := row.head
			v, _ := h.Document.effective(b.IdentityID)
			if !v.Applies(b.IdentityID) || v.Enabled == nil || !*v.Enabled || v.Mode != "enforce" || v.Check.Kind != "none" {
				continue
			}
			line := "Reminder: " + v.Output.Prompt + "\n"
			outcome := "injected"
			if len(line) > remaining-text.Len() {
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
			used = used || count == 0
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if unbounded && used && text.Len() == 0 {
		return "", ErrCompactStartUsed
	}
	return text.String(), nil
}
