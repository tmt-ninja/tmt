package storage

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestDigestRuleRevisionObserveReplay(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	ctx := t.Context()
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	rev := uint64(0)
	q := core.DigestRuleInput{Team: "core", Id: "checks", IfRevision: &rev, Reason: "CI already watched", Rule: &core.DigestRule{
		Trigger: core.DigestRuleTrigger{Kind: "hook", Tool: "shell", Pattern: "^gh pr checks"},
		Check:   core.DigestRuleCheck{Kind: "script", Body: "check"},
		Output:  core.DigestRuleOutput{Action: "block", Message: "Use notifier."},
		Scope:   core.DigestRuleScope{SkipAgentIds: []string{string(bindingOtherID)}},
	}}
	call := func(op string, input core.DigestRuleInput, actor core.IdentityID, wants ...string) {
		t.Helper()
		data, err := s.DigestRules(ctx, op, input, actor, 1000000+rev)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(encoded), want) {
				t.Fatalf("%s: want %s in %s", op, want, encoded)
			}
		}
	}
	if _, err := s.DigestRules(ctx, "set", q, holdPolicyOwner, 1000000); err == nil {
		t.Fatal("outsider admitted")
	}
	if _, err := s.DigestRules(ctx, "set", q, bindingOtherID, 1000000); err == nil {
		t.Fatal("member edited team rule")
	}
	assertTables := func(want bool) {
		t.Helper()
		if err := s.transact(ctx, true, func(r records) error {
			present, err := digestTables(r, false)
			if present != want {
				t.Fatalf("optional tables present=%t, want %t", present, want)
			}
			var version int
			if err == nil {
				err = r.one("SELECT MAX(version) FROM _migrations").Scan(&version)
			}
			if version != SchemaVersion {
				t.Fatalf("changed shared ledger version: %d", version)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertTables(false)
	call("list", q, bindingOwnerID, `"items":[]`)
	q.SinceMs = 60000
	call("dry-run", q, bindingOwnerID, `"coverage":"unknown"`, "no_history")
	if _, err := s.DigestRhythm(ctx, []core.IdentityID{bindingOwnerID}, 0, 1000000); err != nil {
		t.Fatal(err)
	}
	q.DryRun = true
	call("set", q, bindingOwnerID, `"mode":"observe"`)
	assertTables(false)
	q.DryRun = false
	call("set", q, bindingOwnerID, `"revision":1`)
	assertTables(true)
	if _, err := s.DigestRules(ctx, "set", q, bindingOwnerID, 1000000); err == nil {
		t.Fatal("stale write")
	}
	rev++
	call("set", q, bindingOwnerID, `"revision":1`, `"changed":false`)
	yes := true
	e := core.DigestRuleInput{Team: q.Team, Id: q.Id, IfRevision: &rev, Event: &core.DigestRuleEvent{Kind: "hook", Id: "a", Tool: "shell", Command: "gh pr checks 1", Match: &yes}}
	call("evaluate", e, bindingOtherID, `"reason":"inactive"`)
	call("evaluate", e, bindingOwnerID, `"wouldAct":"block"`, `"action":"allow"`)
	call("evaluate", e, bindingOwnerID, `"reason":"duplicate"`)
	q.SinceMs = 1000
	call("dry-run", q, bindingOwnerID, `"matched":1`)
	q.Rule.Check.Body = "different"
	call("dry-run", q, bindingOwnerID, `"unknown":1`, "check_evidence_missing")
	q.Rule = nil
	q.Mode = "enforce"
	call("set", q, bindingOwnerID, `"revision":2`)
	rev++
	e.Event.Id = "b"
	call("evaluate", e, bindingOwnerID, `"action":"block"`)
	q.Rule = &core.DigestRule{Trigger: core.DigestRuleTrigger{Kind: "hook", Tool: "shell"}, Output: core.DigestRuleOutput{Action: "warn", Message: "Use a watch."}}
	call("set", q, bindingOwnerID, `"revision":3`)
	rev++
	e.Event.Id = "warn"
	call("evaluate", e, bindingOwnerID, `"action":"warn"`)
	q.Rule = nil
	q.Mode = ""
	call("revert", q, bindingOwnerID, `"enabled":false`)
	call("history", q, bindingOwnerID, "CI already watched", string(bindingOwnerID), `"revision":4`)
	q.WindowMs = 60000
	q.Revision = 2
	call("effect", q, bindingOwnerID, `"coverage":"partial"`)
	rhythm, err := s.DigestRhythm(ctx, []core.IdentityID{bindingOwnerID}, 0, 2000000)
	if err != nil {
		t.Fatal(err)
	}
	if v := rhythm[bindingOwnerID]; v.HookHits["warn"] != 1 || v.HookHits["block"] != 1 || v.WouldAct["block"] != 1 {
		t.Fatalf("counts %+v", v)
	}
}

func TestDigestPriorityQuotaAndLow(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	s := holdStorageFixture(t)
	clock := &requestClock{ms: 21000}
	svc := NewRequestService(s, clock)
	send := func(i int, priority string) core.PreparedRequest {
		t.Helper()
		in := optIntoRequestHold(holdRequest())
		in.RequestID = core.RequestID(fmt.Sprintf("req_020b1600-4d94-4f36-91e0-%012d", i))
		in.AttemptID = core.AttemptID(fmt.Sprintf("020b1600-4d94-4f36-91e0-%012d", i))
		in.DeliveryPolicy.Priority = priority
		if priority == "low" {
			in.Wait = false
			in.Kind = core.RequestKindAnnouncement
			in.DeliveryPolicy.LowIntervalMs = 600000
		}
		p, err := svc.Enqueue(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	low := send(1, "low")
	if low.Receipt != "" || low.DigestUntilMs == nil || *low.DigestUntilMs != 600000 {
		t.Fatalf("low %+v", low)
	}
	for i := 2; i <= 5; i++ {
		p := send(i, "urgent")
		if (i < 5) != (p.Priority == "urgent") {
			t.Fatalf("attempt %d %+v", i, p)
		}
	}
	if _, err := s.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 24000}); err != nil {
		t.Fatal(err)
	}
	for _, op := range []core.DigestOpportunity{core.DigestOpportunityTurnBoundary, core.DigestOpportunityIdle} {
		page, err := s.ClaimableItems(ctx, core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: op, Limit: 20, NowMs: 25000})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.RequestID == low.RequestID {
				t.Fatal("early low delivery")
			}
		}
	}
	page, err := s.ClaimableItems(ctx, core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityIdle, Limit: 20, NowMs: 600000})
	if err != nil || len(page.Items) == 0 || page.Items[0].RequestID != low.RequestID || page.Items[0].Reply != nil {
		t.Fatalf("due low %+v %v", page, err)
	}
	editResumeFixture(t, s, "INSERT INTO wake_turns(identity_id,started_ms,ended_ms,measured,input_tokens,output_tokens,cached_input_tokens) VALUES (?,22000,24000,1,100,2,80)", bindingOwnerID)
	editResumeFixture(t, s, "INSERT INTO request_turns(request_id,started_ms,ended_ms) SELECT request_id,22000,24000 FROM digest_priorities")
	summary, err := s.DigestRhythm(ctx, []core.IdentityID{bindingOwnerID}, 20000, 26000)
	if err != nil {
		t.Fatal(err)
	}
	row := summary[bindingOwnerID]
	if len(row.Wakes) != 1 || row.Wakes[0].Count != 1 || row.Unknown != 1 || row.NoWork != 0 || len(row.Purposes) != 3 {
		t.Fatalf("mixed batch: %+v", row)
	}
	clock.ms += 3600000
	if p := send(6, "urgent"); p.Priority != "urgent" {
		t.Fatal("old grants still active")
	}
}

