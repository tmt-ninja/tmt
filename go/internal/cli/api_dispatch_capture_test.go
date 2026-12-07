package cli

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

type failingRecipientStore struct{ ports.Store }

func (failingRecipientStore) Read(context.Context, func(ports.StoreTx) error) error {
	return errors.New("recipient read failed")
}

// Native deliver_released propagates send_request's StorageError from its
// recipient reads (delivery.rs:247-259, 339-341, 478-487) and
// dispatch/wake.rs:81 reports Claimed: nothing is typed, no capture starts,
// and the claim is not settled (no unsent settlement or cadence refund).
func TestCapturedDispatchWakeKeepsItsClaimOnARecipientReadError(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	t.Setenv(home.EnvHome, root.Dir)
	ctx := t.Context()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, recipient, _ := requestIdentitiesFixture()
	clock := wallClock{}
	now := uint64(clock.NowMs())
	if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(*recipient, now) }); err != nil {
		t.Fatal(err)
	}
	service := storage.NewRequestService(store, clock)
	const id = core.RequestID("req_00000000-0000-4000-8000-000000000001")
	if _, err := service.Enqueue(ctx, core.PrepareRequest{
		RequestID: id, AttemptID: core.AttemptID(id), Kind: core.RequestKindRequest,
		Originator: core.Originator{Kind: core.OriginatorUnknown},
		Route:      core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient.ID},
		Recipient:  &recipient.ID, Message: "captured", ExpiresAtMs: now + 30000, RetentionDays: 1,
		DeliveryPolicy: &core.RequestDeliveryPolicy{Kind: core.DigestKindFyi, Mode: core.RequestDeliveryRequest, Automatic: true},
	}); err != nil {
		t.Fatal(err)
	}
	app := application{store: failingRecipientStore{}}
	// The advisory and passthrough wakes keep native's Unavailable for the
	// same failed read (delivery.rs:174-185), so they settle.
	if state := app.deliverAPIWake(ctx, root, core.DispatchItem{RequestID: id, RecipientID: recipient.ID}, 0, false,
		func(context.Context) (string, bool) { t.Fatal("read after a failed recipient read"); return "", false }); state != core.WakeUnavailable {
		t.Fatalf("advisory wake after a failed recipient read = %s, want unavailable", state)
	}
	state := app.wakeAPICaptured(ctx, root, service, core.DispatchItem{RequestID: id, RecipientID: recipient.ID}, 0)
	if state != core.WakeClaimed {
		t.Fatalf("captured wake after a failed recipient read = %s, want claimed", state)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var wake string
	var captures int
	if err := db.QueryRowContext(ctx, `SELECT wake_state,(SELECT COUNT(*) FROM request_passthrough WHERE request_id=?1)
		FROM request_attempts WHERE request_id=?1`, id).Scan(&wake, &captures); err != nil {
		t.Fatal(err)
	}
	if wake != string(core.WakeClaimed) || captures != 0 {
		t.Fatalf("after a failed recipient read: wake %q, captures %d; want an unsettled claim and no capture", wake, captures)
	}
}

type failingCaptureReader struct{ liveRequestFake }

func (failingCaptureReader) ReplyCapturingDriver(context.Context, core.IdentityID) (core.DriverName, error) {
	return "", errors.New("capture read failed")
}

// Native talk preparation.rs reply_capture maps a storage error through
// state_error(Repository, false) and Failure::storage_access: before
// transport, nothing stored, the request named with its inspection.
func TestTalkReplyCaptureStorageErrorIsNativeStateError(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "go"))
	app := application{requests: failingCaptureReader{}}
	recipient := core.Identity{ID: "22222222-2222-4222-8222-222222222222", Name: "Member", CanonicalName: "member"}
	binding := core.Binding{PaneID: "%1"}
	const id = core.RequestID("req_00000000-0000-4000-8000-000000000009")
	captured, failure := app.talkReplyCapture(t.Context(), talkPlan{root: root, target: "Member"}, recipient, binding, id)
	// The storage branch is only correlated with the request; the target is
	// the unhooked refusal's (correlation.error), not this one's.
	if captured || failure == nil || failure.Code != "REQUEST_STATE_ERROR" || failure.Status != 1 ||
		failure.Message != "Request state failed before transport; no message was sent." ||
		failure.Request == nil || failure.Request.RequestID != string(id) || failure.Target != nil ||
		failure.Suggestion == "" {
		t.Fatalf("talk capture storage error = %+v", failure)
	}
}
