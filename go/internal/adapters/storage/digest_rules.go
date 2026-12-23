package storage

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

type ruleDocument struct {
	Rule      core.DigestRule                     `json:"rule"`
	Overrides map[core.IdentityID]core.DigestRule `json:"overrides"`
	Members   []core.IdentityID                   `json:"members"`
}
type ruleRevision struct {
	ID        string          `json:"id"`
	Revision  uint64          `json:"revision"`
	Actor     core.IdentityID `json:"actor"`
	Changed   uint64          `json:"changedAtMs"`
	Reason    string          `json:"reason"`
	Operation string          `json:"operation"`
	Seat      core.IdentityID `json:"seat"`
	Document  ruleDocument    `json:"document"`
}

func ruleInvalid(msg string) error { return requestFailure("DIGEST_RULE_INVALID", msg, 2) }
func ruleDenied() error {
	return requestFailure("DIGEST_RULE_DENIED", "Use a local personal terminal or a verified team member pane.", 1)
}

var ruleName = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

const ruleColumns = "rule_id,revision,actor_id,changed_ms,reason,operation,seat_id,document"

func scanRule(row scanner) (ruleRevision, error) {
	return scanTeamRule(row, nil)
}

func scanTeamRule(row scanner, team *core.RoomID) (ruleRevision, error) {
	var h ruleRevision
	var raw string
	args := []any{&h.ID, &h.Revision, &h.Actor, &h.Changed, &h.Reason, &h.Operation, &h.Seat, &raw}
	if team != nil {
		args = append(args, team)
	}
	err := row.Scan(args...)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &h.Document, json.RejectUnknownMembers(true))
	}
	return h, err
}

func (d ruleDocument) effective(seat core.IdentityID) (core.DigestRule, map[string]string) {
	v := d.Rule
	src := map[string]string{"enabled": "team", "trigger": "team", "output": "team", "check": "team", "scope": "team", "mode": "team"}
	if patch, ok := d.Overrides[seat]; ok {
		if patch.Enabled != nil {
			v.Enabled = patch.Enabled
			src["enabled"] = "seat"
		}
		if patch.Trigger.N != 0 {
			v.Trigger.N = patch.Trigger.N
			src["trigger.n"] = "seat"
		}
	}
	return v, src
}
func (h ruleRevision) view(seat core.IdentityID) map[string]any {
	v, src := h.Document.effective(seat)
	if v.Retired() {
		v.Enabled = new(false)
	}
	view := map[string]any{"id": h.ID, "revision": h.Revision, "seat": seat, "actor": h.Actor, "changedAtMs": h.Changed, "reason": h.Reason, "operation": h.Operation, "enabled": v.Enabled, "mode": v.Mode, "trigger": v.Trigger, "check": v.Check, "output": v.Output, "scope": v.Scope, "sources": src, "applicable": seat == "" || v.Applies(seat)}
	switch {
	case v.Checked():
		view["inactiveReason"] = "Digest rules no longer run checks. This rule never sends; use a check job (tmt orch job) and delete it."
	case v.Retired():
		view["inactiveReason"] = "The shell matcher was removed. This rule never matches; delete it."
	}
	if v.Name != "" {
		view["name"] = v.Name
	}
	return view
}

func ruleScope(r records, q core.DigestRuleInput, actor core.IdentityID, human bool) (*core.MeetingRoom, core.IdentityID, error) {
	if q.Team == "" {
		return nil, "", ruleInvalid("Name the team.")
	}
	// Ops shows the squad in room squad-NAME as NAME. A room's own ID or name wins.
	var id core.RoomID
	err := r.one(`SELECT room_id FROM office_meeting_rooms WHERE retired=0 AND (room_id=?1 OR name IN (?1,'squad-'||?1))
 ORDER BY room_id=?1 DESC,name=?1 DESC LIMIT 1`, q.Team).Scan(&id)
	if isNoRows(err) {
		return nil, "", requestFailure("DIGEST_RULE_TEAM_NOT_FOUND", fmt.Sprintf("No active team is named '%s'. Run 'tmt room ls' to see team names.", q.Team), 1)
	}
	if err != nil {
		return nil, "", err
	}
	team, err := r.Rooms().FindActive(id)
	if err != nil {
		return nil, "", err
	}
	if team == nil {
		return nil, "", ruleDenied()
	}
	if !human && !slices.Contains(team.MemberIDs, actor) {
		return nil, "", requestFailure("DIGEST_RULE_NOT_MEMBER", "You are not a member of this team, so you cannot use its Digest rules.", 1)
	}
	if q.TeamId != "" && q.TeamId != string(team.ID) {
		return nil, "", ruleInvalid("teamId differs from the selected team.")
	}
	var seat core.IdentityID
	if q.Seat != "" {
		seat = core.IdentityID(q.Seat)
		if !core.ValidUUID(q.Seat) {
			member, err := r.Identities().FindByCanonicalName(strings.ToLower(q.Seat))
			if err != nil {
				return nil, "", err
			}
			if member == nil {
				return nil, "", ruleInvalid("Unknown seat.")
			}
			seat = member.ID
		}
		if !slices.Contains(team.MemberIDs, seat) {
			return nil, "", ruleDenied()
		}
	}
	return team, seat, nil
}

