package storage

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestDigestTimerAdmission(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	ctx := t.Context()
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	clock := &requestClock{ms: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()}
	now := uint64(clock.ms)
	svc := NewRequestService(s, clock)
	rev := uint64(0)
	q := core.DigestRuleInput{Team: "core", Id: "morning", IfRevision: &rev, Reason: "test", Rule: &core.DigestRule{
		Trigger: core.DigestRuleTrigger{Kind: "timer", Cron: "0 9 * * *", Zone: "Asia/Tokyo"},
		Output:  core.DigestRuleOutput{Prompt: "Morning report"}, Scope: core.DigestRuleScope{SkipAgentIds: []string{string(bindingOtherID)}},
	}}
	set := func() {
		t.Helper()
		if _, err := s.DigestRules(ctx, "set", q, bindingOwnerID, now); err != nil {
			t.Fatal(err)
		}
		rev++
	}
	set()
	get := func() DigestTimer {
		t.Helper()
		timers, err := s.DigestTimers(ctx, now)
		if err != nil || len(timers) != 1 || timers[0].Seat != bindingOwnerID {
			t.Fatalf("timers %+v %v", timers, err)
		}
		return timers[0]
	}
	if timers, err := s.DigestTimers(ctx, now+60000); err != nil || len(timers) != 0 {
		t.Fatalf("early %+v %v", timers, err)
	}
	if _, err := svc.SendDigestTimer(ctx, get(), 30); err == nil {
		t.Fatal("observe sent")
	}
	q.Rule.Mode = "enforce"
	set()
	timer := get()
	item, err := svc.SendDigestTimer(ctx, timer, 30)
	if err != nil || item.Acceptance != core.DispatchQueued {
		t.Fatalf("dispatch %+v %v", item, err)
	}
	payload, err := svc.ReadDispatchInline(ctx, item.RequestID)
	if err != nil || payload == nil || payload.Message != "Morning report" {
		t.Fatalf("inbox %+v %v", payload, err)
	}
	off := false
	q.Seat = string(bindingOwnerID)
	q.Rule = nil
	q.Enabled = &off
	set()
	if _, err := svc.SendDigestTimer(ctx, timer, 30); err == nil {
		t.Fatal("stale revision sent")
	}
	if timers, err := s.DigestTimers(ctx, now); err != nil || len(timers) != 0 {
		t.Fatalf("disabled %+v %v", timers, err)
	}
}
