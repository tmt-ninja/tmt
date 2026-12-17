package remotestore

import (
	"context"
	"encoding/json/jsontext"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Native src/operations.rs expiry_boundary_refuses_at_the_effect_transaction_after_valid_adoption.
func TestExpiryBoundaryRefusesAtTheEffectTransactionAfterValidAdoption(t *testing.T) {
	ctx := t.Context()
	store, err := OpenServing(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	machine, err := store.Machine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recipient, id := remoteprotocol.NewID(), remoteprotocol.NewID()
	expires := uint64(1000)
	grant := remoteprotocol.Grant{ClientID: remoteprotocol.NewID(), PublicKey: [32]byte{1}, Kind: "cli", Origin: "cli",
		Name: "Expiry control", Agents: `["` + recipient + `"]`, Scopes: []string{"agents.read", "check.read", "results.read", "status.read", "talk"},
		Mode: "direct", IssuedAtMs: 999, Revision: 1}
	if _, err := store.CommitGrant(ctx, grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	// Pairing refuses a past expiry; the row is placed directly, as native's insert_grant does.
	if _, err := store.db.ExecContext(ctx, "UPDATE grants SET expires_at_ms=?2,issued_at_ms=999 WHERE client_id=?1", grant.ClientID, int64(expires)); err != nil {
		t.Fatal(err)
	}
	grant.ExpiresAtMs = &expires
	frozen := []byte(`{"version":1,"operation":"dispatch.create","originator":"anonymous","input":{"operationId":"` + id +
		`","recipientIds":["` + recipient + `"],"message":"frozen","kind":"request"}}`)
	// Store-only: device admission has its own real-signature rows.
	body := []byte(`{"version":1,"profile":"local-v1","kind":"request","id":"` + id + `","correlationId":null,"machineId":"` + machine.ID +
		`","windowId":"` + remoteprotocol.NewID() + `","clientId":"` + grant.ClientID + `","sessionId":"` + remoteprotocol.NewID() +
		`","sequence":"1","timestampMs":999,"origin":"cli","operation":"dispatch.create","payload":"` + remoteprotocol.EncodeBase64URL(frozen) +
		`","signature":"` + remoteprotocol.EncodeBase64URL(make([]byte, 64)) + `"}`)
	message, ok := remoteprotocol.DecodeSignedMessage(body, 65536)
	if !ok {
		t.Fatal("fixture message did not decode")
	}
	if _, err := store.Adopt(ctx, grant, message, frozen, []string{recipient}, []byte("{}"), 999); err != nil {
		t.Fatal(err)
	}
	intent := func(remoteprotocol.Grant, string, []byte) ([]string, error) { return []string{recipient}, nil }
	effects := 0
	at := func(now uint64) func() (uint64, error) { return func() (uint64, error) { return now, nil } }
	if _, err := Effect(ctx, store, grant, id, at(999), intent, func([]byte) int { effects++; return 0 }); err != nil || effects != 1 {
		t.Fatalf("valid authority must pass the identical fence: %v, %d", err, effects)
	}
	if _, err := Effect(ctx, store, grant, id, at(1000), intent, func([]byte) int { effects++; return 0 }); remoteCode(err) != "REMOTE_CLOSED" || effects != 1 {
		t.Fatalf("expiry must prevent invoking the effect: %v, %d", err, effects)
	}
}

// Native src/journal/tests.rs a_finished_record_keeps_its_recovery_horizon_from_its_last_state_change.
func TestAFinishedRecordKeepsItsRecoveryHorizonFromItsLastStateChange(t *testing.T) {
	f := newJournalFixture(t)
	first, err := f.adopt(f.message(), f.now)
	if err != nil {
		t.Fatal(err)
	}
	// Settled 29 days after adoption: that is its last state change.
	accepted := jsontext.Value(`{"state":"accepted","operationId":"` + first.ID + `","requestId":"req_11111111-1111-4111-8111-111111111111"}`)
	if err := f.store.Settle(t.Context(), f.grant, first.ID, accepted, []byte("{}"), f.now+29*day); err != nil {
		t.Fatal(err)
	}
	// An unrelated adoption just past 30 days after the first must not drop it.
	at := f.now + recoveryHorizon + 1
	if _, err := f.adopt(f.message(), at); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.OwnedRecord(t.Context(), f.grant, first.ID, at); err != nil {
		t.Fatalf("dropped before its horizon: %v", err)
	}
	// Past 30 days after the settlement it is finished work beyond the horizon.
	at = f.now + 29*day + recoveryHorizon + 1
	if _, err := f.adopt(f.message(), at); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.OwnedRecord(t.Context(), f.grant, first.ID, at); remoteCode(err) != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatalf("kept past its horizon: %v", err)
	}
}

func TestServingDispatchRequiresInheritedLease(t *testing.T) {
	if os.Getenv("TMT_TEST_DOOR_OP") != "" {
		root := os.Getenv(home.EnvHome)
		got := ServingDispatch(t.Context(), root, os.Getenv("TMT_TEST_DOOR_OP"))
		if string(got) != os.Getenv("TMT_TEST_DOOR_WANT") {
			t.Fatal("unexpected frozen dispatch")
		}
		return
	}
	f := newJournalFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	op, err := f.adopt(f.message(), f.now)
	if err != nil || len(op.Frozen) == 0 {
		t.Fatalf("adoption failed: %v", err)
	}
	separate, err := os.Open(filepath.Join(f.root, "remote", serveLeaseLeaf))
	if err != nil {
		t.Fatal(err)
	}
	defer separate.Close()
	check := func(file *os.File, want []byte) {
		t.Helper()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServingDispatchRequiresInheritedLease$")
		cmd.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), "HOME="+t.TempDir(), home.EnvHome+"="+f.root, "TMT_TEST_DOOR_OP="+op.ID, "TMT_TEST_DOOR_WANT="+string(want))
		if file != nil {
			cmd.ExtraFiles = []*os.File{file}
		}
		if out, err := clitest.CombinedOutput(cmd); err != nil {
			t.Fatalf("door child: %v, %s", err, out)
		}
	}
	check(nil, nil)
	check(separate, nil)
	intent := func(remoteprotocol.Grant, string, []byte) ([]string, error) { return nil, nil }
	_, err = Effect(ctx, f.store, f.grant, op.ID, func() (uint64, error) { return f.now, nil }, intent, func(frozen []byte) bool {
		check(f.store.lease, frozen)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE operations SET phase='accepted' WHERE id=?1", op.ID)
	check(f.store.lease, nil)
}
