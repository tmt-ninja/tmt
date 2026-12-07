package cli

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// TestOrchJobsAndReadsMatchNative pins native orch_command job writes and
// reads (CLI-33): a job's add, list, show, pause, resume, reassign, edit
// and removal, each previewed and consented as native does, in JSON and
// human form, on the config-write harness (private worlds, no tmux
// server). Job UUIDs in id and jobId fields are numbered by first use; instants, digests and
// identity ids are masked as in TestOrchConfigWriteMatchesNative.
func TestOrchJobsAndReadsMatchNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	runtimes := []orchParityRuntime{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, orchParityRuntime{"native", native, "TMT_HOME"})
	}
	job := func(owner, message string) string {
		owned := ""
		if owner != "" {
			owned = `"ownerIdentityId":"` + owner + `",`
		}
		return `{` + owned + `"message":"` + message + `","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}}`
	}
	steps := [][]string{
		{"orch", "job", "add", "--file", "job.json", "--json"},
		{"orch", "job", "add", "--file", "job.json"},
		{"orch", "job", "add", "--file", "job.json", "--yes", "--json"},
		{"orch", "job", "ls", "--json"},
		{"orch", "job", "ls"},
		{"orch", "job", "show", "j1", "--json"},
		{"orch", "job", "show", "j1"},
		{"orch", "job", "resume", "j1", "--yes", "--json"},
		{"orch", "job", "reassign", "j1", "Alice", "--json"},
		{"orch", "job", "reassign", "j1", "Alice", "--yes", "--json"},
		{"orch", "job", "reassign", "j1", "Nobody", "--yes", "--json"},
		{"orch", "job", "resume", "j1", "--yes", "--json"},
		{"orch", "job", "resume", "j1", "--yes"},
		{"orch", "job", "pause", "j1", "--json"},
		{"orch", "job", "pause", "j1", "--yes", "--json"},
		{"orch", "job", "pause", "j1", "--yes", "--json"},
		{"orch", "job", "pause", "j1", "--yes"},
		{"orch", "job", "edit", "j1", "--file", "edited.json", "--json"},
		{"orch", "job", "edit", "j1", "--file", "edited.json", "--yes", "--json"},
		{"orch", "job", "edit", "j9", "--file", "edited.json", "--json"},
		{"orch", "job", "show", "j1"},
		{"orch", "job", "rm", "j1", "--json"},
		{"orch", "job", "rm", "j1"},
		{"orch", "job", "rm", "j1", "--yes", "--json"},
		{"orch", "job", "show", "j1", "--json"},
		{"orch", "job", "add", "--file", "job.json", "--yes", "--json"},
		{"orch", "job", "ls"},
	}
	results := runOrchParitySteps(t, ctx, runtimes, steps, true, map[string]string{
		"job.json":    job("", "Check the build"),
		"edited.json": job("<Bob>", "Check the build and the docs"),
	})
	compareOrchParity(t, steps, results)

	// The read views on a world with one plan, its leads and a route.
	reads := [][]string{
		// The Digest tick publishes its receiving settings (seeded).
		{"<publish digest>"},
		{"orch", "plan", "add", "--file", "quiet.json", "--yes", "--json"},
		{"orch", "leads", "set", "Alice", "--yes", "--json"},
		{"orch", "--json"},
		{"orch"},
		{"orch", "--range", "7d", "--json"},
		{"orch", "plan", "ls", "--json"},
		{"orch", "plan", "ls"},
		{"orch", "plan", "show", "Quiet", "--json"},
		{"orch", "plan", "show", "Quiet"},
		{"orch", "plan", "show", "Nope", "--json"},
		{"orch", "preview", "--file", "rival.json", "--json"},
		{"orch", "preview", "--file", "rival.json"},
		{"orch", "why", "Alice", "--json"},
		{"orch", "why", "Alice"},
		{"orch", "why", "req_11111111-1111-4111-8111-111111111111", "--json"},
		{"orch", "why", "req_11111111-1111-4111-8111-111111111111"},
		{"<read populated why>"},
		{"orch", "routes", "--json"},
		{"orch", "routes"},
		{"orch", "routes", "--member", "ali", "--json"},
		{"orch", "talks", "--json"},
		{"orch", "talks"},
		{"<check preview fences>"},
	}
	results = runOrchParitySteps(t, ctx, runtimes, reads, false, map[string]string{
		"quiet.json":     orchPlanFixture(1, true, "Quiet", 10),
		"quiet-v2.json":  strings.Replace(orchPlanFixture(2, true, "Quiet", 10), `"state":"focus"`, `"state":"awake"`, 1),
		"rival.json":     strings.Replace(orchPlanFixture(1, true, "Rival", 20), "2222", "3333", 1),
		"duplicate.json": `{"id":"duplicate","id":"duplicate"}`,
	})
	compareOrchParity(t, reads, results)

	// Give the selector and timed route cases a current database: the
	// preview sequence above intentionally ends with a future schema.
	selectionReads := [][]string{{"<publish digest>"}, {"<check plan selectors>"}, {"<check timed routes>"}, {"<check retained talks>"}}
	results = runOrchParitySteps(t, ctx, runtimes, selectionReads, false, nil)
	compareOrchParity(t, selectionReads, results)

	// Paging has its own world: job IDs start at j1 and no prior route grants
	// or retained holds change either directional route or talk page.
	paging := [][]string{
		{"orch", "job", "add", "--file", "alice-first.json", "--yes", "--json"},
		{"orch", "job", "add", "--file", "bob.json", "--yes", "--json"},
		{"orch", "job", "add", "--file", "alice-last.json", "--yes", "--json"},
		{"<check orchestration pages>"},
	}
	results = runOrchParitySteps(t, ctx, runtimes, paging, true, map[string]string{
		"alice-first.json": job("<Alice>", "First Alice job"),
		"bob.json":         job("<Bob>", "Bob job"),
		"alice-last.json":  job("<Alice>", "Last Alice job"),
	})
	compareOrchParity(t, paging, results)
}

