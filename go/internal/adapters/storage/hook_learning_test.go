package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
)

func hookLearningFixture(t *testing.T) (*Storage, core.HookCaptureLearning, core.ProcessIncarnation) {
	t.Helper()
	store := runtimeUsageFixture(t)
	owner := core.ProcessIncarnation{PID: 12, StartIdentity: "owner"}
	learning := core.HookCaptureLearning{Provider: "claude", Launch: core.HookCaptureLaunch{
		IdentityID: bindingOwnerID, BindingID: bindingID1, OwnerPID: owner.PID, OwnerStart: owner.StartIdentity,
	}}
	editResumeFixture(t, store, `INSERT INTO launch_observations
		(binding_id,preferences_fingerprint,owner_pid,owner_start,driver,created_at_ms,expires_at_ms,status)
		VALUES(?,?,?,?, 'claude',1,2000000000000,'admitted')`, bindingID1, strings.Repeat("a", 64), owner.PID, owner.StartIdentity)
	return store, learning, owner
}

func hookLearningRow(t *testing.T, store *Storage) string {
	t.Helper()
	var row string
	if err := store.db.QueryRowContext(t.Context(), `SELECT json_array(status,step,reason,detail)
		FROM launch_observations WHERE binding_id=?`, bindingID1).Scan(&row); err != nil {
		t.Fatal(err)
	}
	return row
}

func queuedLearningTestEvent(i int, learning core.HookCaptureLearning) core.HookCaptureEvent {
	return core.HookCaptureEvent{
		ID: core.HookEventID(fmt.Sprintf("a9000000-0000-4000-8000-%012d", i)), Version: 1,
		DiagnosticFence: &core.HookDiagnosticFence{}, FollowUp: core.HookCaptureFollowUp{Learning: &learning},
	}
}

// The four rows come from native __flush with a private live owner, exercising
// session_learning.rs::apply_queued stage, success, Digest and settled cases.
func TestQueuedHookLearningMatchesNativeDiagnosticBytes(t *testing.T) {
	store, learning, owner := hookLearningFixture(t)
	raw, err := os.ReadFile("testdata/hook_learning_native_rows.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	expected := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	for i, tc := range []struct {
		before, step, detail string
		change               bool
	}{
		{"", "storage", "stopped:turn:Stop:unbound_session", true},
		{"", "", "", true},
		{"step='storage',reason='not_admitted',detail='digest_stop:capture_failed'", "context", "stopped:turn:Stop:unbound_session", false},
		{"status='settled',step='decode',reason='worker_error',detail='refused:turn:Stop'", "", "", false},
	} {
		if tc.before != "" {
			editResumeFixture(t, store, "UPDATE launch_observations SET "+tc.before+" WHERE binding_id=?", bindingID1)
		}
		value := learning
		if tc.detail != "" {
			value.Step, value.Detail = &tc.step, &tc.detail
		}
		event := queuedLearningTestEvent(i, value)
		if _, err := store.CommitCapture(t.Context(), event); err != nil {
			t.Fatal(err)
		}
		selected, err := store.ReadHookLearningOwner(t.Context(), event)
		if err != nil || selected == nil || *selected != owner {
			t.Fatalf("case %d owner = %+v, %v", i, selected, err)
		}
		if changed, err := store.CommitHookLearning(t.Context(), event, owner); err != nil || changed != tc.change {
			t.Fatalf("case %d write = %v, %v", i, changed, err)
		}
		if row := hookLearningRow(t, store); row != expected[i] {
			t.Fatalf("case %d row = %s, want %s", i, row, expected[i])
		}
		if changed, err := store.CommitHookLearning(t.Context(), event, owner); err != nil || changed {
			t.Fatalf("replay case %d wrote a diagnostic: %v, %v", i, changed, err)
		}
	}
}

