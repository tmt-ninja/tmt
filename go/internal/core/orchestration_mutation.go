package core

import (
	"cmp"
	"reflect"
	"slices"
)

// OrchMaxFocusMs is native mutation.rs valid_focus_window's 30-day bound.
const OrchMaxFocusMs = 30 * RetentionDayMs

// ValidOrchFocusWindow is native orchestration/mutation.rs valid_focus_window.
func ValidOrchFocusWindow(startMs, endMs uint64) bool {
	return startMs > 0 && startMs < endMs && endMs <= MaxJSSafeInteger && endMs-startMs <= OrchMaxFocusMs
}

// OrchNotPermitted refuses an agent without a lead's rights.
func OrchNotPermitted() *RequestFailure {
	return &RequestFailure{Code: "ORCH_NOT_PERMITTED",
		Message: "Not changed: only a current lead or the user can do this. One of them runs the same command in their own terminal.", Status: 1}
}

// OrchActorPermitted is native write.rs permitted: an attributed actor must be
// an active lead (orchestration_active_leads); none means a person.
func OrchActorPermitted(snapshot OrchSnapshot, actor *IdentityID) error {
	if actor == nil {
		return nil
	}
	if _, active := snapshot.Identities[*actor]; !active || !slices.Contains(snapshot.Leads, *actor) {
		return OrchNotPermitted()
	}
	return nil
}

// ChangeOrchFocus mirrors the SetFocus and ClearFocus branches of native
// orchestration/mutation.rs::changed_snapshot; a nil window clears.
func ChangeOrchFocus(before OrchSnapshot, id IdentityID, window *OrchTimeSlot) (OrchSnapshot, error) {
	if _, active := before.Identities[id]; !active {
		return OrchSnapshot{}, ErrOrchMember
	}
	after := before
	after.Focus = slices.Clone(before.Focus)
	index := slices.IndexFunc(after.Focus, func(f OrchFocus) bool { return f.IdentityID == id })
	switch {
	case window == nil:
		after.Focus = slices.DeleteFunc(after.Focus, func(f OrchFocus) bool { return f.IdentityID == id })
	case !ValidOrchFocusWindow(window.StartMs, window.EndMs):
		return OrchSnapshot{}, ErrOrchInput
	case index < 0:
		after.Focus = append(after.Focus, OrchFocus{IdentityID: id, Revision: 1, StartMs: window.StartMs, EndMs: window.EndMs})
	case after.Focus[index].StartMs != window.StartMs || after.Focus[index].EndMs != window.EndMs:
		if after.Focus[index].Revision >= MaxJSSafeInteger {
			return OrchSnapshot{}, ErrOrchLimit
		}
		after.Focus[index] = OrchFocus{IdentityID: id, Revision: after.Focus[index].Revision + 1,
			StartMs: window.StartMs, EndMs: window.EndMs}
	}
	return finishOrchCandidate(before, after)
}

// ChangeOrchLeads mirrors native SetLeads: write.rs permitted on the actor,
// then mutation.rs replaces the list with the sorted distinct identities.
func ChangeOrchLeads(before OrchSnapshot, actor *IdentityID, ids []IdentityID) (OrchSnapshot, error) {
	if err := OrchActorPermitted(before, actor); err != nil {
		return OrchSnapshot{}, err
	}
	leads := slices.Clone(ids)
	slices.Sort(leads)
	leads = slices.Compact(leads)
	if len(leads) != len(ids) || len(leads) > OrchMaxMembers {
		return OrchSnapshot{}, ErrOrchInput
	}
	for _, id := range leads {
		if _, active := before.Identities[id]; !active {
			return OrchSnapshot{}, ErrOrchMember
		}
	}
	after := before
	after.Leads = leads
	return finishOrchCandidate(before, after)
}

// ErrOrchConflict is native OrchError::Conflict.
var ErrOrchConflict = &RequestFailure{Code: "ORCH_CONFLICT",
	Message: "Not saved: the settings changed at the same moment, or another plan has this name or priority. Run the command again.", Status: 5}

// ErrOrchPlanNotFound is native OrchError::NotFound.
var ErrOrchPlanNotFound = &RequestFailure{Code: "ORCH_PLAN_NOT_FOUND", Message: "No plan has this name or ID. List them: tmt orch plan ls", Status: 3}

// OrchPlanCollision names the plan field whose value another plan already
// holds. A write refuses with ErrOrchConflict, a read with ErrOrchInput.
func OrchPlanCollision(field string, cause error) error {
	return &OrchInputError{Field: field, Reason: "duplicate", Detail: "is already used by another plan", Cause: cause}
}