// readPopulatedOrchWhy mirrors native
// why_reads_actual_transactional_events_and_preserves_uncertainty. Seeding
// the journal isolates the reader from the timing of the live producers.
func readPopulatedOrchWhy(t *testing.T, ctx context.Context, dbPath, subject string, run func(...string) (int, string)) string {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	type decision struct {
		action  core.OrchDecisionAction
		outcome core.OrchDecisionOutcome
	}
	ordered := []decision{{"jobRun", "completed"}, {"send", "uncertain"}, {"delay", "held"}, {"block", "held"}}
	recorded := time.Now().UnixMilli()
	for i := len(ordered) - 1; i >= 0; i-- {
		d := ordered[i]
		_, err := tx.ExecContext(ctx, `INSERT INTO orchestration_decisions
			(recorded_ms,expires_ms,subject_kind,subject_id,recipient_id,action,outcome,reason,configuration_revision,time_zone,sources)
			VALUES(?,?,'identity',?,?,?,?,'fixture_transition',4,'Asia/Tokyo','[]')`,
			recorded, recorded+60_000, subject, subject, d.action, d.outcome)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	readPage := func(want []decision, pagination ...string) (orchestration.JournalView, string) {
		t.Helper()
		args := append([]string{"orch", "why", subject, "--limit", "2", "--json"}, pagination...)
		exitCode, body := run(args...)
		var page orchestration.JournalView
		err := json.Unmarshal([]byte(body), &page)
		if exitCode != 0 || err != nil || page.Subject.Kind != "identity" || page.Subject.ID != subject ||
			len(page.Items) != len(want) {
			t.Fatalf("orch why %v: exit %d, decode %v, body %s", pagination, exitCode, err, body)
		}
		for i, item := range page.Items {
			if item.Action != want[i].action || item.Outcome != want[i].outcome || item.Reason != "fixture_transition" {
				t.Fatalf("orch why %v item %d = %+v, want %+v", pagination, i, item, want[i])
			}
		}
		return page, strings.TrimSpace(body)
	}

	before := orchParityChangeCursor(t, ctx, db)
	first, firstJSON := readPage(ordered[:2])
	if first.NextBefore == nil || *first.NextBefore != first.Items[1].ID {
		t.Fatalf("first why page did not return its last event as the cursor: %s", firstJSON)
	}
	second, secondJSON := readPage(ordered[2:], "--before", strconv.FormatUint(*first.NextBefore, 10))
	if second.NextBefore != nil || second.Items[0].ID >= *first.NextBefore {
		t.Fatalf("second why page did not exhaust the older events: %s", secondJSON)
	}
	if after := orchParityChangeCursor(t, ctx, db); after != before {
		t.Fatalf("why reads advanced the change cursor from %d to %d", before, after)
	}
	return firstJSON + "\n" + secondJSON
}

// checkOrchPreviewFences mirrors native
// preview_is_in_memory_and_bad_candidate_or_future_schema_preserves_state.
// Poison the schema last so the earlier reads exercise a current database.
func checkOrchPreviewFences(t *testing.T, ctx context.Context, dbPath string, run func(...string) (int, string)) string {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	before := orchParityChangeCursor(t, ctx, db)
	requireUnchanged := func(step string) {
		t.Helper()
		if after := orchParityChangeCursor(t, ctx, db); after != before {
			t.Fatalf("%s advanced the change cursor from %d to %d", step, before, after)
		}
	}
	const at = "2023-11-14T22:13:20Z"
	status, preview := run("orch", "preview", "--file", "quiet-v2.json", "--at", at, "--json")
	var view orchestration.PreviewView
	if err := json.Unmarshal([]byte(preview), &view); status != 0 || err != nil ||
		len(view.Before.Members) == 0 || len(view.After.Members) == 0 || len(view.Changes) == 0 ||
		view.Before.Members[0].Effective.State.Value != "focus" ||
		view.After.Members[0].Effective.State.Value != "awake" {
		t.Fatalf("valid in-memory preview: exit %d, decode %v, body %s", status, err, preview)
	}
	requireUnchanged("valid preview")

	duplicate := requireOrchReadRefusal(t, run, 1, "ORCH_INPUT_INVALID", "orch", "preview", "--file", "duplicate.json", "--at", at, "--json")
	requireUnchanged("duplicate-key refusal")
	if _, err := db.ExecContext(ctx, `INSERT INTO _migrations(version,name,applied_at)
		SELECT MAX(version)+1,'future','fixture' FROM _migrations`); err != nil {
		t.Fatal(err)
	}
	future := requireOrchReadRefusal(t, run, 1, "ORCH_STORAGE_UNAVAILABLE", "orch", "--json")
	requireUnchanged("future-schema refusal")
	return strings.Join([]string{strings.TrimSpace(preview), duplicate, future}, "\n")
}

// checkOrchPlanSelectors mirrors native
// plan_filters_keep_competing_effects_and_uuid_selection_never_falls_back_to_names.
func checkOrchPlanSelectors(t *testing.T, ctx context.Context, dbPath string, run func(...string) (int, string)) string {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const quiet = "22222222-2222-4222-8222-222222222222"
	const shift = "33333333-3333-4333-8333-333333333333"
	const missing = "55555555-5555-4555-8555-555555555555"
	for _, plan := range []struct {
		id, name, fields string
		priority         int
	}{
		{quiet, "Quiet", `{"state":"focus"}`, 1},
		{shift, "Shift", `{"state":"awake"}`, 2},
		{"44444444-4444-4444-8444-444444444444", shift, "{}", 3},
		{"66666666-6666-4666-8666-666666666666", missing, "{}", 4},
	} {
		_, err := tx.ExecContext(ctx, `INSERT INTO orchestration_plans(id,name,revision,priority,enabled,schedule,fields)
			VALUES(?,?,1,?,1,'{"kind":"always"}',?)`, plan.id, plan.name, plan.priority, plan.fields)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO orchestration_plan_targets VALUES(?,0,'{"kind":"all"}')`, plan.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	before := orchParityChangeCursor(t, ctx, db)
	status, overview := run("orch", "--plan", "Quiet", "--at", "2023-11-14T22:13:20Z", "--json")
	var view orchestration.OverviewView
	if err := json.Unmarshal([]byte(overview), &view); status != 0 || err != nil ||
		view.SelectedPlanID == nil || *view.SelectedPlanID != quiet || len(view.Members) == 0 ||
		len(view.Timeline) != 1 || len(view.Timeline[0].PlanIDs) != 1 || view.Timeline[0].PlanIDs[0] != quiet {
		t.Fatalf("filtered plan overview: exit %d, decode %v, body %s", status, err, overview)
	}
	for _, member := range view.Members {
		state := member.Effective.State
		if state.Value != "awake" || state.Source.PlanID == nil || *state.Source.PlanID != shift {
			t.Fatalf("filtered plan displaced Shift's effective state for %s: %s", member.Name, overview)
		}
	}

	status, exact := run("orch", "plan", "show", shift, "--json")
	var plans orchestration.PlansView
	if err := json.Unmarshal([]byte(exact), &plans); status != 0 || err != nil ||
		len(plans.Plans) != 1 || plans.Plans[0].ID != shift || plans.Plans[0].Name != "Shift" {
		t.Fatalf("exact plan ID with a same-spelled name: exit %d, decode %v, body %s", status, err, exact)
	}
	notFound := requireOrchReadRefusal(t, run, 3, "ORCH_PLAN_NOT_FOUND", "orch", "plan", "show", missing, "--json")
	if after := orchParityChangeCursor(t, ctx, db); after != before {
		t.Fatalf("plan reads advanced the change cursor from %d to %d", before, after)
	}
	return strings.Join([]string{strings.TrimSpace(overview), strings.TrimSpace(exact), notFound}, "\n")
}

// checkOrchTimedRoutes mirrors native routes_at_a_chosen_time_follow_that_time_s_rule_and_grants
// and checks the grant's exact, directional expiry while the plan is paused.
func checkOrchTimedRoutes(t *testing.T, ctx context.Context, dbPath, alice, bob string, run func(...string) (int, string)) string {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	const plan = "77777777-7777-4777-8777-777777777777"
	const start, until, end int64 = 1700000000000, 1700001800000, 1700003600000
	schedule := fmt.Sprintf(`{"kind":"once","startMs":%d,"endMs":%d}`, start, end)
	if _, err := tx.ExecContext(ctx, `INSERT INTO orchestration_plans(id,name,revision,priority,enabled,schedule,fields)
		VALUES(?,'Pause',1,5,1,?,'{"sending":"paused"}')`, plan, schedule); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO orchestration_plan_targets VALUES(?,0,'{"kind":"all"}')`, plan); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO orchestration_route_grants(from_id,to_id,until_ms) VALUES(?,?,?)`,
		alice, bob, until); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	before := orchParityChangeCursor(t, ctx, db)
	var answers []string
	for _, row := range []struct {
		at            int64
		forward, back string
		granted       bool
	}{
		{start - 1, "allowed", "allowed", false},
		{until - 1, "allowed", "blocked", true},
		{until, "blocked", "blocked", false},
	} {
		at := time.UnixMilli(row.at).UTC().Format(time.RFC3339Nano)
		status, body := run("orch", "routes", "--at", at, "--json")
		var view struct {
			AtMs   int64 `json:"atMs"`
			Routes []struct {
				From, To, Verdict string
				Source            struct {
					Kind         string
					GrantUntilMs int64
				}
			}
		}
		if err := json.Unmarshal([]byte(body), &view); status != 0 || err != nil || view.AtMs != row.at || len(view.Routes) != 2 {
			t.Fatalf("routes at %s: exit %d, decode %v, body %s", at, status, err, body)
		}
		forward, back := view.Routes[0], view.Routes[1]
		if forward.From != alice || forward.To != bob || forward.Verdict != row.forward ||
			back.From != bob || back.To != alice || back.Verdict != row.back ||
			(forward.Source.Kind == "grant") != row.granted || back.Source.Kind == "grant" ||
			row.granted && forward.Source.GrantUntilMs != until {
			t.Fatalf("routes at %s: want Alice→Bob %s and Bob→Alice %s, with grant=%t; got %s",
				at, row.forward, row.back, row.granted, body)
		}
		if after := orchParityChangeCursor(t, ctx, db); after != before {
			t.Fatalf("routes at %s advanced the change cursor from %d to %d", at, before, after)
		}
		answers = append(answers, strings.TrimSpace(body))
	}
	return strings.Join(answers, "\n")
}

// checkOrchRetainedTalks isolates the CLI read from producer policy timing.
// Both arms receive the same synthetic requests, holds and resume mark.
func checkOrchRetainedTalks(t *testing.T, ctx context.Context, root home.Root, alice, bob core.IdentityID, run func(...string) (int, string)) string {
	t.Helper()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	requests := storage.NewRequestService(store, wallClock{})
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	now := time.Now()
	resumed := uint64(now.Add(-20 * time.Minute).UnixMilli())
	type retainedRequest struct {
		from, to          core.IdentityID
		prepared, expires time.Time
		heldState         string
	}
	rows := []retainedRequest{
		{alice, bob, now.Add(-45 * time.Minute), now.Add(time.Minute), ""},
		{bob, alice, now.Add(-10 * time.Minute), now.Add(time.Minute), ""},
		{alice, bob, now.Add(-5 * time.Minute), now.Add(-time.Minute), "expired_unsent"},
		{bob, alice, now.Add(-4 * time.Minute), now.Add(10 * time.Minute), "held"},
	}
	ids := make([]core.RequestID, len(rows))
	for i, row := range rows {
		serial := fmt.Sprintf("dfbcf185-9cba-4feb-8eda-%012d", i+1)
		id := core.RequestID("req_" + serial)
		ids[i] = id
		if _, err := requests.Enqueue(ctx, core.PrepareRequest{
			RequestID: id, AttemptID: core.AttemptID(serial), Kind: core.RequestKindRequest,
			Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &row.from},
			Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &row.to}, Recipient: &row.to,
			Message: "Retained talk fixture", ExpiresAtMs: uint64(now.Add(10 * time.Minute).UnixMilli()), RetentionDays: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i, row := range rows {
		if _, err := tx.ExecContext(ctx, "UPDATE request_attempts SET prepared_at_ms=?,expires_at_ms=? WHERE request_id=?",
			row.prepared.UnixMilli(), row.expires.UnixMilli(), ids[i]); err != nil {
			t.Fatal(err)
		}
		if row.heldState != "" {
			if _, err := tx.ExecContext(ctx, "INSERT INTO orchestration_talk_holds(request_id,from_id,to_id,held_ms) VALUES(?,?,?,?)",
				ids[i], row.from, row.to, row.prepared.UnixMilli()); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO orchestration_talk_resumes(first_id,second_id,resumed_ms) VALUES(?,?,?)",
		alice, bob, resumed); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	before := orchParityChangeCursor(t, ctx, db)
	status, body := run("orch", "talks", "--member", "Alice", "--json")
	var view orchestration.TalksView
	if err := json.Unmarshal([]byte(body), &view); status != 0 || err != nil ||
		len(view.Pairs) != 1 || view.WindowMs != 3_600_000 || view.NextAfter != nil {
		t.Fatalf("retained talks: exit %d, decode %v, body %s", status, err, body)
	}
	pair := view.Pairs[0]
	if pair.Members[0].IdentityID != alice || pair.Members[1].IdentityID != bob ||
		pair.Count != 1 || pair.WindowStartMs != resumed || pair.LastAtMs == nil ||
		*pair.LastAtMs != uint64(rows[3].prepared.UnixMilli()) || pair.State != "held" ||
		pair.HeldCount != 2 || len(pair.Held) != 2 {
		t.Fatalf("retained pair did not reflect the resume window and holds: %s", body)
	}
	for i, hold := range pair.Held {
		row := rows[i+2]
		if hold.RequestID != ids[i+2] || hold.FromID != row.from || hold.ToID != row.to ||
			hold.State != row.heldState || hold.CreatedAtMs != uint64(row.prepared.UnixMilli()) ||
			hold.ExpiresAtMs != uint64(row.expires.UnixMilli()) {
			t.Fatalf("held evidence %d did not match its retained request: %s", i, body)
		}
	}
	if after := orchParityChangeCursor(t, ctx, db); after != before {
		t.Fatalf("talk reads advanced the change cursor from %d to %d", before, after)
	}
	return strings.TrimSpace(body)
}

func requireOrchReadRefusal(t *testing.T, run func(...string) (int, string), wantStatus int, code string, args ...string) string {
	t.Helper()
	status, body := run(args...)
	var fault struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &fault); status != wantStatus || err != nil || fault.Error.Code != code {
		t.Fatalf("%v: exit %d (want %d), decode %v, want %s, body %s", args, status, wantStatus, err, code, body)
	}
	return strings.TrimSpace(body)
}

func orchParityChangeCursor(t *testing.T, ctx context.Context, db *sql.DB) uint64 {
	t.Helper()
	var value uint64
	if err := db.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

// checkOrchPaging checks the hard cursor boundaries through the real CLI.
func checkOrchPaging(t *testing.T, ctx context.Context, root home.Root, alice, bob string, run func(...string) (int, string)) string {
	t.Helper()
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cursor := func() uint64 {
		t.Helper()
		var count uint64
		if err := db.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	before := cursor()
	jobPages := checkOrchJobPages(t, alice, run)
	routePages := checkOrchRoutePages(t, alice, bob, run)
	if after := cursor(); after != before {
		t.Fatalf("job and route paging advanced the change cursor: %d to %d", before, after)
	}

	// The directional route pages use only Alice and Bob. Add a third
	// member for two held talk pairs sharing Alice.
	cara := seedOrchTalkPage(t, ctx, root, db, core.IdentityID(alice), core.IdentityID(bob))
	before = cursor()
	talkPages := checkOrchTalkPages(t, core.IdentityID(alice), core.IdentityID(bob), cara, run)
	if after := cursor(); after != before {
		t.Fatalf("retained talk paging advanced the change cursor: %d to %d", before, after)
	}
	return strings.Join([]string{jobPages, routePages, talkPages}, "\n")
}

func checkOrchJobPages(t *testing.T, owner string, run func(...string) (int, string)) string {
	t.Helper()
	read := func(wantID string, continuation ...string) (orchestration.JobListView, string) {
		t.Helper()
		args := append([]string{"orch", "job", "ls", "--owner", "Alice", "--limit", "1", "--json"}, continuation...)
		code, body := run(args...)
		var view orchestration.JobListView
		if err := json.Unmarshal([]byte(body), &view); code != 0 || err != nil || len(view.Jobs) != 1 ||
			view.Jobs[0].DisplayID != wantID || view.Jobs[0].Target.IdentityID == nil || string(*view.Jobs[0].Target.IdentityID) != owner {
			t.Fatalf("filtered job page %v: exit %d, decode %v, body %s", continuation, code, err, body)
		}
		return view, strings.TrimSpace(body)
	}
	first, firstJSON := read("j1")
	if first.NextCursor == nil {
		t.Fatalf("first filtered job page omitted its cursor: %s", firstJSON)
	}
	raw, err := base64.RawURLEncoding.DecodeString(*first.NextCursor)
	want := fmt.Sprintf(`{"version":1,"after":1,"room":null,"owner":%q,"job":null}`, owner)
	if err != nil || string(raw) != want {
		t.Fatalf("job cursor = %s (%v), want %s", raw, err, want)
	}
	second, secondJSON := read("j3", "--cursor", *first.NextCursor)
	if second.NextCursor != nil {
		t.Fatalf("last filtered job page returned another cursor: %s", secondJSON)
	}
	code, denied := run("orch", "job", "ls", "--owner", "Bob", "--limit", "1", "--cursor", *first.NextCursor, "--json")
	var failure struct{ Error struct{ Code string } }
	if err := json.Unmarshal([]byte(denied), &failure); code != 1 || err != nil || failure.Error.Code != "ORCH_INPUT_INVALID" {
		t.Fatalf("job cursor under another owner: exit %d, decode %v, body %s", code, err, denied)
	}
	// The cursor encodes a per-world identity UUID. Its raw bytes were
	// verified above and the original token was used for both requests.
	firstJSON = strings.Replace(firstJSON, *first.NextCursor, "<Alice job cursor>", 1)
	return strings.Join([]string{firstJSON, secondJSON, strings.TrimSpace(denied)}, "\n")
}

func checkOrchRoutePages(t *testing.T, alice, bob string, run func(...string) (int, string)) string {
	t.Helper()
	read := func(from, to string, continuation ...string) (orchestration.RoutesView, string) {
		t.Helper()
		args := append([]string{"orch", "routes", "--limit", "1", "--json"}, continuation...)
		code, body := run(args...)
		var view orchestration.RoutesView
		if err := json.Unmarshal([]byte(body), &view); code != 0 || err != nil || len(view.Routes) != 1 ||
			string(view.Routes[0].FromID) != from || string(view.Routes[0].ToID) != to {
			t.Fatalf("directional route page %v: exit %d, decode %v, body %s", continuation, code, err, body)
		}
		return view, strings.TrimSpace(body)
	}
	first, firstJSON := read(alice, bob)
	if first.NextAfter == nil || *first.NextAfter != alice+":"+bob {
		t.Fatalf("route cursor did not identify the exact direction: %s", firstJSON)
	}
	second, secondJSON := read(bob, alice, "--after", *first.NextAfter)
	if second.NextAfter != nil {
		t.Fatalf("last route page returned another cursor: %s", secondJSON)
	}
	return firstJSON + "\n" + secondJSON
}

func seedOrchTalkPage(t *testing.T, ctx context.Context, root home.Root, db *sql.DB, alice, bob core.IdentityID) core.IdentityID {
	t.Helper()
	// The greatest RFC 4122 variant UUID with version 4 sorts after the
	// generated IDs in both worlds and gives the pages a stable order.
	const cara core.IdentityID = "ffffffff-ffff-4fff-bfff-ffffffffffff"
	if _, err := db.ExecContext(ctx, `INSERT INTO identities (id,name,canonical_name,created_at,updated_at,lifetime)
		VALUES (?,'Cara','cara','1970-01-01T00:00:01Z','1970-01-01T00:00:01Z','saved')`, cara); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	requests := storage.NewRequestService(store, wallClock{})
	now := time.Now()
	for i, to := range []core.IdentityID{bob, cara} {
		serial := fmt.Sprintf("dfbcf185-9cba-4feb-8eda-%012d", i+1)
		id := core.RequestID("req_" + serial)
		if _, err := requests.Enqueue(ctx, core.PrepareRequest{
			RequestID: id, AttemptID: core.AttemptID(serial), Kind: core.RequestKindRequest,
			Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &alice},
			Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &to}, Recipient: &to,
			Message: "Held talk paging fixture", ExpiresAtMs: uint64(now.Add(10 * time.Minute).UnixMilli()), RetentionDays: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO orchestration_talk_holds(request_id,from_id,to_id,held_ms) VALUES(?,?,?,?)",
			id, alice, to, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	return cara
}

func checkOrchTalkPages(t *testing.T, alice, bob, cara core.IdentityID, run func(...string) (int, string)) string {
	t.Helper()
	read := func(peer core.IdentityID, continuation ...string) (orchestration.TalksView, string) {
		t.Helper()
		args := append([]string{"orch", "talks", "--member", "Alice", "--limit", "1", "--json"}, continuation...)
		code, body := run(args...)
		var view orchestration.TalksView
		if err := json.Unmarshal([]byte(body), &view); code != 0 || err != nil || len(view.Pairs) != 1 {
			t.Fatalf("retained talk page %v: exit %d, decode %v, body %s", continuation, code, err, body)
		}
		pair := view.Pairs[0]
		if pair.Members[0].IdentityID != alice || pair.Members[1].IdentityID != peer ||
			pair.State != "held" || pair.HeldCount != 1 || len(pair.Held) != 1 || pair.Held[0].ToID != peer {
			t.Fatalf("talk page must contain only Alice and %s's held pair: %s", peer, body)
		}
		return view, strings.TrimSpace(body)
	}
	first, firstJSON := read(bob)
	if first.NextAfter == nil || *first.NextAfter != string(alice)+":"+string(bob) {
		t.Fatalf("talk cursor did not identify the exact last pair: %s", firstJSON)
	}
	second, secondJSON := read(cara, "--after", *first.NextAfter)
	if second.NextAfter != nil {
		t.Fatalf("last talk page returned another cursor: %s", secondJSON)
	}
	return firstJSON + "\n" + secondJSON
}

// TestOrchJobSendMatchesNative pins native orch job send (CLI-33) to an
// owner with no binding, so the request is only queued: the preview, an
// unknown and an ownerless job, a send under an exact operation id, its
// receipt replay, and a second send. Request ids are numbered by first
// use; the operation ids are fixed. No host is involved.
func TestOrchJobSendMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	runtimes := []orchParityRuntime{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, orchParityRuntime{"native", native, "TMT_HOME"})
	}
	// Every row names its operation id: native generates a random one
	// otherwise, and prints it in previews and refusals.
	const first, second = "55555555-5555-4555-8555-555555555555", "66666666-6666-4666-8666-666666666666"
	schedule := `"schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}`
	steps := [][]string{
		{"orch", "job", "add", "--file", "owned.json", "--yes", "--json"},
		{"orch", "job", "add", "--file", "ownerless.json", "--yes", "--json"},
		{"orch", "job", "send", "j1", "--operation-id", first, "--json"},
		{"orch", "job", "send", "j9", "--operation-id", first, "--json"},
		{"orch", "job", "send", "j2", "--yes", "--operation-id", first, "--json"},
		{"orch", "job", "send", "j1", "--yes", "--operation-id", first, "--json"},
		{"orch", "job", "send", "j1", "--yes", "--operation-id", first, "--json"},
		{"orch", "job", "send", "j1", "--yes", "--operation-id", second},
		{"orch", "job", "show", "j1", "--json"},
	}
	results := runOrchParitySteps(t, ctx, runtimes, steps, true, map[string]string{
		"owned.json":     `{"ownerIdentityId":"<Alice>","message":"Report the build",` + schedule + `}`,
		"ownerless.json": `{"message":"Nobody owns this",` + schedule + `}`,
	})
	compareOrchParity(t, steps, results)
}
