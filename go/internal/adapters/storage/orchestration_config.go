package storage

import (
	"context"
	json "encoding/json/v2"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.OrchConfigWriter = (*Storage)(nil)

func (s *Storage) UpdateOrchestration(ctx context.Context, change func(core.OrchStoredState) (core.OrchSnapshot, error)) (bool, error) {
	changed := false
	err := s.transact(ctx, false, func(r records) error {
		members, err := scanOrchMembers(r, nil)
		if err != nil {
			return err
		}
		before, err := readOrchPolicy(r, orchMemberNames(members))
		if err != nil {
			return err
		}
		after, err := change(core.OrchStoredState{Snapshot: before, IdentityIDs: orchMemberIDs(members)})
		if err != nil || reflect.DeepEqual(before, after) {
			return err
		}
		if before.Revision >= core.MaxJSSafeInteger || after.Revision != before.Revision+1 {
			return errInvalidOrchRow
		}
		// These fields come from their own owners and are evidence, not candidates
		// for configuration publication.
		if !equalOptionalText(before.TimeZone, after.TimeZone) ||
			!reflect.DeepEqual(before.Identities, after.Identities) ||
			before.DigestRevision != after.DigestRevision || before.DigestEnabled != after.DigestEnabled ||
			!reflect.DeepEqual(before.BaseReceiving, after.BaseReceiving) {
			return errInvalidOrchRow
		}
		if err := publishOrchConfig(r, before, after); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed && err == nil, err
}

func publishOrchConfig(r records, before, after core.OrchSnapshot) error {
	if err := publishOrchPlans(r, before.Plans, after.Plans); err != nil {
		return err
	}
	if !reflect.DeepEqual(before.Leads, after.Leads) {
		if _, err := r.exec("DELETE FROM orchestration_leads"); err != nil {
			return err
		}
		for _, id := range after.Leads {
			if _, err := r.exec("INSERT INTO orchestration_leads(identity_id) VALUES(?)", id); err != nil {
				return err
			}
		}
	}
	if !reflect.DeepEqual(before.RouteGrants, after.RouteGrants) {
		if _, err := r.exec("DELETE FROM orchestration_route_grants"); err != nil {
			return err
		}
		for _, grant := range after.RouteGrants {
			if _, err := r.exec("INSERT INTO orchestration_route_grants(from_id,to_id,until_ms,granted_by) VALUES(?,?,?,?)",
				grant.FromID, grant.ToID, grant.UntilMs, grant.GrantedBy); err != nil {
				return err
			}
		}
	}
	if err := publishOrchFocus(r, before.Focus, after.Focus); err != nil {
		return err
	}
	_, err := r.exec(`INSERT INTO orchestration_settings(id,revision,time_zone) VALUES(1,?,?)
  ON CONFLICT(id) DO UPDATE SET revision=excluded.revision`, after.Revision, before.TimeZone)
	return err
}

func indexOrchRows[K comparable, V any](rows []V, key func(V) K) map[K]V {
	index := make(map[K]V, len(rows))
	for _, row := range rows {
		index[key(row)] = row
	}
	return index
}

func publishOrchFocus(r records, before, after []core.OrchFocus) error {
	key := func(f core.OrchFocus) core.IdentityID { return f.IdentityID }
	old := indexOrchRows(before, key)
	next := indexOrchRows(after, key)
	for _, focus := range before {
		if _, keep := next[focus.IdentityID]; !keep {
			if _, err := r.exec("DELETE FROM orchestration_focus WHERE identity_id=?", focus.IdentityID); err != nil {
				return err
			}
		}
	}
	for _, focus := range after {
		if old[focus.IdentityID] == focus {
			continue
		}
		if _, err := r.exec(`INSERT INTO orchestration_focus(identity_id,revision,start_ms,end_ms) VALUES(?,?,?,?)
   ON CONFLICT(identity_id) DO UPDATE SET revision=excluded.revision,start_ms=excluded.start_ms,end_ms=excluded.end_ms`,
			focus.IdentityID, focus.Revision, focus.StartMs, focus.EndMs); err != nil {
			return err
		}
	}
	return nil
}

func publishOrchPlans(r records, before, after []core.OrchPlan) error {
	key := func(p core.OrchPlan) string { return p.ID }
	old := indexOrchRows(before, key)
	next := indexOrchRows(after, key)
	for _, plan := range before {
		if _, keep := next[plan.ID]; !keep {
			if _, err := r.exec("DELETE FROM orchestration_plans WHERE id=?", plan.ID); err != nil {
				return err
			}
		}
	}
	for _, plan := range after {
		prior, existed := old[plan.ID]
		if existed && reflect.DeepEqual(prior, plan) {
			continue
		}
		if err := publishOrchPlan(r, prior, plan); err != nil {
			return err
		}
	}
	return nil
}

func publishOrchPlan(r records, before, plan core.OrchPlan) error {
	doc, err := orchestration.PlanWireDocument(plan)
	if err != nil {
		return err
	}
	schedule, err := json.Marshal(doc.Schedule)
	if err != nil {
		return err
	}
	fields, err := json.Marshal(doc.Fields)
	if err != nil {
		return err
	}
	if _, err := r.exec(`INSERT INTO orchestration_plans(id,name,revision,priority,enabled,schedule,fields) VALUES(?,?,?,?,?,?,?)
  ON CONFLICT(id) DO UPDATE SET name=excluded.name,revision=excluded.revision,priority=excluded.priority,
  enabled=excluded.enabled,schedule=excluded.schedule,fields=excluded.fields`,
		plan.ID, plan.Name, plan.Revision, plan.Priority, plan.Enabled, string(schedule), string(fields)); err != nil {
		return err
	}
	if !reflect.DeepEqual(before.Targets, plan.Targets) {
		if _, err := r.exec("DELETE FROM orchestration_plan_targets WHERE plan_id=?", plan.ID); err != nil {
			return err
		}
		for pos, target := range doc.Targets {
			data, err := json.Marshal(target)
			if err != nil {
				return err
			}
			if _, err := r.exec("INSERT INTO orchestration_plan_targets(plan_id,position,target) VALUES(?,?,?)", plan.ID, pos, string(data)); err != nil {
				return err
			}
		}
	}
	if !reflect.DeepEqual(before.Members, plan.Members) {
		if _, err := r.exec("DELETE FROM orchestration_member_overrides WHERE plan_id=?", plan.ID); err != nil {
			return err
		}
		for _, member := range doc.Members {
			data, err := json.Marshal(member.Fields)
			if err != nil {
				return err
			}
			if _, err := r.exec("INSERT INTO orchestration_member_overrides(plan_id,identity_id,fields) VALUES(?,?,?)",
				plan.ID, member.IdentityID, string(data)); err != nil {
				return err
			}
		}
	}
	return nil
}
