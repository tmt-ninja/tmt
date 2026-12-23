package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestClockNeeded(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	check := func(step string, want bool) {
		t.Helper()
		if got, err := s.ClockNeeded(t.Context()); err != nil || got != want {
			t.Fatalf("%s: needed = %t, %v; want %t", step, got, err, want)
		}
	}
	check("empty store", false)

	editResumeFixture(t, s, `INSERT INTO orchestration_jobs(id,revision,owner_id,message,schedule)
 VALUES ('10000000-0000-4000-8000-000000000001',1,?,'body','{"kind":"every","every_ms":60000}')`, bindingOwnerID)
	check("job", true)
	editResumeFixture(t, s, "UPDATE orchestration_jobs SET pause_by='tester',pause_ms=1")
	check("paused job", false)
	editResumeFixture(t, s, "UPDATE orchestration_jobs SET pause_by=NULL,pause_ms=NULL,removed=1")
	check("removed job", false)

	receiving := core.DigestReceivingWrite{Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingAuto}}
	revision, err := s.SyncReceiving(t.Context(), receiving)
	if err != nil {
		t.Fatal(err)
	}
	check("Digest on", true)
	receiving.Enabled, receiving.ExpectedRevision = false, revision
	if _, err := s.SyncReceiving(t.Context(), receiving); err != nil {
		t.Fatal(err)
	}
	check("Digest off", false)

	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	none, first := uint64(0), uint64(1)
	rule := core.DigestRuleInput{Team: "core", Id: "morning", IfRevision: &none, Reason: "test", Rule: &core.DigestRule{
		Trigger: core.DigestRuleTrigger{Kind: "timer", Cron: "0 9 * * *", Zone: "Asia/Tokyo"},
		Output:  core.DigestRuleOutput{Prompt: "Morning report"},
	}}
	if _, err := s.DigestRules(t.Context(), "set", rule, bindingOwnerID, 1_767_225_600_000); err != nil {
		t.Fatal(err)
	}
	check("timer rule", true)
	rule.IfRevision, rule.Rule = &first, nil
	if _, err := s.DigestRules(t.Context(), "delete", rule, bindingOwnerID, 1_767_225_600_001); err != nil {
		t.Fatal(err)
	}
	check("deleted timer rule", false)
}
