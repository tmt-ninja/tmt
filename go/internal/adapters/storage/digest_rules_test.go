package storage

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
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
	assertTables := func(wantRevisions int) {
		t.Helper()
		if err := s.transact(ctx, true, func(r records) error {
			present, err := digestTables(r, false)
			if err != nil {
				return err
			}
			if !present {
				t.Fatal("missing migrated Digest tables")
			}
			var revisions int
			if err := r.one("SELECT count(*) FROM digest_rule_revisions").Scan(&revisions); err != nil {
				return err
			}
			if revisions != wantRevisions {
				t.Fatalf("rule revisions = %d, want %d", revisions, wantRevisions)
			}
			var version int
			if err := r.one("SELECT MAX(version) FROM _migrations").Scan(&version); err != nil {
				return err
			}
			if version != SchemaVersion {
				t.Fatalf("changed shared ledger version: %d", version)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertTables(0)
	call("list", q, bindingOwnerID, `"items":[]`)
	q.SinceMs = 60000
	call("dry-run", q, bindingOwnerID, `"coverage":"unknown"`, "no_history")
	if _, err := s.DigestRhythm(ctx, []core.IdentityID{bindingOwnerID}, 0, 1000000); err != nil {
		t.Fatal(err)
	}
	q.DryRun = true
	call("set", q, bindingOwnerID, `"mode":"observe"`)
	assertTables(0)
	q.DryRun = false
	call("set", q, bindingOwnerID, `"revision":1`)
	assertTables(1)
	if _, err := s.DigestRules(ctx, "set", q, bindingOwnerID, 1000000); err == nil {
		t.Fatal("stale write")
	}
	rev++
	call("set", q, bindingOwnerID, `"revision":1`, `"changed":false`)
	e := core.DigestRuleInput{Team: q.Team, Id: q.Id, IfRevision: &rev, Event: &core.DigestRuleEvent{Kind: "hook", Id: "a", Tool: "shell", Command: "gh pr checks 1"}}
	call("evaluate", e, bindingOtherID, `"reason":"inactive"`)
	call("evaluate", e, bindingOwnerID, `"wouldAct":"block"`, `"action":"allow"`)
	call("evaluate", e, bindingOwnerID, `"reason":"duplicate"`)
	q.SinceMs = 1000
	call("dry-run", q, bindingOwnerID, `"matched":1`)
	q.Rule.Trigger.Pattern = "^gh run"
	call("dry-run", q, bindingOwnerID, `"unknown":1`, "trigger_evidence_missing")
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

func TestDigestLowRelease(t *testing.T) {
	parallelStorageFixture(t)
	for _, scenario := range []string{"turn", "deadline", "low first", "low after watermark"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			s := holdStorageFixture(t)
			editResumeFixture(t, s, "UPDATE focus_policies SET until_ms=900000 WHERE identity_id=?", bindingOwnerID)
			clock := &requestClock{ms: 21000}
			svc := NewRequestService(s, clock)
			send := func(low bool) core.PreparedRequest {
				t.Helper()
				in := optIntoRequestHold(holdRequest())
				in.Wait, in.Kind = false, core.RequestKindAnnouncement
				if low {
					in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", 600000
				} else {
					in.RequestID, in.AttemptID = noticeTestID, core.AttemptID("a_"+string(noticeTestID))
				}
				p, err := svc.Enqueue(ctx, in)
				if err != nil || p.DigestUntilMs == nil {
					t.Fatalf("enqueue: %+v %v", p, err)
				}
				clock.ms++
				return p
			}
			mark := func() {
				if _, err := s.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: uint64(clock.ms)}); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "low after watermark" {
				send(false)
				mark()
			}
			low := send(true)
			at := *low.DigestUntilMs - 1
			preview := core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityIdle, Limit: 20, NowMs: at}
			q := core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: preview.Opportunity, NowMs: at,
				Kind: core.DigestProjectionFull, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken}
			if scenario != "low after watermark" {
				if scenario == "turn" {
					mark()
				}
				if page, err := s.ClaimableItems(ctx, preview); err != nil || len(page.Items) != 0 {
					t.Fatalf("early preview: %+v %v", page, err)
				}
				if batch, err := s.Claim(ctx, q); err != nil || batch != nil {
					t.Fatalf("early seal: %+v %v", batch, err)
				}
			}
			want := 1
			switch scenario {
			case "turn":
				preview.Opportunity = core.DigestOpportunityTurnBoundary
			case "deadline":
				send(false) // The younger ordinary item is not due.
				preview.NowMs++
			case "low first":
				send(false)
				mark()
				want = 2
			case "low after watermark":
				want = 2
			}
			q.Opportunity, q.NowMs = preview.Opportunity, preview.NowMs
			stats, err := s.ReadStats(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOwnerID}, NowMs: q.NowMs})
			if err != nil || len(stats) != 1 || stats[0].LowCount != 1 || stats[0].LowDeadlineMs == nil || *stats[0].LowDeadlineMs != *low.DigestUntilMs {
				t.Fatalf("low stats: %+v %v", stats, err)
			}
			if scenario == "turn" {
				if stats[0].OldestNonLowAtMs != nil || stats[0].DueCount != 0 {
					t.Fatalf("low alone opened a wake: %+v", stats)
				}
			} else if stats[0].DueCount != uint64(want) || stats[0].OldestNonLowAtMs == nil {
				t.Fatalf("wrong idle selection: %+v", stats)
			}
			page, err := s.ClaimableItems(ctx, preview)
			if err != nil || len(page.Items) != want {
				t.Fatalf("preview: %+v %v", page, err)
			}
			if scenario == "low first" {
				q.ThroughLimit = &page.Items[0].Sequence
				if batch, err := s.Claim(ctx, q); err != nil || batch != nil {
					t.Fatalf("cut off opener: %+v %v", batch, err)
				}
				q.ThroughLimit = nil
				one := preview
				one.Limit = 1
				if short, err := s.ClaimableItems(ctx, one); err != nil || len(short.Items) != 1 || short.Items[0].RequestID != noticeTestID {
					t.Fatalf("small page stalled opener: %+v %v", short, err)
				}
			}
			batch, err := s.Claim(ctx, q)
			if err != nil || batch == nil {
				t.Fatalf("seal: %+v %v", batch, err)
			}
			sealed, err := s.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, ChecklistID: &batch.ID, Limit: 20, NowMs: q.NowMs})
			if err != nil || len(sealed.Items) != want || sealed.Items[0].RequestID != page.Items[0].RequestID ||
				(want == 1 && sealed.Items[0].RequestID != low.RequestID) ||
				(want == 2 && (sealed.Items[1].RequestID != page.Items[1].RequestID || sealed.Items[1].RequestID == sealed.Items[0].RequestID)) {
				t.Fatalf("sealed: %+v %v", sealed, err)
			}
		})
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
			in.DeliveryPolicy.LowMaxWaitMs = 600000 - uint64(clock.ms)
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
		if len(page.Items) < 2 || page.Items[0].RequestID != low.RequestID {
			t.Fatalf("%s did not carry held low with downgraded urgent: %+v", op, page)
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

func TestDigestTimerDeduplicatesMinute(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	rev := uint64(0)
	q := core.DigestRuleInput{Team: "core", Id: "timer", IfRevision: &rev, Reason: "Skip unchanged reports", Rule: &core.DigestRule{
		Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "timer", Cron: "* * * * *"}, Output: core.DigestRuleOutput{Prompt: "Send report."}}}
	if _, err := s.DigestRules(t.Context(), "set", q, bindingOwnerID, 1700000000000); err != nil {
		t.Fatal(err)
	}
	rev++
	input := core.DigestRuleInput{Team: "core", Id: q.Id, IfRevision: &rev}
	for i, want := range []string{`"deliver":true`, `"reason":"duplicate"`, `"deliver":true`} {
		input.Event = &core.DigestRuleEvent{Kind: "timer", Id: fmt.Sprint(i)}
		result, err := s.DigestRules(t.Context(), "evaluate", input, bindingOwnerID, 1700000000000+uint64(i/2)*60000)
		encoded, _ := json.Marshal(result)
		if err != nil || !strings.Contains(string(encoded), want) {
			t.Fatalf("%d %s %v", i, encoded, err)
		}
	}
	rows, err := s.DigestRhythm(t.Context(), []core.IdentityID{bindingOwnerID}, 1700000000000, 1700000100000)
	if err != nil || rows[bindingOwnerID].TimerRuns != 2 || rows[bindingOwnerID].Skips != 0 {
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

func TestDigestHookRulesObserveOnlyMatches(t *testing.T) {
	s, intent, start := codexHookFixture(t)
	ctx := t.Context()
	createCodexHookIntent(t, s, intent)
	observeCodexFixture(t, s, start, true)
	binding := admitCodexFixture(t, s, intent, start.Runtime)
	if binding == nil {
		t.Fatal("missing admitted binding")
	}
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "rules", MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	has := func(want bool) {
		t.Helper()
		if got, err := s.HasDigestHookRules(ctx, bindingOwnerID); err != nil || got != want {
			t.Fatalf("launch rules = %t, want %t: %v", got, want, err)
		}
	}
	has(false)
	base := core.DigestRule{Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "hook", Tool: "shell", Pattern: "^gh run watch "}, Output: core.DigestRuleOutput{Action: "block", Message: "Use notifications."}}
	set := func(id string, v core.DigestRule) {
		t.Helper()
		q := core.DigestRuleInput{Team: "rules", Id: id, IfRevision: new(uint64), Rule: &v, Reason: "test"}
		if _, err := s.DigestRules(ctx, "set", q, bindingOwnerID, 2850); err != nil {
			t.Fatal(err)
		}
	}
	// Rules of the removed shell matcher, as an earlier version stored them.
	stored := []string{"gui-poll", "poll", "tui-poll"}
	for _, id := range stored {
		editResumeFixture(t, s, `INSERT INTO digest_rule_revisions(team_id,rule_id,revision,actor_id,changed_ms,reason,operation,seat_id,document)
 VALUES (?,?,1,?,2840,'observe','set','',?)`, testRoomID, id, bindingOwnerID,
			`{"rule":{"enabled":true,"mode":"observe","trigger":{"kind":"hook","event":"PreToolUse","tool":"shell","matcher":"polling"},"check":{"kind":"none"},"output":{},"scope":{}},"overrides":{},"members":["`+string(bindingOwnerID)+`"]}`)
	}
	has(false)
	for _, command := range []string{"", "gh run watch 123"} {
		if match, err := s.MatchDigestHook(ctx, bindingOwnerID, core.DigestRuleEvent{Kind: "hook", Tool: "shell", Command: command}); err != nil || match != nil {
			t.Fatalf("retired rule matched %q: %v %v", command, match, err)
		}
	}
	listed, err := s.DigestRules(ctx, "list", core.DigestRuleInput{Team: "rules"}, bindingOwnerID, 2850)
	if err != nil {
		t.Fatal(err)
	}
	items := listed.(map[string]any)["items"].([]any)
	views := map[any]map[string]any{}
	for _, item := range items {
		view := item.(map[string]any)
		views[view["id"]] = view
	}
	for _, id := range stored {
		view := views[id]
		if view == nil || *view["enabled"].(*bool) || view["inactiveReason"] == nil {
			t.Fatalf("stored rule %s view: %+v", id, view)
		}
		q := core.DigestRuleInput{Team: "rules", Id: id, IfRevision: new(uint64(1)), Reason: "removed"}
		if _, err := s.DigestRules(ctx, "delete", q, bindingOwnerID, 2851); err != nil {
			t.Fatalf("delete %s: %v", id, err)
		}
	}
	set("watch", base)
	has(true)
	skip := base
	skip.Scope.SkipAgentIds = []string{string(bindingOwnerID)}
	set("skip", skip)
	warn := base
	warn.Output.Action = "warn"
	set("warn", warn)
	e := core.DigestRuleEvent{Kind: "hook", Tool: "shell", Id: "one", Command: "gh run view 123"}
	observe := func(b core.Binding) error {
		m, err := s.MatchDigestHook(ctx, b.IdentityID, e)
		if m == nil || err != nil {
			return err
		}
		return s.ObserveDigestHook(ctx, b, m, 2870)
	}
	before := roomFixtureCursor(t, s)
	if err := observe(*binding); err != nil {
		t.Fatal(err)
	}
	if roomFixtureCursor(t, s) != before {
		t.Fatal("miss changed cursor")
	}
	e.Command = "gh run watch 123"
	if err := observe(intent.Expected); err == nil {
		t.Fatal("stale binding recorded a match")
	}
	if roomFixtureCursor(t, s) != before {
		t.Fatal("stale binding changed cursor")
	}
	for _, id := range []string{"one", "one", "", ""} {
		e.Id = id
		if err := observe(*binding); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM digest_rule_events").Scan(&count); err != nil || count != 6 {
		t.Fatalf("got %d events: %v", count, err)
	}
	for id, action := range map[string]string{"watch": "block", "warn": "warn"} {
		q := core.DigestRuleInput{Team: "rules", Id: id}
		result, err := s.DigestRules(ctx, "show", q, bindingOwnerID, 2900)
		if err != nil {
			t.Fatal(err)
		}
		view := result.(map[string]any)
		ids := view["relaunchSeats"].([]core.IdentityID)
		if len(ids) != 1 || ids[0] != bindingOwnerID || view["observedActions"].(map[string]int64)[action] != 3 {
			t.Fatalf("wrong %s status: %+v", id, view)
		}
	}

	e.Id = "racing"
	pending, err := s.MatchDigestHook(ctx, bindingOwnerID, e)
	if err != nil || pending == nil {
		t.Fatalf("missing candidate: %v", err)
	}
	disable := core.DigestRuleInput{Team: "rules", Id: "watch", Enabled: new(false), Reason: "stop", IfRevision: new(uint64(1))}
	if _, err := s.DigestRules(ctx, "set", disable, bindingOwnerID, 2890); err != nil {
		t.Fatal(err)
	}
	before = roomFixtureCursor(t, s)
	launch := snapshotRequestTestTable(t, s.db, "launch_observations")
	if len(launch) != 1 {
		t.Fatalf("expected one launch, got %d", len(launch))
	}
	err = s.ObserveDigestHook(ctx, *binding, pending, 2891)
	var conflict *core.RequestFailure
	if !errors.As(err, &conflict) || conflict.Code != "DIGEST_RULE_CONFLICT" {
		t.Fatalf("expected rule conflict, got %v", err)
	}
	if !reflect.DeepEqual(launch, snapshotRequestTestTable(t, s.db, "launch_observations")) {
		t.Fatal("rule conflict changed launch state")
	}
	if roomFixtureCursor(t, s) != before {
		t.Fatal("revision conflict did not roll back both matches")
	}
	editResumeFixture(t, s, "UPDATE identity_session_preferences SET runtime_mode='shared' WHERE identity_id=?", bindingOwnerID)
	q := core.DigestRuleInput{Team: "rules", Id: "warn", Seat: string(bindingOwnerID)}
	result, err := s.DigestRules(ctx, "show", q, bindingOwnerID, 2900)
	if err != nil {
		t.Fatal(err)
	}
	view := result.(map[string]any)
	if len(view["relaunchSeats"].([]core.IdentityID)) != 0 || view["unsupportedSeats"].(map[core.IdentityID]string)[bindingOwnerID] != "shared_codex_app_server" {
		t.Fatalf("wrong shared status: %v", view)
	}
	rhythm, err := s.DigestRhythm(ctx, []core.IdentityID{bindingOwnerID}, 2880, 2900)
	if err != nil || rhythm[bindingOwnerID].Coverage["hook"] != nil || rhythm[bindingOwnerID].Missing["hook"] != "shared_codex_app_server" {
		t.Fatalf("shared coverage: %+v %v", rhythm, err)
	}
}

// Rules with a removed check kind, as an earlier version stored them. They stay
// readable and deletable, say why they are inactive, and never act.
func TestStoredCheckRulesAreInactive(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	s := bindingFixture(t)
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "rules", MemberIDs: []core.IdentityID{bindingOwnerID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	const now = 1700000040000 // a whole minute
	for id, check := range map[string]core.DigestRuleCheck{
		"script": {Kind: "script", Body: "check-report", TimeoutMs: 5000},
		"model":  {Kind: "nl", Body: "Changed?", Model: "m", Fields: []string{"kind"}, TimeoutMs: 5000},
	} {
		for kind, trigger := range map[string]string{
			"timer": `{"kind":"timer","cron":"* * * * *","zone":"UTC"}`, "active": `{"kind":"discipline","mode":"active","cron":"* * * * *","zone":"UTC"}`,
			"passive": `{"kind":"discipline","mode":"passive","n":1}`, "hook": `{"kind":"hook","event":"PreToolUse","tool":"shell"}`,
		} {
			document := `{"rule":{"enabled":true,"mode":"enforce","trigger":` + trigger + `,"check":` + string(mustRuleJSON(t, check)) + `,"output":{"prompt":"Go."},"scope":{"seats":["*"]}},` +
				`"overrides":{"` + string(bindingOwnerID) + `":{"check":{"timeoutMs":9000},"scope":{"seats":null}}},"members":["` + string(bindingOwnerID) + `"]}`
			editResumeFixture(t, s, `INSERT INTO digest_rule_revisions(team_id,rule_id,revision,actor_id,changed_ms,reason,operation,seat_id,document) VALUES (?,?,1,?,2840,'earlier','set','',?)`,
				testRoomID, id+"-"+kind, bindingOwnerID, document)
		}
	}
	if timers, err := s.DigestTimers(ctx, now); err != nil || len(timers) != 0 {
		t.Fatalf("timers = %+v, %v", timers, err)
	}
	timer := DigestTimer{testRoomID, bindingOwnerID, "script-timer", core.DigestRule{}, 1, now}
	if item, err := NewRequestService(s, &requestClock{ms: now}).SendDigestTimer(ctx, timer, 30); err == nil {
		t.Fatalf("a removed check sent %+v", item)
	}
	if has, err := s.HasDigestHookRules(ctx, bindingOwnerID); err != nil || has {
		t.Fatalf("hook rules = %v, %v", has, err)
	}
	listed, err := s.DigestRules(ctx, "list", core.DigestRuleInput{Team: "rules", Seat: string(bindingOwnerID)}, bindingOwnerID, now)
	if err != nil {
		t.Fatal(err)
	}
	items := listed.(map[string]any)["items"].([]any)
	if len(items) != 8 {
		t.Fatalf("rules = %d, want 8", len(items))
	}
	for _, item := range items {
		view := item.(map[string]any)
		id := view["id"].(string)
		reason, _ := view["inactiveReason"].(string)
		if *view["enabled"].(*bool) || !strings.Contains(reason, "tmt orch job") {
			t.Fatalf("%s view: %+v", id, view)
		}
		q := core.DigestRuleInput{Team: "rules", Id: id, IfRevision: new(uint64(1)), Reason: "test"}
		trigger := view["trigger"].(core.DigestRuleTrigger)
		q.Event = &core.DigestRuleEvent{Id: "e", Kind: trigger.Kind, Tool: "shell", Command: "ls", Count: 1}
		result, err := s.DigestRules(ctx, "evaluate", q, bindingOwnerID, now)
		if err != nil || result.(map[string]any)["reason"] != "inactive" || result.(map[string]any)["action"] != "allow" {
			t.Fatalf("%s evaluated to %+v, %v", id, result, err)
		}
		q.Event, q.Enabled = nil, new(true)
		if _, err := s.DigestRules(ctx, "set", q, bindingOwnerID, now); err == nil || !strings.Contains(err.Error(), "tmt orch job add") {
			t.Fatalf("%s was saved again: %v", id, err)
		}
		q.Enabled = nil
		if _, err := s.DigestRules(ctx, "delete", q, bindingOwnerID, now); err != nil {
			t.Fatalf("delete %s: %v", id, err)
		}
	}
}

func mustRuleJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