func TestPrepareHookDiagnosticMatchesNative(t *testing.T) {
	store, learning, _ := hookLearningFixture(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	const detail = "stopped:turn:Stop:observer_owns_stop"
	learning.Provider, learning.Detail = "agy", new(detail)
	editResumeFixture(t, store, "UPDATE launch_observations SET driver='agy'")
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness='agy',remembered_harness='agy'")
	// Native's side is recorded (nativegolden): the peer links the native
	// hook queue. A recording run compares native's event with Go's as is; a
	// replay compares them with each run's UUIDs numbered by first use.
	peer := nativegolden.Peer(t, "TMT_GO_HOOK_DIAGNOSTIC_ORACLE")
	calls := 0
	fixtureHome := t.TempDir()
	readVersion := func() int {
		t.Helper()
		var found int
		if err := store.db.QueryRowContext(t.Context(), "PRAGMA data_version").Scan(&found); err != nil {
			t.Fatal(err)
		}
		return found
	}
	check := func(t *testing.T, root home.Root, input core.HookCaptureLearning, batch *string, refused bool) {
		t.Helper()
		dataVersion, before := readVersion(), hookLearningRow(t, store)
		event, err := PrepareHookDiagnostic(t.Context(), root, input)
		if refused {
			if err == nil || event != nil {
				t.Fatalf("diagnostic refusal = %+v, %v", event, err)
			}
		} else if err != nil || event == nil || !event.Valid() || event.Capture != nil ||
			event.FollowUp.Usage || event.FollowUp.Transcript != nil || !reflect.DeepEqual(event.FollowUp.Learning, &input) ||
			!equalOptionalText(event.DiagnosticFence.Batch, batch) {
			t.Fatalf("diagnostic event = %+v, %v, expected batch %v", event, err, batch)
		}
		if flavor.NativeCompatible {
			calls++
			stdout := nativegolden.Bytes(t, fmt.Sprintf("event-%d", calls), nil, func() []byte {
				body, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: peer, Args: []string{"diagnostic", root.Database, string(body)}, Dir: fixtureHome,
					Env: []string{"HOME=" + fixtureHome, "XDG_CONFIG_HOME=" + fixtureHome,
						flavor.EnvHome + "=" + filepath.Join(fixtureHome, "state")},
					Timeout: 3 * time.Second, MaxOut: 4096,
				})
				if err != nil || result.ExitCode != 0 {
					t.Fatalf("native diagnostic probe = %+v, %v", result, err)
				}
				return result.Stdout
			})
			if refused {
				if string(stdout) != "refused\n" {
					t.Fatalf("native accepted a refused diagnostic: %q", stdout)
				}
			} else {
				var native, got map[string]any
				if err := json.Unmarshal(stdout, &native); err != nil {
					t.Fatalf("native event = %q: %v", stdout, err)
				}
				if id, _ := native["id"].(string); !core.ValidUUID(id) {
					t.Fatalf("native event ID = %v", native["id"])
				}
				output, err := json.Marshal(event)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(output, &got); err != nil {
					t.Fatal(err)
				}
				delete(native, "id")
				delete(got, "id")
				if nativegolden.Recording() && !reflect.DeepEqual(native, got) ||
					numberUUIDs(t, native) != numberUUIDs(t, got) {
					t.Fatalf("diagnostic event differs: Go %s, native %s", output, stdout)
				}
			}
		}
		if readVersion() != dataVersion || hookLearningRow(t, store) != before {
			t.Fatal("diagnostic preparation changed stored state")
		}
	}
	t.Run("no current batch", func(t *testing.T) { check(t, root, learning, nil, false) })
	editResumeFixture(t, store, `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES(?,?,?,'agy','fixture-session',13,'old-runtime',6500)`, hookUsageBatch, bindingOwnerID, bindingID1)
	t.Run("historical open batch is not current", func(t *testing.T) { check(t, root, learning, nil, false) })
	editResumeFixture(t, store, "UPDATE capture_batches SET runtime_start='runtime'")
	t.Run("current batch", func(t *testing.T) { check(t, root, learning, new(hookUsageBatch), false) })
	for _, tc := range []struct {
		name string
		edit func(*core.HookCaptureLearning)
	}{
		{"invalid ID", func(l *core.HookCaptureLearning) { l.Launch.IdentityID = "alias" }},
		{"unknown identity", func(l *core.HookCaptureLearning) { l.Launch.IdentityID = "11111111-1111-4111-8111-111111111111" }},
		{"wrong binding", func(l *core.HookCaptureLearning) { l.Launch.BindingID = "22222222-2222-4222-8222-222222222222" }},
		{"wrong driver", func(l *core.HookCaptureLearning) { l.Provider = "codex" }},
		{"reused owner", func(l *core.HookCaptureLearning) { l.Launch.OwnerStart = "reused" }},
		{"unknown owner", func(l *core.HookCaptureLearning) { l.Launch.OwnerPID++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := learning
			tc.edit(&input)
			check(t, root, input, nil, true)
		})
	}
	t.Run("missing database", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "absent")
		check(t, home.Root{Dir: dir, Database: filepath.Join(dir, flavor.DatabaseName)}, learning, nil, true)
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("read provisioned an absent root: %v", err)
		}
	})
	t.Run("future schema", func(t *testing.T) {
		editResumeFixture(t, store, "INSERT INTO _migrations(version,name,applied_at) VALUES (?, 'future', '1000')", SchemaVersion+1)
		defer editResumeFixture(t, store, "DELETE FROM _migrations WHERE version=?", SchemaVersion+1)
		check(t, root, learning, nil, true)
	})
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=7000 WHERE id=?", bindingOwnerID)
	t.Run("retired identity", func(t *testing.T) { check(t, root, learning, nil, true) })
}

