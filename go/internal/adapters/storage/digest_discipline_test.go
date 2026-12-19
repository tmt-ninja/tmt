package storage

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func assertDisciplineCount(t *testing.T, s *Storage, want int) {
	t.Helper()
	var got int
	err := s.db.QueryRowContext(t.Context(), "SELECT COALESCE((SELECT settled_messages FROM digest_counters WHERE identity_id=?),0)", bindingOwnerID).Scan(&got)
	if err != nil || got != want {
		t.Fatalf("settled messages=%d want %d: %v", got, want, err)
	}
}

func TestDisciplineCrossing(t *testing.T) {
	ctx := t.Context()
	s := bindingFixture(t)
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "rules", MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	editResumeFixture(t, s, "INSERT INTO digest_counters(identity_id,settled_messages) VALUES (?,4)", bindingOwnerID)
	for _, id := range []string{"z", "a", "observe", "0disabled", "0skipped", "0script"} {
		mode := "enforce"
		if id == "observe" {
			mode = "observe"
		}
		rule := core.DigestRule{Mode: mode, Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "passive", N: 5}, Output: core.DigestRuleOutput{Prompt: "Reminder " + id}}
		switch id {
		case "0disabled":
			rule.Enabled = new(false)
		case "0skipped":
			rule.Scope.SkipAgentIds = []string{string(bindingOwnerID)}
		case "0script":
			rule.Check = core.DigestRuleCheck{Kind: "script", Body: "never"}
		}
		if _, err := s.DigestRules(ctx, "set", core.DigestRuleInput{Team: "rules", Id: id, Rule: &rule, IfRevision: new(uint64), Reason: "test"}, bindingOwnerID, 9000); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		seedDigestRequest(t, s, uint64(i+1), false)
	}
	q := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, Kind: core.DigestProjectionFull, Opportunity: core.DigestOpportunityIdle, NowMs: 11000}
	b, err := s.Claim(ctx, q)
	if err != nil || b == nil || b.Reminder != "Reminder a" {
		t.Fatal(b, err)
	}
	assertDisciplineCount(t, s, 4)
	changed, err := s.Settle(ctx, core.DigestSettlement{IdentityID: b.IdentityID, ChecklistID: b.ID, AttemptToken: b.AttemptToken, Outcome: core.DigestStateDelivered, NowMs: 12000, ReminderResult: "no_space"})
	if err != nil || !changed {
		t.Fatal(err)
	}
	assertDisciplineCount(t, s, 7)
	page, err := s.ReadHistory(ctx, core.DigestChecklistQuery{IdentityID: b.IdentityID, ChecklistID: &b.ID, NowMs: 12500, Limit: 10})
	if err != nil || len(page.Checklists) != 1 {
		t.Fatal(page, err)
	}
	d := page.Checklists[0].Discipline
	prefix := string(testRoomID) + "/"
	if d == nil || d.Selected != prefix+"a" || d.Result != "no_space" || len(d.Skipped) != 1 || d.Skipped[0] != prefix+"z" || len(d.Observed) != 1 || d.Observed[0] != prefix+"observe" {
		t.Fatalf("history %+v", d)
	}
}

func TestDisciplineRuleEdit(t *testing.T) {
	s, seat, seed := DisciplineFixture(t, true)
	ctx := t.Context()
	editResumeFixture(t, s, "INSERT INTO digest_counters(identity_id,settled_messages) VALUES (?,7)", seat)
	q := core.DigestRuleInput{Team: "rules", Id: "remind", Seat: string(seat), Reason: "cadence", IfRevision: new(uint64(1)), Rule: &core.DigestRule{Trigger: core.DigestRuleTrigger{N: 3}}}
	if _, err := s.DigestRules(ctx, "set", q, seat, 10000); err != nil {
		t.Fatal(err)
	}
	result, err := s.DigestRules(ctx, "show", core.DigestRuleInput{Team: "rules", Id: "remind", Seat: string(seat)}, seat, 10100)
	if err != nil || result.(map[string]any)["settledMessages"] != uint64(7) {
		t.Fatal(result, err)
	}
	seed(1)
	claim := core.DigestClaim{IdentityID: seat, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, Kind: core.DigestProjectionFull, Opportunity: core.DigestOpportunityIdle, NowMs: 11000}
	b, err := s.Claim(ctx, claim)
	if err != nil || b == nil || b.Reminder != "" {
		t.Fatal(b, err)
	}
	if _, err := s.Settle(ctx, core.DigestSettlement{IdentityID: seat, ChecklistID: b.ID, AttemptToken: b.AttemptToken, Outcome: core.DigestStateDefinitelyUnsent, NowMs: 11100}); err != nil {
		t.Fatal(err)
	}
	assertDisciplineCount(t, s, 7)
	seed(2)
	claim.ChecklistID, claim.AttemptToken, claim.NowMs = digestTestNext, digestTestNextToken, 12000
	b, err = s.Claim(ctx, claim)
	if err != nil || b == nil || b.Reminder != "Check the issue." {
		t.Fatal(b, err)
	}
	// A rollback after the claim transition cannot spend part of the count.
	editResumeFixture(t, s, `CREATE TRIGGER fail_count BEFORE UPDATE OF settled_messages ON digest_counters BEGIN SELECT RAISE(ABORT,'rollback'); END`)
	finish := core.DigestSettlement{IdentityID: seat, ChecklistID: b.ID, AttemptToken: b.AttemptToken, Outcome: core.DigestStateUncertain, NowMs: 12100}
	if changed, err := s.Settle(ctx, finish); err == nil || changed {
		t.Fatal(changed, err)
	}
	assertDisciplineCount(t, s, 7)
	editResumeFixture(t, s, "DROP TRIGGER fail_count")
	if changed, err := s.Settle(ctx, finish); err != nil || !changed {
		t.Fatal(changed, err)
	}
	assertDisciplineCount(t, s, 9)
}

