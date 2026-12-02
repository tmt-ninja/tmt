package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A forgotten outcome never admits as Running, and the session read is the
// fence: a second admission of the same expected state changes nothing.
func TestAdmitPlainLaunchRefusesZeroOutcomeAndStaleSession(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	owner := core.ProcessIncarnation{PID: 600, StartIdentity: "owner"}
	child := core.ProcessIncarnation{PID: 601, StartIdentity: "child"}
	program := "sh"
	admission := ports.PlainAdmission{Expected: binding, Owner: owner, Runtime: child, PlainProgram: &program,
		ObservedAtMs: 3000}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		admitted, err := tx.Bindings().AdmitPlainLaunch(admission)
		if err != nil || admitted != nil {
			t.Fatalf("zero outcome admitted %+v, %v", admitted, err)
		}
		found, err := tx.Bindings().FindByIdentity(bindingOwnerID)
		if err != nil || !matchBinding(found, &binding, false) {
			t.Fatalf("zero outcome changed the binding: %+v, %v", found, err)
		}
		admission.Outcome = ports.PlainRunning
		admitted, err = tx.Bindings().AdmitPlainLaunch(admission)
		if err != nil || admitted == nil || admitted.Session.RuntimeState != "running" ||
			admitted.Session.PlainProgram == nil || *admitted.Session.PlainProgram != "sh" ||
			*admitted.Session.Runtime != child || *admitted.Session.LaunchOwner != owner {
			t.Fatalf("running admission = %+v, %v", admitted, err)
		}
		again, err := tx.Bindings().AdmitPlainLaunch(admission)
		if err != nil || again != nil {
			t.Fatalf("stale admission = %+v, %v", again, err)
		}
		return nil
	})
}

// Native record_launched_exit and record_stopped_launch: an exited child is
// ended with its plain_program and start refusal kept; a stopped one is
// Unknown after Started; another owner cannot record the same child.
func TestAdmitPlainLaunchRecordsExitedAndStoppedLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	for outcome, want := range map[ports.PlainOutcome][2]string{
		ports.PlainExited: {"ended", "ended"}, ports.PlainStopped: {"unknown", "started"},
	} {
		store := bindingFixture(t)
		binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
		if _, err := store.db.ExecContext(t.Context(), `UPDATE bindings SET runtime_start_refusal='{}' WHERE id=?`, binding.ID); err != nil {
			t.Fatal(err)
		}
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			current, err := tx.Bindings().FindByIdentity(bindingOwnerID)
			if err != nil || current == nil {
				t.Fatalf("fixture = %+v, %v", current, err)
			}
			program := "true"
			admission := ports.PlainAdmission{Expected: *current, Owner: core.ProcessIncarnation{PID: 600, StartIdentity: "owner"},
				Runtime: core.ProcessIncarnation{PID: 601, StartIdentity: "child"}, PlainProgram: &program,
				Outcome: outcome, ObservedAtMs: 3000}
			admitted, err := tx.Bindings().AdmitPlainLaunch(admission)
			if err != nil || admitted == nil || admitted.Session.RuntimeState != want[0] ||
				admitted.Session.LastTransition == nil || *admitted.Session.LastTransition != want[1] ||
				admitted.Session.PlainProgram == nil || *admitted.Session.PlainProgram != "true" ||
				admitted.Session.StartRefusal == nil || admitted.Session.ProviderSessionID != nil {
				t.Fatalf("outcome %d admitted %+v, %v", outcome, admitted, err)
			}
			// Another launch owner never takes over the same child.
			admission.Expected, admission.Owner = *admitted, core.ProcessIncarnation{PID: 700, StartIdentity: "other"}
			again, err := tx.Bindings().AdmitPlainLaunch(admission)
			if err != nil || again != nil {
				t.Fatalf("outcome %d foreign readmission = %+v, %v", outcome, again, err)
			}
			return nil
		})
	}
}