func TestQueuedHookLearningRequiresExactReceiptDiagnosticBatchAndOwner(t *testing.T) {
	store, learning, owner := hookLearningFixture(t)
	ctx := t.Context()
	learning.Step, learning.Detail = new("storage"), new("refused:turn:Stop")
	event := queuedLearningTestEvent(1, learning)
	if got, err := store.ReadHookLearningOwner(ctx, event); got != nil || !errors.Is(err, errQueuedHookReceipt) {
		t.Fatalf("missing receipt = %+v, %v", got, err)
	}
	if _, err := store.CommitCapture(ctx, event); err != nil {
		t.Fatal(err)
	}
	before := hookLearningRow(t, store)
	wrong := owner
	wrong.StartIdentity = "reused PID"
	if changed, err := store.CommitHookLearning(ctx, event, wrong); err != nil || changed {
		t.Fatalf("reused owner = %v, %v", changed, err)
	}
	if candidate, err := store.ReadHookLearningOwner(ctx, event); err != nil || candidate == nil || *candidate != owner {
		t.Fatalf("original proof = %+v, %v", candidate, err)
	}
	editResumeFixture(t, store, `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES(?1,?2,?3,'claude','fixture-session',13,'prior runtime',6500)`, hookUsageBatch, bindingOwnerID, bindingID1)
	if got, err := store.ReadHookLearningOwner(ctx, event); err != nil || got == nil || *got != owner {
		t.Fatalf("unrelated open batch hid the exact owner = %+v, %v", got, err)
	}
	editResumeFixture(t, store, "UPDATE capture_batches SET runtime_start='runtime' WHERE id=?", hookUsageBatch)
	if got, err := store.ReadHookLearningOwner(ctx, event); err != nil || got != nil {
		t.Fatalf("stale event selected owner = %+v, %v", got, err)
	}
	if changed, err := store.CommitHookLearning(ctx, event, owner); err != nil || changed || hookLearningRow(t, store) != before {
		t.Fatalf("batch drift changed stored diagnostic = %v, %v", changed, err)
	}
}

