package core

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

const (
	orchMutationSeat  IdentityID = "10000000-0000-4000-8000-000000000001"
	orchMutationOther IdentityID = "10000000-0000-4000-8000-000000000002"
)

func orchMutationSnapshot() OrchSnapshot {
	return OrchSnapshot{Identities: map[IdentityID]Name{orchMutationSeat: "seat-1"}}
}

// Native mutation/tests.rs focus_is_bounded_and_clear_is_explicit_without_rewriting_plans.
func TestOrchFocusIsBoundedAndClearIsExplicitLikeNative(t *testing.T) {
	original := orchMutationSnapshot()
	window := &OrchTimeSlot{StartMs: 1_000, EndMs: 61_000}
	focused, err := ChangeOrchFocus(original, orchMutationSeat, window)
	if err != nil || len(focused.Focus) != 1 || focused.Focus[0].Revision != 1 || focused.Revision != 1 {
		t.Fatalf("focused = %+v, %v", focused, err)
	}
	if again, err := ChangeOrchFocus(focused, orchMutationSeat, window); err != nil || !reflect.DeepEqual(again, focused) {
		t.Fatalf("repeated focus = %+v, %v", again, err)
	}
	cleared, err := ChangeOrchFocus(focused, orchMutationSeat, nil)
	if err != nil || len(cleared.Focus) != 0 || cleared.Revision != 2 {
		t.Fatalf("cleared = %+v, %v", cleared, err)
	}
	if again, err := ChangeOrchFocus(cleared, orchMutationSeat, nil); err != nil || again.Revision != 2 {
		t.Fatalf("repeated clear = %+v, %v", again, err)
	}
	for _, tc := range []struct {
		id         IdentityID
		start, end uint64
	}{{orchMutationSeat, 0, 1}, {orchMutationSeat, 1, 1}, {orchMutationSeat, 2, 1},
		{orchMutationSeat, 1, OrchMaxFocusMs + 2}, {"missing", 1, 2}} {
		if _, err := ChangeOrchFocus(original, tc.id, &OrchTimeSlot{StartMs: tc.start, EndMs: tc.end}); err == nil {
			t.Fatalf("focus %+v was accepted", tc)
		}
	}
	if !reflect.DeepEqual(original, orchMutationSnapshot()) {
		t.Fatalf("original changed: %+v", original)
	}
}

// Native mutation/tests.rs leads_and_route_grants_are_candidates_that_refuse_unknown_members
// (the leads half) and write.rs permitted.
func TestOrchLeadsAreCanonicalAndRefuseUnknownMembersLikeNative(t *testing.T) {
	original := orchMutationSnapshot()
	original.Identities[orchMutationOther] = "seat-2"
	led, err := ChangeOrchLeads(original, nil, []IdentityID{orchMutationOther, orchMutationSeat})
	if err != nil || !slices.Equal(led.Leads, []IdentityID{orchMutationSeat, orchMutationOther}) || led.Revision != 1 {
		t.Fatalf("led = %+v, %v", led, err)
	}
	if again, err := ChangeOrchLeads(led, nil, []IdentityID{orchMutationOther, orchMutationSeat}); err != nil || again.Revision != 1 {
		t.Fatalf("no-op leads = %+v, %v", again, err)
	}
	for ids, want := range map[IdentityID]error{orchMutationSeat: ErrOrchInput, "missing": ErrOrchMember} {
		list := []IdentityID{ids}
		if ids == orchMutationSeat {
			list = append(list, orchMutationSeat)
		}
		if _, err := ChangeOrchLeads(original, nil, list); !errors.Is(err, want) {
			t.Fatalf("leads %v = %v, want %v", list, err, want)
		}
	}
	other := orchMutationOther
	var refusal *RequestFailure
	if _, err := ChangeOrchLeads(original, &other, []IdentityID{other}); !errors.As(err, &refusal) || refusal.Code != "ORCH_NOT_PERMITTED" {
		t.Fatalf("a non-lead made itself a lead: %v", err)
	}
	if cleared, err := ChangeOrchLeads(led, &other, []IdentityID{}); err != nil || len(cleared.Leads) != 0 || cleared.Revision != 2 {
		t.Fatalf("lead cleared leads = %+v, %v", cleared, err)
	}
}
