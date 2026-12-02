package core

import (
	"reflect"
	"slices"
)

// OrchMaxFocusMs is native mutation.rs valid_focus_window's 30-day bound.
const OrchMaxFocusMs = 30 * RetentionDayMs

// ValidOrchFocusWindow is native orchestration/mutation.rs valid_focus_window.
func ValidOrchFocusWindow(startMs, endMs uint64) bool {
	return startMs > 0 && startMs < endMs && endMs <= MaxJSSafeInteger && endMs-startMs <= OrchMaxFocusMs
}

func orchNotPermitted() *RequestFailure {
	return &RequestFailure{Code: "ORCH_NOT_PERMITTED",
		Message: "Only a person or a lead may do this; the calling agent is not a lead.", Status: 1}
}

// OrchActorPermitted is native write.rs permitted: an attributed actor must be
// an active lead (orchestration_active_leads); none means a person.
func OrchActorPermitted(snapshot OrchSnapshot, actor *IdentityID) error {
	if actor == nil {
		return nil
	}
	if _, active := snapshot.Identities[*actor]; !active || !slices.Contains(snapshot.Leads, *actor) {
		return orchNotPermitted()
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

// finishOrchCandidate is the tail of native changed_snapshot: the bounded
// sizes, then a new revision only when the candidate differs.
func finishOrchCandidate(before, after OrchSnapshot) (OrchSnapshot, error) {
	if len(after.Plans) > OrchMaxPlans || len(after.Focus) > OrchMaxMembers {
		return OrchSnapshot{}, ErrOrchLimit
	}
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
	}
	return reflect.DeepEqual(a, b)
}