// DisciplineFixture provides real storage to the external renderer test.
func DisciplineFixture(t *testing.T, enabled bool) (*Storage, core.IdentityID, func(uint64)) {
	ctx := t.Context()
	s := bindingFixture(t)
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "rules", MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	if enabled {
		editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
		rule := core.DigestRule{Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "passive", N: 1}, Output: core.DigestRuleOutput{Prompt: "Check the issue."}}
		if _, err := s.DigestRules(ctx, "set", core.DigestRuleInput{Team: "rules", Id: "remind", Rule: &rule, IfRevision: new(uint64), Reason: "test"}, bindingOwnerID, 9000); err != nil {
			t.Fatal(err)
		}
	}

	return s, bindingOwnerID, func(n uint64) { seedDigestRequest(t, s, n, false) }
}

func TestDisciplineSettlementRace(t *testing.T) {
	for _, path := range []string{"stop", "idle", "idle-race", "stop-race"} {
		t.Run(path, func(t *testing.T) {
			s := bindingFixture(t)
			ctx := t.Context()
			seedDigestRequest(t, s, 1, false)
			seedDigestRequest(t, s, 2, false)
			q := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, Kind: core.DigestProjectionFull, Opportunity: core.DigestOpportunityIdle, NowMs: 11000}
			if path == "stop" || path == "stop-race" {
				q.Opportunity = core.DigestOpportunityTurnBoundary
			}
			batch, err := s.Claim(ctx, q)
			if err != nil || batch == nil {
				t.Fatal(batch, err)
			}
			assertDisciplineCount(t, s, 0)
			late := core.DigestSettlement{IdentityID: q.IdentityID, ChecklistID: q.ChecklistID, AttemptToken: q.AttemptToken, Outcome: core.DigestStateDelivered, NowMs: q.NowMs + staleIdleClaimMs}
			reap := func() error {
				if q.Opportunity == core.DigestOpportunityIdle {
					_, err := s.SettleStalledIdle(ctx, q.IdentityID, late.NowMs)
					return err
				}
				next := q
				next.NowMs, next.ChecklistID, next.AttemptToken = late.NowMs, digestTestNext, digestTestNextToken
				_, err := s.Claim(ctx, next)
				return err
			}
			start := make(chan struct{})
			done := make(chan error, 1)
			go func() { <-start; done <- reap() }()
			race := path == "idle-race" || path == "stop-race"
			close(start)
			if !race {
				err = <-done
			}
			_, settleErr := s.Settle(ctx, late)
			if race {
				err = <-done
			}
			var failure *core.RequestFailure
			if err != nil || settleErr != nil && (!errors.As(settleErr, &failure) || failure.Code != "DIGEST_STATE_INVALID") {
				t.Fatal(err, settleErr)
			}
			var state string
			if err := s.db.QueryRowContext(ctx, "SELECT state FROM focus_checklists WHERE id=?", q.ChecklistID).Scan(&state); err != nil || state != "uncertain" && state != "delivered" {
				t.Fatal(state, err)
			}
			if !race && state != "uncertain" {
				t.Fatal("reaper did not win")
			}
			assertDisciplineCount(t, s, 2)
		})
	}
}
