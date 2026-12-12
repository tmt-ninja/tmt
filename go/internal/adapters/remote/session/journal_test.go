package session

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json/v2"
	"strconv"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const (
	journalDay      = 86_400_000
	journalRecovery = 30 * journalDay
)

// control sends one signed subscribe or ack and returns its verified payload.
func (d *ownerDoor) control(session string, sequence int, operation string, input any) map[string]any {
	d.t.Helper()
	wire := d.wire(session, strconv.Itoa(sequence), operation, encode(d.t, input))
	transport := NewMessageService(d.sessions, 1024, nil)
	send := transport.Ack
	if operation == "subscribe" {
		send = transport.Subscribe
	}
	response, err := send(d.t.Context(), nil, encode(d.t, wire))
	if err != nil {
		d.t.Fatalf("%s closed: %v", operation, err)
	}
	return d.verifyReply(d.reply(response), wire)
}

func (d *ownerDoor) subscribe(session string, sequence int, cursor any, limit int) map[string]any {
	return d.control(session, sequence, "subscribe", map[string]any{"cursor": cursor, "limit": limit, "waitMs": 0})
}

func (d *ownerDoor) adoptWire(wire map[string]any, frozen []byte) (remotestore.Owned, error) {
	permit := d.admitted(wire)
	defer permit.Release()
	return permit.Adopt(d.t.Context(), frozen, nil)
}

func (d *ownerDoor) adopted(session string, sequence int, operation string, frozen []byte) (map[string]any, remotestore.Owned) {
	d.t.Helper()
	wire := d.wire(session, strconv.Itoa(sequence), operation, []byte("{}"))
	owned, err := d.adoptWire(wire, frozen)
	if err != nil {
		d.t.Fatal(err)
	}
	return wire, owned
}

func receiptOf(t *testing.T, owned remotestore.Owned) map[string]any {
	var receipt map[string]any
	if err := json.Unmarshal(owned.Receipt, &receipt); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func entries(page map[string]any) []any {
	list, _ := page["entries"].([]any)
	return list
}

// Native tests/admission/journal.rs signed_catchup_retry_checkpoint_and_compaction_keep_separate_ownership.
func TestSignedCatchupRetryCheckpointAndCompactionKeepSeparateOwnership(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	beginning := door.control(session, 1, "subscribe", map[string]any{"cursor": nil, "limit": 50, "waitMs": 1})
	if beginning["reason"] != "timeout" {
		t.Fatalf("empty journal = %v", beginning)
	}
	wire, owned := door.adopted(session, 2, "dispatch.create", []byte("{}"))
	retry := map[string]any{}
	for key, value := range wire {
		retry[key] = value
	}
	retry["sequence"] = "3"
	door.resign(retry)
	again, err := door.adoptWire(retry, []byte("{}"))
	if err != nil || !bytes.Equal(again.Receipt, owned.Receipt) {
		t.Fatalf("retried adoption = %s, %v", again.Receipt, err)
	}
	page := door.subscribe(session, 4, beginning["nextCursor"], 1)
	if list := entries(page); len(list) != 1 || page["hasMore"] != false {
		t.Fatalf("page = %v", page)
	}
	envelope := entries(page)[0].(map[string]any)["envelope"].(map[string]any)
	if got := door.verifyReply(envelope, wire); !equalJSON(t, got, receiptOf(t, owned)) {
		t.Fatalf("entry payload = %v; want the receipt", got)
	}
	cursor := page["nextCursor"]
	for _, sequence := range []int{5, 6} {
		if acked := door.control(session, sequence, "ack", map[string]any{"cursor": cursor}); acked["cursor"] != cursor {
			t.Fatalf("ack = %v", acked)
		}
	}
	empty := door.subscribe(session, 7, cursor, 50)
	if len(entries(empty)) != 0 || empty["nextCursor"] != cursor {
		t.Fatalf("after ack = %v", empty)
	}
	record, err := door.store.OwnedRecord(t.Context(), door.grant, owned.ID, uint64(time.Now().UnixMilli()))
	if err != nil || !bytes.Equal(record.Receipt, owned.Receipt) {
		t.Fatalf("owned record = %s, %v", record.Receipt, err)
	}
}

// Native tests/admission/journal.rs exact_changed_intent_and_another_client_refuse_without_an_entry.
func TestExactChangedIntentAndAnotherClientRefuseWithoutAnEntry(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	wire, _ := door.adopted(session, 1, "dispatch.create", []byte("{}"))
	changed := door.wire(session, "2", "dispatch.create", []byte("{ }"))
	changed["id"] = wire["id"]
	door.resign(changed)
	if _, err := door.adoptWire(changed, []byte("{}")); remoteCode(err) != "REMOTE_INTENT_CONFLICT" {
		t.Fatalf("changed intent = %v", err)
	}
	door.key = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{48}, ed25519.SeedSize))
	door.grant.ClientID = remoteprotocol.NewID()
	door.grant.PublicKey = [32]byte(door.key.Public().(ed25519.PublicKey))
	if _, err := door.store.CommitGrant(t.Context(), door.grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	other := door.open()
	collision := door.wire(other, "1", "dispatch.create", []byte("{}"))
	collision["id"] = wire["id"]
	door.resign(collision)
	if _, err := door.adoptWire(collision, []byte("{}")); remoteCode(err) != "REMOTE_INTENT_CONFLICT" {
		t.Fatalf("another client's ID = %v", err)
	}
	if page := door.subscribe(other, 2, nil, 50); len(entries(page)) != 0 {
		t.Fatalf("refused adoption left entries: %v", page)
	}
}