func TestDirectHookLearningUpdatesOnlyExactExistingLaunch(t *testing.T) {
	store, learning, _ := hookLearningFixture(t)
	ctx := t.Context()
	refuses := func(launch core.HookCaptureLaunch, driver core.DriverName) {
		t.Helper()
		before := hookLearningRow(t, store)
		for _, record := range []func(context.Context, core.HookCaptureLaunch, core.DriverName) (bool, error){
			store.RecordHookWorkerFailure, store.RecordHookNotCurrent, store.RecordHookUnbound,
		} {
			if changed, err := record(ctx, launch, driver); err != nil || changed || hookLearningRow(t, store) != before {
				t.Fatalf("refused direct diagnostic changed launch: %v, %v", changed, err)
			}
		}
	}
	wrong := learning.Launch
	wrong.OwnerStart = "reused PID"
	refuses(wrong, core.DriverClaude)
	refuses(learning.Launch, core.DriverAgy)

	editResumeFixture(t, store, "UPDATE launch_observations SET status='settled'")
	refuses(learning.Launch, core.DriverClaude)
	editResumeFixture(t, store, `UPDATE launch_observations SET status='admitted', step='context',
		reason='in_progress', detail='digest_empty:due_unclaimable'`)
	refuses(learning.Launch, core.DriverClaude)
	editResumeFixture(t, store, "UPDATE launch_observations SET driver='agy',step=NULL,reason=NULL,detail=NULL")
	if changed, err := store.RecordHookWorkerFailure(ctx, learning.Launch, core.DriverAgy); err != nil || !changed {
		t.Fatalf("exact Agy worker failure = %v, %v", changed, err)
	}
	if got := hookLearningRow(t, store); got != `["admitted","input","worker_error",null]` {
		t.Fatalf("worker failure row = %s", got)
	}
	if changed, err := store.RecordHookWorkerFailure(ctx, learning.Launch, core.DriverAgy); err != nil || changed {
		t.Fatalf("repeated worker failure = %v, %v", changed, err)
	}
	editResumeFixture(t, store, "UPDATE launch_observations SET step=NULL,reason=NULL,detail=NULL")
	if changed, err := store.RecordHookNotCurrent(ctx, learning.Launch, core.DriverAgy); err != nil || !changed {
		t.Fatalf("exact Agy NotCurrent note = %v, %v", changed, err)
	}
	if got := hookLearningRow(t, store); got != `["admitted","input","not_admitted","stopped:unknown:not_current"]` {
		t.Fatalf("NotCurrent row = %s", got)
	}
	if changed, err := store.RecordHookUnbound(ctx, learning.Launch, core.DriverAgy); err != nil || !changed {
		t.Fatalf("exact Agy UnboundSession note = %v, %v", changed, err)
	}
	if got := hookLearningRow(t, store); got != `["admitted","input","not_admitted","stopped:unknown:unbound_session"]` {
		t.Fatalf("UnboundSession row = %s", got)
	}
	var receipts int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM hook_capture_receipts").Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("direct diagnostic created %d capture receipts: %v", receipts, err)
	}
}

func TestUnqueuedHookDiagnosticRequiresExactOwnerBindingAndBatchWithoutReceipt(t *testing.T) {
	store, learning, owner := hookLearningFixture(t)
	ctx := t.Context()
	learning.Detail = new("stopped:unknown:observer_owns_stop")
	event := queuedLearningTestEvent(4, learning)
	before := hookLearningRow(t, store)
	wrong := owner
	wrong.StartIdentity = "reused PID"
	refuses := func(input core.HookCaptureEvent, proved core.ProcessIncarnation) {
		t.Helper()
		if changed, err := store.CommitHookDiagnostic(ctx, input, proved); err != nil || changed || hookLearningRow(t, store) != before {
			t.Fatalf("drifted diagnostic changed launch: %v, %v", changed, err)
		}
	}
	refuses(event, wrong)
	otherBinding := learning
	otherBinding.Launch.BindingID = "a9000000-0000-4000-8000-000000000010"
	refuses(queuedLearningTestEvent(10, otherBinding), owner)
	otherDriver := learning
	otherDriver.Provider = "agy"
	refuses(queuedLearningTestEvent(11, otherDriver), owner)
	editResumeFixture(t, store, `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES(?1,?2,?3,'claude','fixture-session',13,'runtime',6500)`, hookUsageBatch, bindingOwnerID, bindingID1)
	refuses(event, owner)
	event.DiagnosticFence.Batch = new(hookUsageBatch)
	if changed, err := store.CommitHookDiagnostic(ctx, event, owner); err != nil || !changed {
		t.Fatalf("exact receiptless diagnostic = %v, %v", changed, err)
	}
	if got := hookLearningRow(t, store); got != `["admitted","input","not_admitted","stopped:unknown:observer_owns_stop"]` {
		t.Fatalf("receiptless diagnostic row = %s", got)
	}
	if changed, err := store.CommitHookDiagnostic(ctx, event, owner); err != nil || changed {
		t.Fatalf("repeated exact diagnostic = %v, %v", changed, err)
	}
	var receipts int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM hook_capture_receipts").Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("receiptless diagnostic created %d receipts: %v", receipts, err)
	}
}

