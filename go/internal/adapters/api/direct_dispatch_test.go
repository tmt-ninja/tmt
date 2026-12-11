package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type fakeDirectDispatcher struct {
	result core.DirectDispatchResult
	err    error
}

func (d *fakeDirectDispatcher) ReadDispatchReceipt(context.Context, core.DispatchOperationID) (*core.DispatchReceipt, error) {
	return &d.result.Receipt, d.err
}

func (d *fakeDirectDispatcher) DispatchDirect(context.Context, core.DirectDispatchInput) (core.DirectDispatchResult, error) {
	return d.result, d.err
}

func TestDirectDispatchProjectsWakeOnlyFromFreshExactQueue(t *testing.T) {
	item := core.DispatchItem{RecipientID: "11111111-1111-4111-8111-111111111111",
		RequestID: "req_22222222-2222-4222-8222-222222222222", Acceptance: core.DispatchQueued}
	in := core.DirectDispatchInput{OperationID: "33333333-3333-4333-8333-333333333333", RecipientID: item.RecipientID}
	wake := core.DirectDispatchWake{SenderName: "Sender", Message: "literal"}
	dispatcher := &fakeDirectDispatcher{result: core.DirectDispatchResult{
		Receipt: core.DispatchReceipt{OperationID: in.OperationID, CreatedAtMs: 1, Items: []core.DispatchItem{item}},
		Created: true, Wake: &wake,
	}}
	calls := 0
	deliver := func(_ context.Context, accepted core.DispatchItem, got core.DirectDispatchWake) core.WakeState {
		calls++
		if accepted != item || got != wake {
			t.Fatalf("advisory evidence changed: %+v", got)
		}
		return core.WakeUnavailable
	}
	first, failure := CreateDirectDispatch(t.Context(), dispatcher, in, deliver)
	raw, err := json.Marshal(first)
	var projected struct {
		Wake struct {
			Status         string
			PaneAttempted  *bool
			AgentProcessed *bool
		}
	}
	if failure != nil || err != nil || json.Unmarshal(raw, &projected) != nil || calls != 1 ||
		projected.Wake.Status != "unavailable" || projected.Wake.PaneAttempted == nil ||
		*projected.Wake.PaneAttempted || projected.Wake.AgentProcessed != nil {
		t.Fatalf("fresh projection = %s, calls %d, fault %+v, error %v", raw, calls, failure, err)
	}
	dispatcher.result.Created = false
	replay, failure := CreateDirectDispatch(t.Context(), dispatcher, in, deliver)
	if failure != nil || replay.Wake != nil || calls != 1 || replay.DispatchReceipt.Items[0] != item {
		t.Fatalf("replay = %+v, calls %d, fault %+v", replay, calls, failure)
	}
	receipt, failure := ReadDispatchReceipt(t.Context(), dispatcher, in.OperationID)
	if failure != nil || receipt.Items[0] != item || calls != 1 {
		t.Fatalf("read receipt = %+v, calls %d, fault %+v", receipt, calls, failure)
	}
}