// Native tests/admission/journal.rs strict_controls_cross_machine_cursors_and_expiry_refuse.
func TestStrictControlsCrossMachineCursorsAndExpiryRefuse(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	for index, input := range []map[string]any{
		{"cursor": nil, "limit": 51, "waitMs": 0},
		{"cursor": nil, "limit": 1, "waitMs": 25001},
		{"cursor": nil, "limit": 1, "waitMs": 0, "extra": true},
		{"limit": 1, "waitMs": 0},
		{"cursor": 7, "limit": 1, "waitMs": 0},
	} {
		if code := door.control(session, index+1, "subscribe", input)["error"].(map[string]any)["code"]; code != "REMOTE_INPUT_INVALID" {
			t.Fatalf("subscribe %v = %v", input, code)
		}
	}
	wire, owned := door.adopted(session, 6, "dispatch.create", []byte("{}"))
	cursor := door.subscribe(session, 7, nil, 50)["nextCursor"].(string)
	other := newOwnerDoor(t, doorOptions{})
	otherSession := other.open()
	if code := other.control(otherSession, 1, "ack", map[string]any{"cursor": cursor})["error"].(map[string]any)["code"]; code != "REMOTE_CURSOR_EXPIRED" {
		t.Fatalf("another machine's cursor = %v", code)
	}
	now := uint64(time.Now().UnixMilli())
	if _, err := door.store.JournalPage(t.Context(), door.grant, &cursor, 50, now+journalDay); remoteCode(err) != "REMOTE_CURSOR_EXPIRED" {
		t.Fatalf("day-old cursor = %v", err)
	}
	if page, err := door.store.JournalPage(t.Context(), door.grant, nil, 50, now+journalDay); err != nil || len(page.Entries) != 0 {
		t.Fatalf("page after a day = %+v, %v", page, err)
	}
	if record, err := door.store.OwnedRecord(t.Context(), door.grant, wire["id"].(string), now+journalDay); err != nil || !bytes.Equal(record.Receipt, owned.Receipt) {
		t.Fatalf("ownership after a day = %s, %v", record.Receipt, err)
	}
	if _, err := door.store.OwnedRecord(t.Context(), door.grant, owned.ID, now+journalRecovery); remoteCode(err) != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatalf("ownership past recovery = %v", err)
	}
}