func validOrchPlanID(id string) bool {
	return ValidUUID(id) && id != "00000000-0000-0000-0000-000000000000"
}

// AddOrchPlan mirrors native changed_snapshot AddPlan: a new plan at
// revision 1 with an unused ID.
func AddOrchPlan(before OrchSnapshot, plan OrchPlan) (OrchSnapshot, error) {
	if !validOrchPlanID(plan.ID) {
		return OrchSnapshot{}, ErrOrchInput
	}
	if plan.Revision != 1 {
		return OrchSnapshot{}, OrchFieldInvalid("revision", "must be 1 for a new plan")
	}
	if slices.ContainsFunc(before.Plans, func(p OrchPlan) bool { return p.ID == plan.ID }) {
		return OrchSnapshot{}, OrchPlanCollision("id", ErrOrchConflict)
	}
	after := before
	after.Plans = append(slices.Clone(before.Plans), plan)
	return finishOrchCandidate(before, after)
}

// SetOrchPlan mirrors native SetPlan: the candidate carries the revision it
// replaces; a changed plan advances it once.
func SetOrchPlan(before OrchSnapshot, expectedRevision uint64, plan OrchPlan) (OrchSnapshot, error) {
	if plan.Revision != expectedRevision {
		return OrchSnapshot{}, ErrOrchInput
	}
	index := slices.IndexFunc(before.Plans, func(p OrchPlan) bool { return p.ID == plan.ID })
	if index < 0 {
		return OrchSnapshot{}, ErrOrchPlanNotFound
	}
	current := before.Plans[index]
	if current.Revision != expectedRevision {
		return OrchSnapshot{}, ErrOrchConflict
	}
	if reflect.DeepEqual(current, plan) {
		return finishOrchCandidate(before, before)
	}
	if current.Revision >= MaxJSSafeInteger {
		return OrchSnapshot{}, ErrOrchLimit
	}
	after := before
	after.Plans = slices.Clone(before.Plans)
	plan.Revision = current.Revision + 1
	after.Plans[index] = plan
	return finishOrchCandidate(before, after)
}

// RemoveOrchPlan mirrors native RemovePlan at the expected revision.
func RemoveOrchPlan(before OrchSnapshot, id string, expectedRevision uint64) (OrchSnapshot, error) {
	index := slices.IndexFunc(before.Plans, func(p OrchPlan) bool { return p.ID == id })
	if index < 0 {
		return OrchSnapshot{}, ErrOrchPlanNotFound
	}
	if before.Plans[index].Revision != expectedRevision {
		return OrchSnapshot{}, ErrOrchConflict
	}
	after := before
	after.Plans = slices.Delete(slices.Clone(before.Plans), index, index+1)
	return finishOrchCandidate(before, after)
}

// finishOrchCandidate is the tail of native changed_snapshot: the bounded
// sizes, unique plan names and priorities, plans ordered by priority, then a
// new revision only when the candidate differs.
func finishOrchCandidate(before, after OrchSnapshot) (OrchSnapshot, error) {
	if len(after.Plans) > OrchMaxPlans || len(after.Focus) > OrchMaxMembers {
		return OrchSnapshot{}, ErrOrchLimit
	}
	names, priorities := map[string]bool{}, map[int32]bool{}
	for _, plan := range after.Plans {
		if names[plan.Name] {
			return OrchSnapshot{}, OrchPlanCollision("name", ErrOrchConflict)
		}
		if priorities[plan.Priority] {
			return OrchSnapshot{}, OrchPlanCollision("priority", ErrOrchConflict)
		}
		names[plan.Name], priorities[plan.Priority] = true, true
	}
	after.Plans = slices.Clone(after.Plans)
	slices.SortStableFunc(after.Plans, func(a, b OrchPlan) int { return cmp.Compare(a.Priority, b.Priority) })
	if sameOrchSnapshot(before, after) {
		return before, nil
	}
	if before.Revision >= MaxJSSafeInteger {
		return OrchSnapshot{}, ErrOrchLimit
	}
	after.Revision = before.Revision + 1
	return after, nil
}

// sameOrchSnapshot compares like native's derived equality: an empty list
// equals an absent one.
func sameOrchSnapshot(a, b OrchSnapshot) bool {
	for _, s := range []*OrchSnapshot{&a, &b} {
		if len(s.Focus) == 0 {
			s.Focus = nil
		}
		if len(s.Leads) == 0 {
			s.Leads = nil
		}
		if len(s.Plans) == 0 {
			s.Plans = nil
		}
	}
	return reflect.DeepEqual(a, b)
}
