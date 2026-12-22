package storage

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestReminderHumanManagement(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	ctx := t.Context()
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID}})
	editResumeFixture(t, s, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOtherID)
	rev := uint64(0)
	on := true
	rule := &core.DigestRule{Name: "Daily", Mode: "enforce", Enabled: &on, Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "active", Cron: "* * * * *"}, Output: core.DigestRuleOutput{Prompt: "Check inbox"}}
	q := core.DigestRuleInput{Team: "core", Id: "first", Reason: "Review", IfRevision: &rev, Rule: rule}
	actor := RuleActor{ID: bindingOtherID, LocalHuman: true}
	call := func(op string, allow bool) map[string]any {
		t.Helper()
		result, err := s.DigestRulesAs(ctx, op, q, actor, 120000)
		if (err == nil) != allow {
			t.Fatalf("%s allow=%v err=%v", op, allow, err)
		}
		if err != nil {
			return nil
		}
		return result.(map[string]any)
	}
	bound := publishBindingFixture(t, s, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	key := bound.EndpointKey()
	actor.Endpoint = &key
	pin := core.DigestRuleInput{Team: "core", TeamId: string(testRoomID)}
	counts := func(who RuleActor, input core.DigestRuleInput, allow bool) {
		t.Helper()
		if _, err := s.DigestRulesAs(ctx, "counts", input, who, 120000); (err == nil) != allow {
			t.Fatalf("counts allow=%v err=%v", allow, err)
		}
	}
	counts(actor, pin, false)
	counts(RuleActor{}, pin, false)
	counts(RuleActor{ID: bindingOtherID}, pin, false)
	counts(RuleActor{ID: bindingOwnerID, Endpoint: &key}, pin, true)
	counts(RuleActor{ID: bindingOtherID, LocalHuman: true}, pin, true)
	counts(RuleActor{ID: bindingOwnerID}, core.DigestRuleInput{Team: "core", TeamId: "wrong"}, false)
	call("list", false)
	actor.Endpoint = nil
	actor.LocalHuman = false
	call("set", false)
	actor.LocalHuman = true
	actor.ID = bindingOwnerID
	call("set", false)
	actor.ID = bindingOtherID
	if call("set", true)["actor"] != actor.ID {
		t.Fatal("incorrect actor")
	}
	q.Rule = nil
	rev++
	call("evaluate", false)
	q.Seat = string(bindingOwnerID)
	call("show", false)
	q.Seat = ""
	call("show", true)
	if len(call("list", true)["items"].([]any)) != 1 {
		t.Fatal("missing rule")
	}
	call("revert", true)
	call("delete", false)
	rev++
	q.Rule = rule
	call("set", true)
	q.Rule = nil
	rev++
	timers, err := s.DigestTimers(ctx, 180000)
	if err != nil || len(timers) != 1 {
		t.Fatalf("before delete %v %v", timers, err)
	}
	q.Reason = ""
	call("delete", false)
	q.Reason = "Retire"
	call("delete", true)
	rev++
	if timers, err := s.DigestTimers(ctx, 180000); err != nil || len(timers) != 0 {
		t.Fatalf("after delete %v %v", timers, err)
	}
	call("show", false)
	if len(call("list", true)["items"].([]any)) != 0 {
		t.Fatal("visible")
	}
	q.All = true
	if call("show", true)["operation"] != "delete" || len(call("list", true)["items"].([]any)) != 1 {
		t.Fatal("missing tombstone")
	}
	q.All = false
	history := call("history", true)["items"].([]any)
	if len(history) != 4 || history[0].(map[string]any)["actor"] != actor.ID {
		t.Fatal(history)
	}
	call("revert", false)
	q.Rule = rule
	call("set", false)
	rev = 0
	q.Id = "second"
	call("set", true)
}