// Native tests/admission/journal.rs persisted_calls_approvals_and_rollback_do_not_reset_budgets.
func TestPersistedCallsApprovalsAndRollbackDoNotResetBudgets(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store, err := remotestore.OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	client, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	now := uint64(time.Now().UnixMilli())
	for range 120 {
		if err := store.ChargeCall(ctx, client, now); err != nil {
			t.Fatal(err)
		}
	}
	for range 60 {
		if err := store.ChargeApproval(ctx, recipient, now); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()
	store, err = remotestore.OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, at := range []uint64{now, now - 60000} {
		if code := remoteCode(store.ChargeCall(ctx, client, at)); code != "REMOTE_RATE_LIMITED" {
			t.Fatalf("call at %d = %q", at, code)
		}
	}
	if code := remoteCode(store.ChargeApproval(ctx, recipient, now)); code != "REMOTE_RATE_LIMITED" {
		t.Fatalf("approval = %q", code)
	}
	if err := store.ChargeCall(ctx, client, now+60000); err != nil {
		t.Fatal(err)
	}
	if err := store.ChargeApproval(ctx, recipient, now+60000); err != nil {
		t.Fatal(err)
	}
}

// Native tests/admission/journal.rs held_adoption_refuses_at_outstanding_capacity.
func TestHeldAdoptionRefusesAtOutstandingCapacity(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{mode: "hold"})
	session := door.open()
	for sequence := 1; sequence <= remotestore.HeldBudget; sequence++ {
		if _, owned := door.adopted(session, sequence, "dispatch.create", []byte("frozen private intent")); owned.Phase != "held" {
			t.Fatalf("send %d phase = %q", sequence, owned.Phase)
		}
	}
	excess := door.wire(session, "17", "dispatch.create", []byte("{}"))
	if _, err := door.adoptWire(excess, []byte("frozen private intent")); remoteCode(err) != "REMOTE_RATE_LIMITED" {
		t.Fatalf("send over hold capacity = %v", err)
	}
}

// Native tests/admission/journal.rs authenticated_rate_refusal_is_signed_and_does_not_deadlock.
func TestAuthenticatedRateRefusalIsSignedAndDoesNotDeadlock(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	transport := NewMessageService(door.sessions, 1024, nil)
	for sequence := 1; sequence <= 120; sequence++ {
		wire := door.wire(session, strconv.Itoa(sequence), "capabilities", []byte("{}"))
		response, err := transport.Append(t.Context(), nil, encode(t, wire))
		if err != nil {
			t.Fatal(err)
		}
		want := "REMOTE_CLOSED"
		if sequence == 120 {
			want = "REMOTE_RATE_LIMITED"
		}
		if code := door.verifyReply(door.reply(response), wire)["error"].(map[string]any)["code"]; code != want {
			t.Fatalf("message %d = %v; want %s", sequence, code, want)
		}
	}
}

// Native tests/admission/journal.rs another_store_can_revoke_after_signed_admission_before_adoption.
func TestRevocationAfterSignedAdmissionRefusesAdoption(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	permit := door.admitted(door.wire(session, "1", "dispatch.create", []byte("{}")))
	door.oracle("UPDATE grants SET disabled=1, revision=revision+1 WHERE client_id=?1", door.grant.ClientID)
	if _, err := permit.Adopt(t.Context(), []byte("{}"), nil); remoteCode(err) != "REMOTE_CLOSED" {
		t.Fatalf("adoption after revocation = %v", err)
	}
}

// Native tests/admission/journal.rs concurrent_sessions_share_one_device_journal_and_idempotent_ack.
func TestConcurrentSessionsShareOneDeviceJournalAndIdempotentAck(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	first, second := door.open(), door.open()
	door.adopted(first, 1, "dispatch.create", []byte("{}"))
	page := door.subscribe(second, 1, nil, 50)
	if len(entries(page)) != 1 {
		t.Fatalf("second session page = %v", page)
	}
	cursor := page["nextCursor"]
	for _, session := range []string{first, second} {
		if acked := door.control(session, 2, "ack", map[string]any{"cursor": cursor}); acked["cursor"] != cursor {
			t.Fatalf("ack = %v", acked)
		}
	}
	one, two := door.subscribe(first, 3, cursor, 50), door.subscribe(second, 3, cursor, 50)
	if len(entries(one)) != 0 || len(entries(two)) != 0 || one["nextCursor"] != two["nextCursor"] {
		t.Fatalf("pages after ack = %v / %v", one, two)
	}
}