func TestQueuedHookLearningKeepsNativeTokenAndReceiptPrecedence(t *testing.T) {
	store, learning, owner := hookLearningFixture(t)
	ctx := t.Context()
	learning.Detail, learning.Failure = new("unrecognized private text"), new("worker_error")
	event := queuedLearningTestEvent(5, learning)
	if _, err := store.CommitCapture(ctx, event); err != nil {
		t.Fatal(err)
	}
	if changed, err := store.CommitHookLearning(ctx, event, owner); err != nil || !changed {
		t.Fatalf("valid failure fallback = %v, %v", changed, err)
	}
	if row := hookLearningRow(t, store); row != `["admitted","input","worker_error",null]` {
		t.Fatalf("unknown detail reached stored diagnostic: %s", row)
	}
	stopped := queuedLearningTestEvent(6, learning)
	stopped.DiagnosticFence = nil
	stopped.Capture = &core.HookPendingCapture{
		Identity: bindingOwnerID, Binding: bindingID1, Provider: "claude", Session: "fixture-session",
		PID: 13, Start: "runtime", NowMs: 10000, Admitted: core.HookCaptureNoAdmittedStart,
	}
	if err := store.transact(ctx, true, func(r records) error {
		var err error
		stopped.Capture.BindingFingerprint, err = captureBindingFingerprint(r, bindingOwnerID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if receipt, err := store.CommitCapture(ctx, stopped); err != nil || receipt.Outcome != core.HookCaptureNoAdmittedStart {
		t.Fatalf("admitted Stop receipt = %+v, %v", receipt, err)
	}
	if changed, err := store.CommitHookLearning(ctx, stopped, owner); err != nil || !changed {
		t.Fatalf("receipt override = %v, %v", changed, err)
	}
	if row := hookLearningRow(t, store); row != `["admitted","storage","not_admitted","stopped:turn:Stop:no_admitted_start"]` {
		t.Fatalf("no-admitted-start receipt lost precedence: %s", row)
	}
}

// These serialized rows pin native binding/session/launch.rs::diagnostic and
// session_learning/tests.rs::empty_boundary_evidence_is_stored_unshown_and_never_replaces_a_refusal.
func TestDigestOutcomeMatchesNativeDiagnosticBytes(t *testing.T) {
	store, learning, _ := hookLearningFixture(t)
	editResumeFixture(t, store, `UPDATE launch_observations SET step='storage',reason='not_admitted',detail=?`, core.HookLearningNoAdmittedStart)
	for _, tc := range []struct {
		kind   core.DigestLearningOutcomeKind
		token  string
		change bool
		row    string
	}{
		{core.DigestLearningDelivered, "", false, `["admitted","storage","not_admitted","stopped:turn:Stop:no_admitted_start"]`},
		{core.DigestLearningEmpty, "due_unclaimable", true, `["admitted","context","in_progress","digest_empty:due_unclaimable"]`},
		{core.DigestLearningRefused, "launch:owner", true, `["admitted","provider_verification","worker_error","digest_stop:launch:owner"]`},
		{core.DigestLearningRefused, "worker_timeout", true, `["admitted","context","budget_timeout","digest_stop:worker_timeout"]`},
		{core.DigestLearningEmpty, "active_claim", false, `["admitted","context","budget_timeout","digest_stop:worker_timeout"]`},
		{core.DigestLearningDelivered, "", true, `["admitted",null,null,null]`},
		{core.DigestLearningEmpty, "claim_nothing", true, `["admitted","context","in_progress","digest_empty:claim_nothing"]`},
		{core.DigestLearningEmpty, "active_claim", true, `["admitted","context","in_progress","digest_empty:active_claim"]`},
		{core.DigestLearningDelivered, "", true, `["admitted",null,null,null]`},
		{core.DigestLearningRefused, "capture_failed", true, `["admitted","storage","worker_error","digest_stop:capture_failed"]`},
		{core.DigestLearningRefused, "worker_spawn", true, `["admitted","context","spawn_failed","digest_stop:worker_spawn"]`},
		{core.DigestLearningRefused, "launch:deadline", true, `["admitted","provider_verification","budget_timeout","digest_stop:launch:deadline"]`},
		{core.DigestLearningRefused, "checklist_changed", true, `["admitted","context","conflict","digest_stop:checklist_changed"]`},
	} {
		outcome := core.DigestLearningOutcome{Kind: tc.kind, Name: tc.token}
		changed, err := store.RecordDigestOutcome(t.Context(), learning.Launch, core.DriverClaude, outcome)
		if err != nil || changed != tc.change || hookLearningRow(t, store) != tc.row {
			t.Fatalf("%+v: changed = %v, error = %v, row = %s; want changed = %v, row = %s",
				outcome, changed, err, hookLearningRow(t, store), tc.change, tc.row)
		}
		if changed, err := store.RecordDigestOutcome(t.Context(), learning.Launch, core.DriverClaude, outcome); changed || err != nil {
			t.Fatalf("repeat %+v: changed = %v, error = %v", outcome, changed, err)
		}
	}
}

func TestDigestOutcomeRejectsInexactLaunchAndUnknownTokenBeforeUpdate(t *testing.T) {
	store, learning, _ := hookLearningFixture(t)
	editResumeFixture(t, store, `CREATE TRIGGER forbid_digest_update BEFORE UPDATE ON launch_observations
		BEGIN SELECT RAISE(ABORT, 'unexpected diagnostic update'); END`)
	launch := learning.Launch
	refused := core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "capture_failed"}
	badBinding, badPID, badStart := launch, launch, launch
	badBinding.BindingID = "31000000-0000-4000-8000-000000000001"
	badPID.OwnerPID++
	badStart.OwnerStart = "reused"
	before := hookLearningRow(t, store)
	for _, tc := range []struct {
		launch  core.HookCaptureLaunch
		driver  core.DriverName
		outcome core.DigestLearningOutcome
	}{
		{badBinding, core.DriverClaude, refused},
		{badPID, core.DriverClaude, refused},
		{badStart, core.DriverClaude, refused},
		{launch, core.DriverCodex, refused},
		{launch, core.DriverClaude, core.DigestLearningOutcome{}},
		{launch, core.DriverClaude, core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "unrecognized"}},
		{launch, core.DriverClaude, core.DigestLearningOutcome{Kind: core.DigestLearningEmpty, Name: "worker_timeout"}},
		{launch, core.DriverClaude, core.DigestLearningOutcome{Kind: core.DigestLearningDelivered, Name: "active_claim"}},
	} {
		if changed, err := store.RecordDigestOutcome(t.Context(), tc.launch, tc.driver, tc.outcome); changed || err != nil {
			t.Fatalf("invalid target or token %+v: changed = %v, error = %v", tc, changed, err)
		}
	}
	if got := hookLearningRow(t, store); got != before {
		t.Fatalf("wrong target or token changed row: %s", got)
	}

	editResumeFixture(t, store, `DROP TRIGGER forbid_digest_update; UPDATE launch_observations SET status='settled'`)
	editResumeFixture(t, store, `CREATE TRIGGER forbid_digest_update BEFORE UPDATE ON launch_observations
		BEGIN SELECT RAISE(ABORT, 'unexpected diagnostic update'); END`)
	if changed, err := store.RecordDigestOutcome(t.Context(), launch, core.DriverClaude, refused); changed || err != nil {
		t.Fatalf("settled target: changed = %v, error = %v", changed, err)
	}
	if got := hookLearningRow(t, store); got != `["settled",null,null,null]` {
		t.Fatalf("settled target changed row: %s", got)
	}
}

// Native session_learning.rs `keeps`: an observer's failure never replaces
// what an earlier run stored for a launch that is not admitted yet; a binding
// event's failure does, and either may fail an admitted launch in progress.
func TestHookFailureKeepsAnEarlierDiagnosticOnlyForAnObserver(t *testing.T) {
	stored := storedHookDiagnostic{step: new("host_discovery"), reason: new("not_admitted")}
	fail := core.HookLearningUpdate{Kind: core.HookLearningFail, Failure: "worker_error"}
	if next, apply := nextHookDiagnostic("pending", stored, fail, false); apply || *next.reason != "not_admitted" {
		t.Fatalf("observer failure replaced a pending diagnostic: %v %v", apply, *next.reason)
	}
	next, apply := nextHookDiagnostic("pending", stored, fail, true)
	if !apply || *next.step != "host_discovery" || *next.reason != "worker_error" {
		t.Fatalf("binding failure = %v %+v", apply, next)
	}
	admitted := storedHookDiagnostic{step: new("context"), reason: new("in_progress")}
	budget := core.HookLearningUpdate{Kind: core.HookLearningFail, Failure: "budget_timeout"}
	if next, apply := nextHookDiagnostic("admitted", admitted, budget, false); !apply || *next.reason != "budget_timeout" {
		t.Fatalf("admitted observer failure = %v %+v", apply, next)
	}
}

// Native session_learning.rs stage(Input, None): a cleanly admitted launch
// keeps its row; a diagnostic on an admitted launch returns to
// input/in_progress; a no-admitted-start note is cleared; a launch not
// admitted yet keeps an earlier observer's diagnostic unless this callback
// binds.
func TestHookInputStageFollowsNativeStage(t *testing.T) {
	store, learning, _ := hookLearningFixture(t)
	ctx := t.Context()
	stage := func(binding bool, want string) {
		t.Helper()
		if _, err := store.RecordHookInputStage(ctx, learning.Launch, core.DriverAgy, binding); err != nil {
			t.Fatal(err)
		}
		if got := hookLearningRow(t, store); got != want {
			t.Fatalf("staged row = %s, want %s", got, want)
		}
	}
	editResumeFixture(t, store, "UPDATE launch_observations SET driver='agy',status='admitted',step=NULL,reason=NULL,detail=NULL")
	stage(false, `["admitted",null,null,null]`)
	editResumeFixture(t, store, "UPDATE launch_observations SET step='input',reason='not_admitted',detail='stopped:unknown:activity_missing'")
	stage(false, `["admitted","input","in_progress",null]`)
	editResumeFixture(t, store, "UPDATE launch_observations SET step='storage',reason='not_admitted',detail='stopped:turn:Stop:no_admitted_start'")
	stage(false, `["admitted",null,null,null]`)
	editResumeFixture(t, store, "UPDATE launch_observations SET step='context',reason='in_progress',detail='digest_empty:due_unclaimable'")
	stage(false, `["admitted","context","in_progress","digest_empty:due_unclaimable"]`)
	editResumeFixture(t, store, "UPDATE launch_observations SET status='intent',step='host_discovery',reason='not_admitted',detail=NULL")
	stage(false, `["intent","host_discovery","not_admitted",null]`)
	stage(true, `["intent","input","not_admitted",null]`)
	editResumeFixture(t, store, "UPDATE launch_observations SET status='settled'")
	stage(true, `["settled","input","not_admitted",null]`)
}

var anyUUID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// numberUUIDs encodes a document with each distinct UUID replaced by its
// order of first use, so two runs' documents compare by shape and sharing.
func numberUUIDs(t *testing.T, document map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	return anyUUID.ReplaceAllStringFunc(string(encoded), func(id string) string {
		if _, ok := seen[id]; !ok {
			seen[id] = fmt.Sprintf("<uuid-%d>", len(seen)+1)
		}
		return seen[id]
	})
}