func (s *Storage) DigestRules(ctx context.Context, op string, q core.DigestRuleInput, actor core.IdentityID, now uint64) (any, error) {
	return s.DigestRulesAs(ctx, op, q, RuleActor{ID: actor}, now)
}

// RuleActor is supplied only by the local caller verifier, never decoded from input.
type RuleActor struct {
	ID         core.IdentityID
	LocalHuman bool
	Endpoint   *core.EndpointKey
}

func (s *Storage) DigestRulesAs(ctx context.Context, op string, q core.DigestRuleInput, principal RuleActor, now uint64) (any, error) {
	actor := principal.ID
	write := op == "set" || op == "revert" || op == "delete"
	if q.All && op != "list" && op != "show" {
		return nil, ruleInvalid("Only list and show accept all.")
	}
	if op == "counts" && (q.Seat != "" || q.TeamId == "") {
		return nil, ruleDenied()
	}
	if principal.LocalHuman && (q.Seat != "" || (!write && op != "list" && op != "counts" && op != "show" && op != "history")) {
		return nil, ruleDenied()
	}
	var result any
	var counts []digesthistory.RuleCounts
	err := s.transact(ctx, !write && op != "evaluate", func(r records) error {
		if actor == "" {
			return ruleDenied()
		}
		// Recheck the observed endpoint under the same lock as membership and
		// the revision. Even an unmarked pane can still have a recorded binding.
		if principal.Endpoint != nil {
			b, err := r.Bindings().FindByEndpoint(*principal.Endpoint)
			if err != nil {
				return err
			}
			if principal.LocalHuman {
				if b != nil {
					return ruleDenied()
				}
			} else if b == nil || b.IdentityID != actor {
				return ruleDenied()
			}
		}
		user, err := digestIsUser(r, actor)
		if err != nil {
			return err
		}
		if principal.LocalHuman && !user || !principal.LocalHuman && principal.Endpoint != nil && user {
			return ruleDenied()
		}
		// Only a verified caller learns whether the team exists.
		team, seat, err := ruleScope(r, q, actor, principal.LocalHuman)
		if err != nil {
			return err
		}
		if write && !user {
			var lead bool
			if err := r.one("SELECT EXISTS(SELECT 1 FROM orchestration_leads WHERE identity_id=?)", actor).Scan(&lead); err != nil {
				return err
			}
			if !lead {
				return requestFailure("DIGEST_RULE_DENIED", "Edit from a local personal terminal or a team orchestration lead pane.", 1)
			}
		}
		if op == "effect" && (q.Revision == 0 || seat != "") {
			return ruleInvalid("Effect requires a revision and its recorded scope.")
		}
		if op == "dry-run" && q.Rule == nil {
			return ruleInvalid("Supply a replay rule.")
		}
		// Migration 108 owns these tables. Refuse a changed catalog.
		if _, err := digestTables(r, true); err != nil {
			return err
		}
		if op == "list" || op == "counts" {
			head := currentRuleHead
			if q.All {
				head = latestRuleHead
			}
			rows, err := scanRows(r, "SELECT "+ruleColumns+" FROM digest_rule_revisions h WHERE team_id=?1 AND "+head+" ORDER BY rule_id LIMIT 257", scanRule, team.ID)
			if err != nil {
				return err
			}
			if len(rows) > 256 {
				return ruleInvalid("Too many rules.")
			}
			items := []any{}
			for _, h := range rows {
				if op == "counts" {
					tr := h.Document.Rule.Trigger
					if tr.Kind == "timer" {
						counts = append(counts, digesthistory.RuleCounts{ID: h.ID, Kind: tr.Kind, Revision: h.Revision})
					}
					continue
				}
				items = append(items, h.view(seat))
			}
			result = map[string]any{"items": items}
			return nil
		}
		if !ruleName.MatchString(q.Id) {
			return ruleInvalid("Expected a rule ID.")
		}
		if op == "history" {
			rows, err := scanRows(r, "SELECT "+ruleColumns+" FROM digest_rule_revisions WHERE team_id=? AND rule_id=? ORDER BY revision DESC LIMIT 51", scanRule, team.ID, q.Id)
			if err != nil {
				return err
			}
			items := []any{}
			for i, h := range rows {
				if i >= 50 {
					break
				}
				v := h.view(seat)
				v["changedSeat"] = h.Seat
				if i+1 < len(rows) {
					v["before"] = rows[i+1].view(seat)
				}
				items = append(items, v)
			}
			result = map[string]any{"items": items, "more": len(rows) > 50}
			return nil
		}
		rev := uint64(0)
		if op == "effect" {
			rev = q.Revision
		}
		h, err := scanRule(r.one("SELECT "+ruleColumns+" FROM digest_rule_revisions WHERE team_id=?1 AND rule_id=?2 AND (?3=0 OR revision=?3) ORDER BY revision DESC LIMIT 1", team.ID, q.Id, rev))
		if isNoRows(err) {
			if op != "set" && op != "dry-run" {
				return requestFailure("DIGEST_RULE_NOT_FOUND", "Unknown rule or revision.", 1)
			}
			h = ruleRevision{ID: q.Id}
		} else if err != nil {
			return err
		}
		if h.Operation == "delete" && !(op == "show" && q.All) && op != "effect" {
			return requestFailure("DIGEST_RULE_NOT_FOUND", "Deleted rule. Create a new ID.", 1)
		}
		switch op {
		case "show":
			view := h.view(seat)
			if h.Document.Rule.Trigger.Mode == "compact" {
				view["unsupportedDrivers"] = []string{"agy", "gemini", "pi"}
			}
			if h.Document.Rule.Trigger.Kind == "discipline" && h.Document.Rule.Trigger.Mode == "passive" {
				view["countScope"] = "seat_checklist_messages"
				view["countsDirectTyping"] = false
				if seat != "" {
					n, err := settledMessages(r, seat)
					if err != nil {
						return err
					}
					view["settledMessages"] = n
				}
			}
			if h.Document.Rule.Trigger.Kind == "hook" && h.Document.Rule.Check.Kind == "none" {
				if err := s.hookRuleStatus(r, team.ID, h, seat, view); err != nil {
					return err
				}
			}
			result = view
			return nil
		case "evaluate", "effect", "dry-run":
			result, err = ruleEvidence(r, team, seat, actor, h, op, q, now)
			return err
		case "set", "revert", "delete":
		default:
			return ruleInvalid("Unknown rule operation.")
		}
		if q.IfRevision == nil || *q.IfRevision != h.Revision {
			return requestFailure("DIGEST_RULE_CONFLICT", "Read the current revision before changing this rule.", 5)
		}
		if strings.TrimSpace(q.Reason) == "" || len(q.Reason) > 512 {
			return ruleInvalid("Supply a nonempty reason of at most 512 bytes.")
		}
		before := h.view(seat)
		old := ruleFingerprint(h.Document)
		if err := updateDefinition(&h, team, seat, op, q, now); err != nil {
			return err
		}
		if op != "delete" && h.Revision > 0 && ruleFingerprint(h.Document) == old {
			before["changed"] = false
			result = before
			return nil
		}
		h.Revision++
		h.Operation = op
		h.Seat = seat
		h.Actor = actor
		h.Changed = now
		h.Reason = q.Reason
		raw, err := json.Marshal(h.Document)
		if err != nil {
			return err
		}
		if len(raw) > 32768 {
			return ruleInvalid("Rule exceeds 32 KiB.")
		}
		result = h.view(seat)
		if q.DryRun {
			result.(map[string]any)["dryRun"] = true
			if h.Revision > 1 {
				result.(map[string]any)["before"] = before
			}
			return nil
		}
		_, err = r.exec("INSERT INTO digest_rule_revisions(team_id,"+ruleColumns+") VALUES(?,?,?,?,?,?,?,?,?)", team.ID, h.ID, h.Revision, actor, now, q.Reason, op, seat, string(raw))
		return err
	})
	// Release the Core transaction before opening the private history store.
	if err == nil && op == "counts" {
		return digesthistory.ReadRuleCounts(ctx, filepath.Dir(s.path), q.TeamId, counts, now)
	}
	return result, err
}

