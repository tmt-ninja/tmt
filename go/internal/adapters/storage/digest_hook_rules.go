package storage

import (
	"context"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type teamRuleHead struct {
	team core.RoomID
	head ruleRevision
}

func scanTeamHead(row scanner) (teamRuleHead, error) {
	var rule teamRuleHead
	var err error
	rule.head, err = scanTeamRule(row, &rule.team)
	return rule, err
}

// Read current definitions for every active room of this seat. Once the
// callback is installed, later edits take effect on the next call.
func hookRules(r records, seat core.IdentityID) ([]teamRuleHead, error) {
	present, err := digestTables(r, false)
	if err != nil || !present {
		return nil, err
	}
	rules, err := scanRows(r, `SELECT `+ruleColumns+`,team_id FROM digest_rule_revisions h
 WHERE team_id IN (SELECT m.room_id FROM office_meeting_members m JOIN office_meeting_rooms t ON t.room_id=m.room_id
 WHERE m.identity_id=? AND t.retired=0) AND `+currentRuleHead+`
 AND json_extract(document,'$.rule.trigger.kind')='hook' AND json_extract(document,'$.rule.check.kind')='none'
 AND (json_extract(document,'$.rule.trigger.matcher') IS NULL OR json_extract(document,'$.rule.enabled')=1)
 ORDER BY rule_id,team_id LIMIT 257`, scanTeamHead, seat)
	if err != nil {
		return nil, err
	}
	if len(rules) > 256 {
		return nil, ruleInvalid("Too many shell rules.")
	}
	return rules, nil
}

func (s *Storage) HasDigestHookRules(ctx context.Context, seat core.IdentityID) (bool, error) {
	var rules []teamRuleHead
	err := s.transact(ctx, true, func(r records) error {
		var err error
		rules, err = hookRules(r, seat)
		return err
	})
	for _, h := range rules {
		if h.head.Document.Rule.Trigger.Matcher == "" {
			return true, err
		}
		v, _ := h.head.Document.effective(seat)
		if v.Enabled != nil && *v.Enabled && v.Applies(seat) {
			return true, err
		}
	}
	return false, err
}

// DigestHookMatch is a read-only candidate. It grants no write authority.
type DigestHookMatch struct {
	seat  core.IdentityID
	event core.DigestRuleEvent
	rules []teamRuleHead
}

// MatchDigestHook can reject a miss before the provider and pane probes.
func (s *Storage) MatchDigestHook(ctx context.Context, seat core.IdentityID, event core.DigestRuleEvent) (*DigestHookMatch, error) {
	var matches []teamRuleHead
	err := s.transact(ctx, true, func(r records) error {
		rules, err := hookRules(r, seat)
		if err != nil {
			return err
		}
		for _, rule := range rules {
			v, _ := rule.head.Document.effective(seat)
			if v.Enabled != nil && *v.Enabled && v.Applies(seat) && v.Matches(event) {
				matches = append(matches, rule)
			}
		}
		return nil
	})
	if err != nil || len(matches) == 0 {
		return nil, err
	}
	return &DigestHookMatch{seat, event, matches}, nil
}

// ObserveDigestHook rechecks the proved binding and matched heads under
// the writer lock. Only ordinary rules use evaluate's evidence writer.
func (s *Storage) ObserveDigestHook(ctx context.Context, expected core.Binding, match *DigestHookMatch, provider string, now uint64) error {
	if match == nil || match.seat != expected.IdentityID {
		return ruleDenied()
	}
	seat, event := match.seat, match.event
	if event.Id == "" {
		// Without a provider key each observation stands alone.
		id, err := newStorageUUID()
		if err != nil {
			return err
		}
		event.Id = id
	}
	var polling []string
	err := s.transact(ctx, false, func(r records) error {
		current, err := r.Bindings().FindByIdentity(seat)
		if err != nil {
			return err
		}
		if !matchBinding(current, &expected, false) {
			return ruleDenied()
		}
		for _, m := range match.rules {
			h := m.head
			var valid bool
			err := r.one(`SELECT EXISTS(SELECT 1 FROM office_meeting_members m JOIN office_meeting_rooms t ON t.room_id=m.room_id
 WHERE m.room_id=?1 AND m.identity_id=?2 AND t.retired=0 AND
 (SELECT MAX(revision) FROM digest_rule_revisions WHERE team_id=?1 AND rule_id=?3)=?4)`, m.team, seat, h.ID, h.Revision).Scan(&valid)
			if err != nil {
				return err
			}
			if !valid {
				return requestFailure("DIGEST_RULE_CONFLICT", "The hook rule changed.", 5)
			}
			if h.Document.Rule.Trigger.Matcher == "polling" {
				polling = append(polling, string(m.team)+"/"+h.ID)
				continue
			}
			// This rollout only observes, even if the stored definition says enforce.
			h.Document.Rule.Mode = "observe"
			q := core.DigestRuleInput{IfRevision: &h.Revision, Event: &event}
			if _, err := ruleEvidence(r, &core.MeetingRoom{ID: m.team}, seat, seat, h, "evaluate", q, now); err != nil {
				return err
			}
		}
		return nil
	})
	// Release the Core writer before touching the private Digest store.
	if err != nil || len(polling) == 0 {
		return err
	}
	return digesthistory.RecordPolling(ctx, filepath.Dir(s.path), polling, string(seat), provider, event.Id, now)
}

// Match the currently bound thread, not a previous Codex preference.
const sharedCodexSeats = `SELECT b.identity_id FROM bindings b
 JOIN identity_session_preferences p ON p.identity_id=b.identity_id
 WHERE b.runtime_state='running' AND b.observed_provider_session_id=p.provider_session_id
 AND p.stale_at_ms IS NULL AND p.remembered_harness='codex' AND p.runtime_mode='shared'`

// Report recorded observations separately from the configured action. The
// launch timestamp can establish that a seat predates the first hook rule,
// but cannot prove that the provider accepted a later launch's settings.
func (s *Storage) hookRuleStatus(r records, team core.RoomID, h ruleRevision, seat core.IdentityID, view map[string]any) error {
	unsupported := map[core.IdentityID]string{}
	shared, err := scanRows(r, sharedCodexSeats+` AND b.identity_id IN
 (SELECT identity_id FROM office_meeting_members WHERE room_id=?1) AND (?2='' OR b.identity_id=?2)`, scanHookSeat, team, seat)
	if err != nil {
		return err
	}
	for _, id := range shared {
		unsupported[id] = "shared_codex_app_server"
	}
	var since *uint64
	if h.Document.Rule.Trigger.Matcher == "polling" {
		// A disabled polling definition need not have installed a hook.
		since = &h.Changed
		view["unsupportedDrivers"] = []string{"agy"}
		n, err := digesthistory.PollingCount(r.ctx, filepath.Dir(s.path), string(team)+"/"+h.ID, string(seat))
		if err != nil {
			return err
		}
		view["wouldBlock"] = n
	}
	view["observedActions"] = nil
	if h.Document.Rule.Trigger.Matcher == "" {
		counts := map[string]int64{}
		_, err = scanRows(r, `SELECT outcome,COUNT(*) FROM digest_rule_events
 WHERE team_id=?1 AND rule_id=?2 AND (?3='' OR seat_id=?3)
 AND outcome IN ('allow','warn','block','digest') AND json_extract(evidence,'$.kind')='hook' AND json_extract(evidence,'$.mode')='observe'
 GROUP BY outcome`, func(row scanner) (struct{}, error) {
			var action string
			var n int64
			err := row.Scan(&action, &n)
			if err == nil {
				counts[action] = n
			}
			return struct{}{}, err
		}, team, h.ID, seat)
		if err != nil {
			return err
		}
		if len(counts) > 0 {
			view["observedActions"] = counts
		}
	}
	ids, err := scanRows(r, `SELECT b.identity_id FROM bindings b
 JOIN launch_observations l ON l.binding_id=b.id AND l.owner_pid=b.launch_owner_pid AND l.owner_start=b.launch_owner_start_identity
 JOIN office_meeting_members m ON m.identity_id=b.identity_id
 WHERE m.room_id=?1 AND (?2='' OR b.identity_id=?2) AND b.runtime_state='running'
 AND l.driver IN ('claude','codex') AND l.created_at_ms < COALESCE(?3,(
 SELECT MIN(changed_ms) FROM digest_rule_revisions WHERE team_id=?1
 AND json_extract(document,'$.rule.trigger.kind')='hook' AND json_extract(document,'$.rule.check.kind')='none'))
 ORDER BY b.identity_id`, scanHookSeat, team, seat, since)
	if err != nil {
		return err
	}
	relaunch := []core.IdentityID{}
	for _, id := range ids {
		v, _ := h.Document.effective(id)
		if unsupported[id] == "" && v.Enabled != nil && *v.Enabled && v.Applies(id) {
			relaunch = append(relaunch, id)
		}
	}
	view["unsupportedSeats"] = unsupported
	view["relaunchSeats"] = relaunch
	return nil
}

func scanHookSeat(row scanner) (core.IdentityID, error) {
	var id core.IdentityID
	err := row.Scan(&id)
	return id, err
}
