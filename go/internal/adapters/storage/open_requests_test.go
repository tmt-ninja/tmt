package storage

import (
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestOpenRequestReminderFollowsTheInboxRule(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	clock := &requestClock{ms: 10_000}
	service := NewRequestService(store, clock)
	receipts := map[core.RequestID]core.Receipt{}
	id := func(n int) core.RequestID {
		return core.RequestID(fmt.Sprintf("req_020b1600-4d94-4f36-91e0-%012d", n))
	}
	for n := 1; n <= 5; n++ {
		in := holdRequest()
		in.RequestID, in.AttemptID, in.Wait, in.ExpiresAtMs = id(n), core.AttemptID(fmt.Sprint("a", n)), false, 900_000
		clock.ms++
		prepared, err := service.Enqueue(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		receipts[in.RequestID] = prepared.Receipt
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The first is still held by Digest, and the running turn answers the second.
	exec("INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms) VALUES(?,?,'fyi','incoming',10100)", bindingOwnerID, id(1))
	exec("INSERT INTO request_passthrough(request_id,delivered_at_ms,state,records_reply,prompt_text) VALUES(?,10100,'pending',1,'x')", id(2))
	exec("UPDATE request_attempts SET recipient_attention_acknowledged_revision=recipient_attention_revision")
	read := func() (out core.CallerContextSnapshot) {
		t.Helper()
		if err := store.transact(ctx, true, func(r records) error { return contextOpen(r, bindingOwnerID, 10_200, &out) }); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := read()
	if got.Open != 5 || got.OpenCaptured != 1 || len(got.OldestOpen) != contextOpenRequests {
		t.Fatalf("open = %+v", got)
	}
	for i, open := range got.OldestOpen {
		if open.RequestID != id(i+2) || open.Captured != (i == 0) || open.Receipt != receipts[id(i+2)] || open.Prompt == nil || open.Sender == nil {
			t.Fatalf("shown request %d = %+v", i, open)
		}
	}
	// Only an answer takes one off the list.
	if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: id(3), Receipt: receipts[id(3)], Body: "done"}); err != nil {
		t.Fatal(err)
	}
	if got = read(); got.Open != 4 || got.OldestOpen[1].RequestID != id(4) {
		t.Fatalf("after one answer = %+v", got)
	}
}