func TestDigestTimerSkipsAndDeduplicatesMinute(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	rev := uint64(0)
	q := core.DigestRuleInput{Team: "core", Id: "timer", IfRevision: &rev, Reason: "Skip unchanged reports", Rule: &core.DigestRule{
		Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "timer", Cron: "* * * * *"}, Check: core.DigestRuleCheck{Kind: "script", Body: "check"}, Output: core.DigestRuleOutput{Prompt: "Send report."}}}
	if _, err := s.DigestRules(t.Context(), "set", q, bindingOwnerID, 1700000000000); err != nil {
		t.Fatal(err)
	}
	rev++
	changed := false
	input := core.DigestRuleInput{Team: "core", Id: q.Id, IfRevision: &rev}
	for i, want := range []string{`"reason":"skip"`, `"reason":"duplicate"`, `"includeStdout":true`} {
		changed = i == 2
		input.Event = &core.DigestRuleEvent{Kind: "timer", Id: fmt.Sprint(i), Match: &changed}
		result, err := s.DigestRules(t.Context(), "evaluate", input, bindingOwnerID, 1700000000000+uint64(i/2)*60000)
		encoded, _ := json.Marshal(result)
		if err != nil || !strings.Contains(string(encoded), want) {
			t.Fatalf("%d %s %v", i, encoded, err)
		}
	}
	rows, err := s.DigestRhythm(t.Context(), []core.IdentityID{bindingOwnerID}, 1700000000000, 1700000100000)
	if err != nil || rows[bindingOwnerID].TimerRuns != 2 || rows[bindingOwnerID].Skips != 1 {
		t.Fatalf("timer %+v %v", rows, err)
	}
}

