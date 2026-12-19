package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// DigestTimer names a scheduled occurrence. Only the storage snapshot
// supplies its head and scheduled minute.
type DigestTimer struct {
	Team             core.RoomID
	Seat             core.IdentityID
	ID               string
	Rule             core.DigestRule
	revision, minute uint64
}

func (s *Storage) DigestTimers(ctx context.Context, now uint64) ([]DigestTimer, error) {
	var timers []DigestTimer
	err := s.transact(ctx, true, func(r records) error {
		present, err := digestTables(r, false)
		if err != nil || !present {
			return err
		}
		rows, err := scanRows(r, `SELECT `+ruleColumns+`,team_id FROM digest_rule_revisions h
 WHERE `+currentRuleHead+` AND (json_extract(document,'$.rule.trigger.kind')='timer'
 OR (json_extract(document,'$.rule.trigger.kind')='discipline' AND json_extract(document,'$.rule.trigger.mode')='active'))
 AND json_extract(document,'$.rule.check.kind') IN ('none','script')
 AND EXISTS(SELECT 1 FROM office_meeting_rooms t WHERE t.room_id=h.team_id AND t.retired=0)
 ORDER BY team_id,rule_id LIMIT 257`, scanTeamHead)
		if err != nil {
			return err
		}
		if len(rows) > 256 {
			return ruleInvalid("Too many timer rules.")
		}
		for _, row := range rows {
			due, err := ruleDue(row.head.Document.Rule.Trigger, now)
			if err != nil {
				return err
			}
			if !due {
				continue
			}
			team, err := r.Rooms().FindActive(row.team)
			if err != nil {
				return err
			}
			if team == nil {
				continue
			}
			for _, seat := range team.MemberIDs {
				v, _ := row.head.Document.effective(seat)
				if v.Enabled != nil && *v.Enabled && v.Applies(seat) {
					timers = append(timers, DigestTimer{team.ID, seat, row.head.ID, v, row.head.Revision, now - now%60000})
					if len(timers) > 1024 {
						return ruleInvalid("Too many timer recipients.")
					}
				}
			}
		}
		return nil
	})
	return timers, err
}

// SendDigestTimer reloads the approved prompt and checks the minute,
// revision and roster under the same writer lock as inbox acceptance.
func (s *RequestService) SendDigestTimer(ctx context.Context, t DigestTimer, days uint64) (core.DispatchItem, error) {
	var item core.DispatchItem
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return item, err
	}
	if cal.loadErr != nil {
		return item, cal.loadErr
	}
	id, err := newStorageUUID()
	if err != nil {
		return item, err
	}
	err = s.transact(ctx, false, func(r records, now uint64) error {
		if now-now%60000 != t.minute || !core.ValidRetentionDays(days) {
			return ruleDenied()
		}
		h, err := scanRule(r.one("SELECT "+ruleColumns+" FROM digest_rule_revisions WHERE team_id=? AND rule_id=? ORDER BY revision DESC LIMIT 1", t.Team, t.ID))
		if err != nil {
			return err
		}
		v, _ := h.Document.effective(t.Seat)
		if h.Operation == "delete" || h.Revision != t.revision || !v.Trigger.Scheduled() || v.Mode != "enforce" || v.Enabled == nil || !*v.Enabled || !v.Applies(t.Seat) || v.Check.Kind != "none" && v.Check.Kind != "script" {
			return ruleDenied()
		}
		intent := dispatchIntent{operationID: core.DispatchOperationID(id), recipients: []core.IdentityID{t.Seat}, roomID: &t.Team,
			originator: core.Originator{Kind: core.OriginatorUnknown}, origin: core.RequestOriginAutomation, kind: core.RequestKindRequest, message: v.Output.Prompt, retentionDays: days}
		digest, err := dispatchDigest(intent)
		if err != nil {
			return err
		}
		receipt, _, err := dispatchInTransaction(r, intent, digest, cal, func() (uint64, *roomSendingPolicy, error) { return now, nil, nil })
		if err != nil {
			return err
		}
		item = receipt.Items[0]
		return nil
	})
	return item, err
}
