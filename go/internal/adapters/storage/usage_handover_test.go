package storage

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// The read before a prompt's usage reading and the prompt's own write select
// the same requests (native has_pending and open share PENDING_FROM,
// storage/requests/turns.rs :7-53): a request is pending exactly while the
// write would still give it this turn.
func TestHandoverPendingIsWhatThePromptsWriteWouldOpen(t *testing.T) {
	parallelStorageFixture(t)
	const handed = 10_000
	pending := func(t *testing.T, store *Storage, now uint64) (got bool) {
		t.Helper()
		if err := store.transact(t.Context(), true, func(r records) (err error) {
			got, err = handoverPending(r, bindingOwnerID, now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for name, tc := range map[string]struct {
		edit string
		now  uint64
		want bool
	}{
		"handed over, no turn yet":       {now: handed + 1, want: true},
		"at the moment it was prepared":  {now: handed, want: true},
		"prepared after this moment":     {now: handed - 1},
		"at the end of the bound window": {now: handed + core.DeliveryTurnWindowMs, want: true},
		"past the bound window":          {now: handed + core.DeliveryTurnWindowMs + 1},
		"withdrawn":                      {edit: "UPDATE request_attempts SET withdrawn_at_ms=10001,withdrawal_reason='gone'", now: handed + 1},
		"never sent":                     {edit: "UPDATE request_attempts SET wake_state='not_attempted'", now: handed + 1},
		"typed through":                  {edit: "INSERT INTO request_passthrough(request_id,delivered_at_ms,state) VALUES ('woken',10000,'pending')", now: handed + 1},
		"a turn already has it":          {edit: "INSERT INTO request_turns(request_id,started_ms) VALUES ('woken',10001)", now: handed + 2},
	} {
		t.Run(name, func(t *testing.T) {
			store := bindingFixture(t)
			publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			if pending(t, store, tc.now) {
				t.Fatal("pending with no request handed over")
			}
			seedPiPromptRequest(t, store, "woken", "request text", handed)
			if tc.edit != "" {
				editResumeFixture(t, store, tc.edit)
			}
			if got := pending(t, store, tc.now); got != tc.want {
				t.Fatalf("pending = %t, want %t", got, tc.want)
			}
			var opened bool
			if err := store.transact(t.Context(), false, func(r records) (err error) {
				opened, err = openPromptRequestTurns(r, bindingOwnerID, tc.now)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if opened != tc.want {
				t.Fatalf("the prompt's write opened a turn: %t, the read said pending: %t", opened, tc.want)
			}
			if pending(t, store, tc.now) {
				t.Fatal("still pending after the prompt's write")
			}
		})
	}
}

// Only the public read of a usage target says whether a handover is pending.
// The hook path compares two targets whole (hook_usage.go), so its reader
// must leave the member false whatever the request tables hold.
func TestRuntimeUsageTargetNamesAPendingHandoverOnlyInThePublicRead(t *testing.T) {
	store := runtimeUsageFixture(t)
	if runtimeUsageTarget(t, store).HandoverPending {
		t.Fatal("pending with no request handed over")
	}
	seedPiPromptRequest(t, store, "woken", "request text", uint64(time.Now().UnixMilli()))
	target := runtimeUsageTarget(t, store)
	if !target.HandoverPending {
		t.Fatal("the public read does not name the pending handover")
	}
	if err := store.transact(t.Context(), true, func(r records) error {
		inner, err := readRuntimeUsageTarget(r, bindingOwnerID)
		if err != nil || inner == nil || inner.HandoverPending {
			t.Fatalf("the inner reader = %+v, %v; want a target with the member false", inner, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The member is no part of the commit's fence: a sample taken on this
	// target still commits.
	ok, err := store.RememberRuntimeUsageSource(t.Context(), target, new("project/session.jsonl"))
	if err != nil || !ok {
		t.Fatalf("remember a source on a target with a pending handover = %t, %v", ok, err)
	}
	var _ ports.RuntimeUsageStore = store
}
