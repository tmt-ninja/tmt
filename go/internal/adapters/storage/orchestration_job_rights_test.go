package storage

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func requireJobWrite(t *testing.T, store *Storage, actor *core.JobActor, id string, d *core.OrchJobDefinition, code, words string) {
	t.Helper()
	write := core.OrchJobWrite{Actor: actor, Expected: readJobWriteFixture(t, store, core.OrchJobWriteQuery{JobID: &id}), Definition: d}
	before := roomFixtureCursor(t, store)
	checked := store.CheckJobWrite(t.Context(), write)
	if code == "" {
		if checked != nil {
			t.Fatalf("check refused %v: %v", actor, checked)
		}
		if _, err := store.ApplyJobWrite(t.Context(), write); err != nil {
			t.Fatalf("apply refused %v: %v", actor, err)
		}
		return
	}
	_, applied := store.ApplyJobWrite(t.Context(), write)
	for _, err := range []error{checked, applied} {
		requireRequestFailure(t, err, code, 1)
		if !strings.Contains(err.Error(), words) {
			t.Fatalf("refusal %q lacks %q", err, words)
		}
	}
	if roomFixtureCursor(t, store) != before {
		t.Fatal("a refused job write changed storage")
	}
}

// Alice (bindingOwnerID) owns the job, Bob (bindingOtherID) leads or peers.
func TestJobWriteAdmitsUserLeadAndOwner(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	owner := &core.JobActor{ID: bindingOwnerID, Name: "Alice"}
	peer := &core.JobActor{ID: bindingOtherID, Name: "Bob"}
	user := &core.JobActor{ID: "99999999-9999-4999-8999-999999999999", Name: "Ben", RecordedUser: true}

	alone := jobDefinitionFixture("No squad")
	job := jobRunFixture(t, store, alone)
	alone.Message = "edited"
	requireJobWrite(t, store, peer, job.ID, &alone, "ORCH_JOB_NOT_PERMITTED", "its owner Alice")
	requireJobWrite(t, store, nil, job.ID, &alone, "ORCH_SENDER_UNKNOWN", "cannot tell which agent")
	requireJobWrite(t, store, owner, job.ID, &alone, "", "")
	moved := alone
	moved.OwnerID = new(bindingOtherID)
	requireJobWrite(t, store, owner, job.ID, &moved, "ORCH_JOB_NOT_PERMITTED", "only the user can give this job another owner")
	requireJobWrite(t, store, peer, job.ID, &moved, "ORCH_JOB_NOT_PERMITTED", "only the user can give this job another owner")
	requireJobWrite(t, store, nil, job.ID, &moved, "ORCH_SENDER_UNKNOWN", "cannot tell which agent")
	requireJobWrite(t, store, user, job.ID, &moved, "", "")

	room := putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: "squad-product", MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	squad := jobDefinitionFixture("In a squad")
	squad.RoomID = &room.ID
	job = jobRunFixture(t, store, squad)
	squad.Message = "edited"
	requireJobWrite(t, store, peer, job.ID, &squad, "ORCH_JOB_NOT_PERMITTED", "only its own jobs in product")
	requireJobWrite(t, store, owner, job.ID, &squad, "", "")
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		value := "true"
		_, err := tx.Identities().ApplyMetadata(bindingOtherID, []core.MetadataChange{{
			Key: "squad.product.lead.marker", Expect: core.MetadataExpectation{Mode: core.MetadataAbsent}, Value: &value,
		}})
		return err
	})
	squad.Message = "by the lead"
	requireJobWrite(t, store, peer, job.ID, &squad, "", "")
	handed := squad
	handed.OwnerID = new(bindingOtherID)
	requireJobWrite(t, store, owner, job.ID, &handed, "ORCH_JOB_NOT_PERMITTED", "only the lead Bob or the user can do this in product")
	putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: room.Name, ExpectedRevision: room.Revision,
		MemberIDs: []core.IdentityID{bindingOtherID}})
	if leads, err := store.MemberLeads(t.Context(), bindingOtherID); err != nil || len(leads) != 1 || leads[bindingOtherID] != "Bob" {
		t.Fatalf("leads = %v, %v", leads, err)
	}
	if leads, err := store.MemberLeads(t.Context(), bindingOwnerID); err != nil || len(leads) != 0 {
		t.Fatalf("leads of an agent without a squad = %v, %v", leads, err)
	}
	squad.Message = "after leaving"
	requireJobWrite(t, store, owner, job.ID, &squad, "ORCH_JOB_NOT_PERMITTED", "the lead Bob")

	// Sending now is the user's or the lead's in a squad, not the owner's.
	for _, tc := range []struct {
		actor *core.JobActor
		ok    bool
	}{{user, true}, {peer, true}, {owner, false}, {nil, false}} {
		if err := store.CheckJobSend(t.Context(), job.ID, tc.actor); (err == nil) != tc.ok {
			t.Fatalf("send by %+v = %v", tc.actor, err)
		}
	}

	// Anyone may hold the job of an owner who left, and only that.
	held := core.OrchJobHold{JobID: job.ID, PausedBy: "departure", AtMs: 1,
		Revision: readJobWriteFixture(t, store, core.OrchJobWriteQuery{JobID: &job.ID}).Job.Revision}
	cleared := held
	cleared.ClearOwner = true
	_, err := store.HoldJob(t.Context(), cleared)
	requireRequestFailure(t, err, "ORCH_JOB_OWNER_PRESENT", 1)
	result, err := store.HoldJob(t.Context(), held)
	if err != nil || result.Job.Pause == nil || result.Job.OwnerID == nil || *result.Job.OwnerID != bindingOwnerID {
		t.Fatalf("hold = %+v, %v", result, err)
	}
	putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: room.Name, ExpectedRevision: room.Revision + 1,
		MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	held.Revision = result.Job.Revision
	_, err = store.HoldJob(t.Context(), held)
	requireRequestFailure(t, err, "ORCH_JOB_OWNER_PRESENT", 1)

	// A new owner must be in the job's squad, whoever asks.
	putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: room.Name, ExpectedRevision: room.Revision + 2,
		MemberIDs: []core.IdentityID{bindingOtherID}})
	inside := squad
	inside.OwnerID = new(bindingOtherID)
	requireJobWrite(t, store, peer, job.ID, &inside, "", "")
	outside := inside
	outside.OwnerID = new(bindingOwnerID)
	requireJobWrite(t, store, user, job.ID, &outside, "ORCH_JOB_OWNER_OUTSIDE", "Alice is not in it")
}

func TestJobHoldClearsOnlyARetiredOwner(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	job := jobRunFixture(t, store, jobDefinitionFixture("Retiring owner"))
	held := core.OrchJobHold{JobID: job.ID, Revision: job.Revision, ClearOwner: true, PausedBy: "no owner", AtMs: 1}
	_, err := store.HoldJob(t.Context(), held)
	requireRequestFailure(t, err, "ORCH_JOB_OWNER_PRESENT", 1)
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=2000 WHERE id='"+string(bindingOwnerID)+"'")
	result, err := store.HoldJob(t.Context(), held)
	if err != nil || result.Job.OwnerID != nil || result.Job.Pause == nil || result.Job.Pause.By != "no owner" {
		t.Fatalf("hold = %+v, %v", result, err)
	}
}
