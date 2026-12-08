package storage

import (
	"testing"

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

// The public read is the inner one at a moment: it sees a request handed
// over just now, and none once the prompt's write has given it a turn.
func TestHandoverPendingReadsTheRequestTables(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	var _ ports.RuntimeUsageStore = store
	ask := func(now uint64) bool {
		t.Helper()
		pending, err := store.HandoverPending(t.Context(), bindingOwnerID, now)
		if err != nil {
			t.Fatal(err)
		}
		return pending
	}
	if ask(10_001) {
		t.Fatal("pending with no request handed over")
	}
	seedPiPromptRequest(t, store, "woken", "request text", 10_000)
	if !ask(10_001) || ask(9_999) || ask(10_001+core.DeliveryTurnWindowMs) {
		t.Fatalf("pending at 10001, before it and past the window = %t, %t, %t; want true, false, false",
			ask(10_001), ask(9_999), ask(10_001+core.DeliveryTurnWindowMs))
	}
	if ask(10_001); ask(10_001) != true {
		t.Fatal("asking changed the answer")
	}
}