func TestReminderCompactEvidence(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	ctx := t.Context()
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID}})
	editResumeFixture(t, s, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
	publishBindingFixture(t, s, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, s, "UPDATE bindings SET runtime_pid=20,runtime_start_identity='start',observed_provider_session_id=? WHERE id=?", savedResumeSession, bindingID1)
	b := resumeFixtureSnapshot(t, s, bindingOwnerID).PriorBinding
	rev := uint64(0)
	q := core.DigestRuleInput{Team: "core", Id: "reset", Reason: "review", IfRevision: &rev, Rule: &core.DigestRule{Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "compact"}, Output: core.DigestRuleOutput{Prompt: "Review notes."}}}
	if _, err := s.DigestRules(ctx, "set", q, bindingOwnerID, 9000); err != nil {
		t.Fatal(err)
	}
	run := func(driver core.DriverName, event string, n int, want string) {
		t.Helper()
		got, _, err := s.DigestCompaction(ctx, *b, driver, event, n, 10000)
		if err != nil || got != want {
			t.Fatalf("%s %q %v", event, got, err)
		}
	}
	const line = "Reminder: Review notes.\n"
	// Re-rendering the same callback must neither inject twice nor replace
	// the original outcome when the available space changes.
	assertFirst := func(revision int, session string) {
		t.Helper()
		var count int
		var outcome string
		err := s.db.QueryRowContext(ctx, `SELECT count(*), min(outcome) FROM digest_rule_events
 WHERE team_id=? AND rule_id='reset' AND revision=? AND seat_id=?
 AND json_extract(evidence,'$.driver')='claude'
 AND json_extract(evidence,'$.session')=?
 AND json_extract(evidence,'$.hookEvent')='first'`, testRoomID, revision, bindingOwnerID, session).Scan(&count, &outcome)
		if err != nil || count != 1 || outcome != "injected" {
			t.Fatalf("revision %d session %s: count=%d outcome=%s err=%v", revision, session, count, outcome, err)
		}
	}
	run("claude", "first", len(line), line)
	run("claude", "first", len(line), "")
	run("claude", "first", 0, "")
	assertFirst(1, savedResumeSession)
	run("claude", "second", 4096, line)
	run("codex", "third", 4096, line)
	run("codex", "short", len(line)-1, "")
	run("codex", "short", 4096, "")
	view, err := s.DigestRules(ctx, "show", core.DigestRuleInput{Team: "core", Id: "reset"}, bindingOwnerID, 10000)
	if err != nil || !slices.Equal(view.(map[string]any)["unsupportedDrivers"].([]string), []string{"agy", "gemini", "pi"}) {
		t.Fatalf("unsupported coverage %v, %v", view, err)
	}
	for _, driver := range []core.DriverName{"pi", "gemini", "agy"} {
		if got, _, err := s.DigestCompaction(ctx, *b, driver, "unsupported", 4096, 10000); err == nil || got != "" {
			t.Fatalf("unsupported driver %s admitted", driver)
		}
	}
	for outcome, want := range map[string]int{"injected": 3, "no_space": 1, "skipped_unsupported": 0} {
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM digest_rule_events WHERE outcome=? AND revision=1 AND seat_id=? AND json_extract(evidence,'$.session')=?", outcome, bindingOwnerID, savedResumeSession).Scan(&n); err != nil || n != want {
			t.Fatalf("%s %d %v", outcome, n, err)
		}
	}
	// A provider without a readable boundary retains activity across
	// compact callbacks. Only a later turn should unlock another reminder.
	const activity = `{"activity":{"session":"` + savedResumeSession + `","pid":20,"start":"start","state":"working","turn":"turn1","sinceMs":100,"lastActivityMs":100}}`
	editResumeFixture(t, s, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,driver_state_version,driver_state) VALUES (?,'claude','claude','default',?,3,?)`,
		bindingOwnerID, savedResumeSession, activity)
	run("claude", "", 4096, line)
	if got, skipped, err := s.DigestCompaction(ctx, *b, "claude", "", 4096, 10000); err != nil || got != "" || !skipped {
		t.Fatalf("fallback duplicate got=%q skipped=%v err=%v", got, skipped, err)
	}
	editResumeFixture(t, s, `UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.turn','turn2') WHERE identity_id=?`, bindingOwnerID)
	run("claude", "", 4096, line)
	if got, skipped, err := s.DigestCompaction(ctx, *b, "claude", "", 4096, 10000); err != nil || got != "" || !skipped {
		t.Fatalf("fallback duplicate got=%q skipped=%v err=%v", got, skipped, err)
	}
	// The same callback key in another session or revision is independent.
	const nextSession = "ae016800-844f-44d7-ab7f-bf04e8be11af"
	editResumeFixture(t, s, "UPDATE bindings SET observed_provider_session_id=? WHERE id=?", nextSession, bindingID1)
	b = resumeFixtureSnapshot(t, s, bindingOwnerID).PriorBinding
	run("claude", "first", 4096, line)
	assertFirst(1, nextSession)
	rev++
	q.Rule.Name = "Updated"
	if _, err := s.DigestRules(ctx, "set", q, bindingOwnerID, 9900); err != nil {
		t.Fatal(err)
	}
	run("claude", "first", 4096, line)
	run("claude", "first", 4096, "")
	assertFirst(2, nextSession)
	assertFirst(1, nextSession)
	assertFirst(1, savedResumeSession)
	rev++
	q.Rule = nil
	if _, err := s.DigestRules(ctx, "delete", q, bindingOwnerID, 11000); err != nil {
		t.Fatal(err)
	}
	run("codex", "late", 4096, "")
	stale := *b
	stale.Session.ProviderSessionID = new("different")
	if got, _, err := s.DigestCompaction(ctx, stale, "codex", "stale", 4096, 12000); err == nil || got != "" {
		t.Fatal("stale binding accepted")
	}
}

func TestHookErrorClass(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	ctx := t.Context()
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"timeout", context.DeadlineExceeded, "timeout"},
		{"canceled", context.Canceled, "canceled"},
		{"generic", errors.New("other"), "unknown"},
	} {
		if got := HookErrorClass(tc.err); got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	other, err := OpenExistingCapture(ctx, home.Root{Dir: filepath.Dir(s.path), Database: s.path}, 0)
	if err != nil || other == nil {
		t.Fatalf("open capture: %v", err)
	}
	defer other.Close()
	_, _, err = other.DigestCompaction(ctx, core.Binding{Session: core.BindingSessionState{ProviderSessionID: new(savedResumeSession)}}, core.DriverClaude, "busy", 4096, 1000)
	if got := HookErrorClass(err); got != "busy" {
		t.Fatalf("busy: got %q err=%v", got, err)
	}
}
