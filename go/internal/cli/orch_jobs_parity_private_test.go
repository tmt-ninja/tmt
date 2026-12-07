package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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

	requireRefusal := func(code string, args ...string) string {
		t.Helper()
		status, body := run(args...)
		var fault struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(body), &fault); status != 1 || err != nil || fault.Error.Code != code {
			t.Fatalf("%v: exit %d, decode %v, want %s, body %s", args, status, err, code, body)
		}
		return strings.TrimSpace(body)
	}
	duplicate := requireRefusal("ORCH_INPUT_INVALID", "orch", "preview", "--file", "duplicate.json", "--at", at, "--json")
	requireUnchanged("duplicate-key refusal")
	if _, err := db.ExecContext(ctx, `INSERT INTO _migrations(version,name,applied_at)
		SELECT MAX(version)+1,'future','fixture' FROM _migrations`); err != nil {
		t.Fatal(err)
	}
	future := requireRefusal("ORCH_STORAGE_UNAVAILABLE", "orch", "--json")
	requireUnchanged("future-schema refusal")
	return strings.Join([]string{strings.TrimSpace(preview), duplicate, future}, "\n")
}

func orchParityChangeCursor(t *testing.T, ctx context.Context, db *sql.DB) uint64 {
	t.Helper()
	var value uint64
	if err := db.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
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
