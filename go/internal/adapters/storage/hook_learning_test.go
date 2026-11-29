package storage

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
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
		VALUES(?1,?2,?3,'claude','fixture-session',13,'runtime',6500)`, hookUsageBatch, bindingOwnerID, bindingID1)
	if got, err := store.ReadHookLearningOwner(ctx, event); err != nil || got != nil {
		t.Fatalf("stale event selected owner = %+v, %v", got, err)
	}
	if changed, err := store.CommitHookLearning(ctx, event, owner); err != nil || changed || hookLearningRow(t, store) != before {
		t.Fatalf("batch drift changed stored diagnostic = %v, %v", changed, err)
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