func validRule(v *core.DigestRule, now uint64) error {
	if v.Checked() {
		return ruleInvalid("Digest rules no longer run checks. Use a check job: tmt orch job add.")
	}
	if !v.Normalize() {
		return ruleInvalid("Invalid trigger, check, output or scope.")
	}
	if v.Trigger.Cron != "" {
		if _, err := jobcalendar.Parse(jobcalendar.Cron(v.Trigger.Cron), v.Trigger.Zone, int64(now)); err != nil {
			return ruleInvalid("Invalid cron expression or time zone.")
		}
	}
	return nil
}
func updateDefinition(h *ruleRevision, team *core.MeetingRoom, seat core.IdentityID, op string, q core.DigestRuleInput, now uint64) error {
	if op == "delete" {
		if seat != "" || q.Mode != "" || q.Rule != nil || q.Enabled != nil {
			return ruleInvalid("Delete the whole rule by ID without a replacement.")
		}
		return nil
	}
	d := &h.Document
	d.Members = team.MemberIDs
	if d.Overrides == nil {
		d.Overrides = map[core.IdentityID]core.DigestRule{}
	}
	if op == "revert" {
		if q.Mode != "" || q.Rule != nil || q.Enabled != nil {
			return ruleInvalid("Revert accepts no replacement.")
		}
		if seat != "" {
			if _, ok := d.Overrides[seat]; !ok {
				return ruleInvalid("No seat override.")
			}
			delete(d.Overrides, seat)
		} else {
			off := false
			d.Rule.Enabled = &off
			if d.Rule.Trigger.Mode != "compact" {
				d.Rule.Mode = "observe"
			}
		}
		return nil
	}
	if q.Rule == nil && q.Enabled == nil && q.Mode == "" {
		return ruleInvalid("Supply a rule, mode or enabled value.")
	}
	if seat != "" {
		if h.Revision == 0 || !d.Rule.Applies(seat) || q.Mode != "" {
			return ruleInvalid("Seat cannot expand scope or change mode.")
		}
		patch := d.Overrides[seat]
		if q.Rule != nil {
			patch = *q.Rule
			rest := patch
			rest.Enabled = nil
			rest.Trigger.N = 0
			if rest.Name != "" || rest.Trigger != (core.DigestRuleTrigger{}) || rest.Mode != "" || rest.Output != (core.DigestRuleOutput{}) || rest.Check.Kind != "" || rest.Check.Body != "" || rest.Check.Model != "" || rest.Check.Fields != nil || rest.Check.TimeoutMs != 0 || rest.Scope.Seats != nil || rest.Scope.SkipAgentIds != nil {
				return ruleInvalid("Only enabled and trigger.n can be overridden.")
			}
		}
		if q.Enabled != nil {
			patch.Enabled = q.Enabled
		}
		if patch.Enabled != nil && *patch.Enabled {
			if !*d.Rule.Enabled {
				return ruleDenied()
			}
			patch.Enabled = nil
		}
		d.Overrides[seat] = patch
	} else {
		if q.Rule != nil {
			d.Rule = *q.Rule
		}
		if q.Mode != "" {
			d.Rule.Mode = q.Mode
		}
		if q.Enabled != nil {
			d.Rule.Enabled = q.Enabled
		}
	}
	if err := validRule(&d.Rule, now); err != nil {
		return err
	}
	for _, id := range d.Rule.Scope.Seats {
		if id != "*" && !slices.Contains(team.MemberIDs, core.IdentityID(id)) {
			return ruleInvalid("Seat outside team.")
		}
	}
	for id := range d.Overrides {
		if !d.Rule.Applies(id) {
			delete(d.Overrides, id)
			continue
		}
		v, _ := d.effective(id)
		if err := validRule(&v, now); err != nil {
			return err
		}
	}
	return nil
}

const currentRuleHead = latestRuleHead + " AND h.operation<>'delete'"
const latestRuleHead = "revision=(SELECT MAX(revision) FROM digest_rule_revisions WHERE team_id=h.team_id AND rule_id=h.rule_id)"
