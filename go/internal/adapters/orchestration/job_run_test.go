package orchestration

import (
	"context"
	json "encoding/json/v2"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type fakeJobRunner struct {
	result core.OrchJobRunResult
	got    core.OrchJobRunInput
}

func (r *fakeJobRunner) RunJob(_ context.Context, input core.OrchJobRunInput) (core.OrchJobRunResult, error) {
	r.got = input
	return r.result, nil
}

func TestJobRunOnlyFreshQueuedAcceptanceMayWake(t *testing.T) {
	const job = "11111111-1111-4111-8111-111111111111"
	operation := core.DispatchOperationID("22222222-2222-4222-8222-222222222222")
	item := core.DispatchItem{
		RequestID: "req_33333333-3333-4333-8333-333333333333", RecipientID: "44444444-4444-4444-8444-444444444444",
		Acceptance: core.DispatchQueued,
	}
	exact := core.OrchJobRunWake{SenderName: "Scheduler", Message: " once \x00雪 "}
	acceptance := core.OrchJobRunAcceptance{
		RunID: 5, Created: true, Wake: &exact,
		Receipt: core.DispatchReceipt{OperationID: operation, CreatedAtMs: 10, Items: []core.DispatchItem{item}},
	}
	store := &fakeJobRunner{result: core.OrchJobRunResult{Outcome: core.OrchJobRunAccepted, Acceptance: &acceptance}}
	cmd := JobRunRequest{JobID: job, Revision: 1, SlotMs: -1, ManualOperationID: &operation}
	sender := core.Originator{Kind: core.OriginatorUnknown}
	var called int
	wake := func(_ context.Context, got core.DispatchItem, evidence core.OrchJobRunWake) core.WakeState {
		called++
		if got != item || evidence != exact {
			t.Fatalf("post-commit evidence changed: %+v %+v", got, evidence)
		}
		return core.WakeSent
	}
	first, failure := RunJob(t.Context(), store, cmd, sender, nil, 90, wake)
	if failure != nil || first.Created == nil || !*first.Created || first.Dispatch == nil || first.Dispatch.Wake == nil ||
		first.Dispatch.Wake.Status != "sent" || first.Dispatch.Wake.PaneAttempted == nil || !*first.Dispatch.Wake.PaneAttempted ||
		store.got.SlotMs != -1 || store.got.ManualOperationID != &operation {
		t.Fatalf("acceptance = %+v, input = %+v, failure = %+v", first, store.got, failure)
	}
	acceptance.Created = false
	replay, failure := RunJob(t.Context(), store, cmd, sender, nil, 90, wake)
	if failure != nil || replay.Created == nil || *replay.Created || replay.Dispatch == nil ||
		replay.Dispatch.Wake != nil || called != 1 || replay.Dispatch.Items[0] != item {
		t.Fatalf("replay = %+v, woke %d times, failure = %+v", replay, called, failure)
	}
}

func TestJobRunNonDispatchOutcomesHaveNativeShapes(t *testing.T) {
	slot, next := int64(-10), uint64(12)
	const job = "11111111-1111-4111-8111-111111111111"
	for _, testcase := range []struct {
		result core.OrchJobRunResult
		fields string
	}{
		{core.OrchJobRunResult{Outcome: core.OrchJobRunPaused}, `"outcome":"paused"`},
		{core.OrchJobRunResult{Outcome: core.OrchJobRunHeld, SlotMs: &slot}, `"outcome":"held","slotMs":-10,"journalId":null`},
		{core.OrchJobRunResult{Outcome: core.OrchJobRunWaiting, NextAdmissionAtMs: &next}, `"outcome":"waiting","nextAdmissionAtMs":12`},
	} {
		store := &fakeJobRunner{result: testcase.result}
		view, failure := RunJob(t.Context(), store, JobRunRequest{JobID: job}, core.Originator{Kind: core.OriginatorUnknown}, nil, 90,
			func(context.Context, core.DispatchItem, core.OrchJobRunWake) core.WakeState {
				t.Fatal("non-acceptance granted a wake")
				return core.WakeUnavailable
			})
		raw, err := json.Marshal(view)
		if err != nil || failure != nil || !strings.Contains(string(raw), testcase.fields) || view.Dispatch != nil {
			t.Fatalf("outcome = %s, failure=%+v, err=%v", raw, failure, err)
		}
	}
}