func TestDigestRejectsIncompatibleStorage(t *testing.T) {
	for name, change := range map[string]string{
		"same named table":  "ALTER TABLE digest_priorities ADD COLUMN draft TEXT",
		"different index":   "DROP INDEX digest_rule_events_window; CREATE INDEX digest_rule_events_window ON digest_rule_events(event_id)",
		"missing trigger":   "DROP TRIGGER digest_rule_events_advances_change_cursor_on_update",
		"different trigger": "DROP TRIGGER digest_rule_revisions_advances_change_cursor_on_insert; CREATE TRIGGER digest_rule_revisions_advances_change_cursor_on_insert AFTER INSERT ON digest_rule_revisions BEGIN SELECT 1; END",
		"extra trigger":     "CREATE TRIGGER draft AFTER INSERT ON digest_priorities BEGIN SELECT 1; END",
	} {
		t.Run(name, func(t *testing.T) {
			parallelStorageFixture(t)
			s := bindingFixture(t)
			putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID}})
			editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
			editResumeFixture(t, s, digestSchemaV1)
			editResumeFixture(t, s, change)
			snapshot := func() [3]int64 {
				t.Helper()
				var v [3]int64
				if err := s.db.QueryRowContext(t.Context(), "SELECT (SELECT COUNT(*) FROM digest_rule_revisions),value,(SELECT schema_version FROM pragma_schema_version) FROM change_cursor WHERE id=1").Scan(&v[0], &v[1], &v[2]); err != nil {
					t.Fatal(err)
				}
				return v
			}
			before := snapshot()
			rev := uint64(0)
			q := core.DigestRuleInput{Team: "core", Id: "notify", Reason: "test incompatible storage", IfRevision: &rev, Rule: &core.DigestRule{
				Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "passive"}, Output: core.DigestRuleOutput{Prompt: "Use notifications."}}}
			_, err := s.DigestRules(t.Context(), "set", q, bindingOwnerID, 1000000)
			var failure *core.RequestFailure
			if !errors.As(err, &failure) || failure.Code != "DIGEST_STORAGE_INCOMPATIBLE" {
				t.Fatalf("expected incompatible storage, got %v", err)
			}
			if after := snapshot(); after != before {
				t.Fatalf("changed storage: %v -> %v", before, after)
			}
		})
	}
}
