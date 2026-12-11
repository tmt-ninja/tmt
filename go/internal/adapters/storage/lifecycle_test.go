package storage

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestLifecycleCaptureEmitsOnlyCommittedTypedEvidence(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := testRoot(t)
	seedCurrentStorage(t, root)
	id := core.IdentityID("11111111-1111-4111-8111-111111111111")
	room := core.RoomID("22222222-2222-4222-8222-222222222222")
	var store *Storage
	var calls int
	var got []core.LifecycleObservation
	capture := ports.WithLifecycleCapture(ctx, func(events []core.LifecycleObservation) {
		calls++
		got = append(got, events...)
		readCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if err := store.Read(readCtx, func(tx ports.StoreTx) error {
			identity, retired, err := tx.Identities().FindHistoricalIdentity(id)
			if err != nil {
				return err
			}
			if identity == nil || !retired {
				return errors.New("sink cannot read the committed retirement")
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	var err error
	store, err = Open(capture, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	rollback := errors.New("fixture rollback")
	if err := store.transact(ctx, false, func(r records) error {
		_, err := r.exec(`INSERT INTO identities
			(id, name, canonical_name, created_at, updated_at, lifetime)
			VALUES ('33333333-3333-4333-8333-333333333333', 'Gone', 'gone', 't', 't', 'saved')`)
		return errors.Join(rollback, err)
	}); !errors.Is(err, rollback) || calls != 0 {
		t.Fatalf("rollback: error %v, sink calls %d", err, calls)
	}

	// Same durable transitions and no-op updates as native
	// capture_records_only_committed_typed_evidence.
	if err := store.transact(ctx, false, func(r records) error {
		for _, statement := range []struct {
			query string
			id    any
		}{
			{`INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime)
			 VALUES (?, 'Secret Name', 'secret name', 't', 't', 'saved')`, id},
			{"UPDATE identities SET name='Secret Other', canonical_name='secret other' WHERE id=?", id},
			{"UPDATE identities SET name='Secret Other' WHERE id=?", id},
			{"UPDATE identities SET retired_at_ms=5 WHERE id=?", id},
			{"UPDATE identities SET retired_at_ms=6 WHERE id=?", id},
			{"INSERT INTO office_meeting_rooms (room_id, name, revision) VALUES (?, 'Private room', 1)", room},
			{"UPDATE office_meeting_rooms SET name='Renamed', revision=2 WHERE room_id=?", room},
			{"UPDATE office_meeting_rooms SET retired=1, revision=3 WHERE room_id=?", room},
		} {
			if _, err := r.exec(statement.query, statement.id); err != nil {
				return err
			}
		}
		if calls != 0 {
			t.Error("sink called before commit")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	saved := core.LifetimeSaved
	first, second, third := uint64(1), uint64(2), uint64(3)
	want := []core.LifecycleObservation{
		{Kind: "identity.created", IdentityID: &id, Lifetime: &saved},
		{Kind: "identity.renamed", IdentityID: &id, Lifetime: &saved},
		{Kind: "identity.retired", IdentityID: &id, Lifetime: &saved, Retired: true},
		{Kind: "room.created", RoomID: &room, Revision: &first},
		{Kind: "room.updated", RoomID: &room, Revision: &second},
		{Kind: "room.retired", RoomID: &room, Revision: &third, Retired: true},
	}
	if calls != 1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("sink calls = %d, events = %+v, want %+v", calls, got, want)
	}
	if err := store.Write(ctx, func(ports.StoreTx) error { return nil }); err != nil || calls != 1 {
		t.Fatalf("drained events replayed: error %v, sink calls %d", err, calls)
	}

	// The delivery path can suppress inherited collection for nested opens.
	suppressed, err := Open(ports.WithLifecycleCapture(capture, nil), root)
	if err != nil {
		t.Fatal(err)
	}
	defer suppressed.Close()
	if err := suppressed.Write(capture, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(trialIdentity("44444444-4444-4444-8444-444444444444"), 1000)
	}); err != nil || calls != 1 {
		t.Fatalf("nested suppressed write: error %v, sink calls %d", err, calls)
	}
}

func TestLifecycleCaptureTrialBackupGatesCommit(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := trialFixture(t, false)
	backup := trialBackupPath(root.Database)
	if err := os.WriteFile(backup, []byte("invalid backup"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	store, err := Open(ports.WithLifecycleCapture(ctx, func([]core.LifecycleObservation) { calls++ }), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	id := "11111111-1111-4111-8111-111111111111"
	write := func(tx ports.StoreTx) error { return tx.Identities().Insert(trialIdentity(id), 1000) }
	if err := store.Write(ctx, write); err == nil || calls != 0 {
		t.Fatalf("failed trial backup: error %v, sink calls %d", err, calls)
	}
	if err := os.Remove(backup); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, write); err != nil || calls != 1 {
		t.Fatalf("trial write: error %v, sink calls %d", err, calls)
	}
	assertTrialBackupIdentities(t, root.Database, "")
}
