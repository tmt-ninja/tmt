package storage

import (
	"database/sql"
	"fmt"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// The columns AdmitLaunch's already-exited branch writes, which a resume exit
// before admission must write identically (native record_launched_exit and
// the LaunchEnded learning settle). observed_provider_session_id differs on
// purpose: native admitted_key carries the resumed session.
const exitedBindingColumns = `runtime_state, last_transition, runtime_pid, runtime_start_identity,
	launch_owner_pid, launch_owner_start_identity, runtime_start_refusal, plain_program`
const exitedLaunchColumns = `status, provider_pid, provider_start, provider_session, provider_transition,
	runtime_mode, observed_at_ms, driver_state, driver_state_version, step, reason, detail`

func exitedRows(t *testing.T, store *Storage, bindingID string, owner core.ProcessIncarnation) []string {
	t.Helper()
	var out []string
	for _, query := range []struct {
		sql  string
		args []any
	}{
		{"SELECT " + exitedBindingColumns + " FROM bindings WHERE id=?", []any{bindingID}},
		{"SELECT " + exitedLaunchColumns + " FROM launch_observations WHERE binding_id=? AND owner_pid=? AND owner_start=?",
			[]any{bindingID, owner.PID, owner.StartIdentity}},
	} {
		rows, err := store.db.QueryContext(t.Context(), query.sql, query.args...)
		if err != nil {
			t.Fatal(err)
		}
		columns, _ := rows.Columns()
		values := make([]sql.NullString, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if !rows.Next() {
			t.Fatalf("no row for %s", query.sql)
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		for i, column := range columns {
			out = append(out, fmt.Sprintf("%s=%v", column, values[i]))
		}
	}
	return out
}

// GO1-17b: native admission.rs:173 records a resumed provider that exited
// before admission (lifecycle.client_exit -> record_launched_exit), settles
// staged learning as LaunchEnded, and records only an explicit channel
// (admission.rs:295); resume.rs settle_resume then marks the session stale
// under the unchanged rule. Every harness takes the same path, Pi included.
func TestResumeExitBeforeAdmissionRecordsLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	owner := core.ProcessIncarnation{PID: 601, StartIdentity: "resume-owner"}
	runtime := core.ProcessIncarnation{PID: 602, StartIdentity: "exited-child"}

	// Reference: a fresh Claude launch recorded as already exited.
	reference := bindingFixture(t)
	fresh := publishBindingFixture(t, reference, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	plain := false
	freshIntent := ports.LaunchIntent{Expected: fresh, Driver: core.DriverClaude, CreatedAtMs: 2500, ExpiresAtMs: 3000, Owner: owner}
	writeBindingTest(t, reference, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CreateLaunchIntent(freshIntent)
		requireBindingChange(t, ok, err, true)
		got, err := tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: freshIntent, Runtime: runtime,
			ObservedAtMs: 2700, Channel: &plain, Observed: ports.LaunchExited})
		if err != nil || got == nil {
			t.Fatalf("reference exit = %+v, %v", got, err)
		}
		return nil
	})
	want := exitedRows(t, reference, string(fresh.ID), owner)

	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex, piDriver} {
		mode := map[core.DriverName]string{core.DriverClaude: "default", core.DriverCodex: "embedded", piDriver: "default"}[driver]
		for _, tc := range []struct {
			name           string
			planned, flag  *bool
			channelAfter   string
			status         uint32
			stale, refused bool
		}{
			{name: "flagless keeps the saved channel", channelAfter: "1", status: 31, stale: true},
			{name: "explicit no-channel is recorded", planned: new(false), flag: new(false), channelAfter: "0"},
			{name: "a flag other than the plan is refused", planned: new(false), flag: new(true), refused: true},
		} {
			t.Run(string(driver)+"/"+tc.name, func(t *testing.T) {
				store := bindingFixture(t)
				binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
				seedResumeFixture(t, store)
				editResumeFixture(t, store, `UPDATE identity_session_preferences SET preferred_harness=?1,
					remembered_harness=?1, runtime_mode=?2, channel=1 WHERE identity_id=?3`, driver, mode, bindingOwnerID)
				current := resumeFixtureSnapshot(t, store, bindingOwnerID)
				intent := ports.LaunchIntent{Expected: binding, Driver: driver, Owner: owner, CreatedAtMs: 2500, ExpiresAtMs: 3000,
					Resume: &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: driver,
						ProviderSession: current.Selected.ProviderSession, Fence: current.Fence,
						ResumePlan: core.ResumePlan{Channel: tc.planned}}}
				var successor *ports.LaunchIntent
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					var err error
					successor, err = tx.Bindings().BeginResumeLaunch(intent)
					return err
				})
				if successor == nil {
					t.Fatal("resume intent was not created")
				}
				exit := ports.ResumeLaunchExit{Intent: *successor, Runtime: runtime, ExitStatus: tc.status,
					HooksInstalled: true, ObservedAtMs: 2700, BeforeAdmission: true, Channel: tc.flag}
				if tc.refused {
					settleResumeFixture(t, store, exit, false, true)
					return
				}
				settleResumeFixture(t, store, exit, tc.stale, false)
				after := resumeFixtureSnapshot(t, store, bindingOwnerID)
				if !recordedResumeExit(after.PriorBinding, binding, exit) {
					t.Fatalf("binding after exit = %+v", after.PriorBinding)
				}
				if got := exitedRows(t, store, string(binding.ID), owner); !reflect.DeepEqual(got, want) {
					t.Fatalf("exit columns differ from AdmitLaunch's exited row\ngot:  %v\nwant: %v", got, want)
				}
				var channel sql.NullString
				if err := store.db.QueryRowContext(t.Context(), "SELECT channel FROM identity_session_preferences WHERE identity_id=?",
					bindingOwnerID).Scan(&channel); err != nil || channel.String != tc.channelAfter {
					t.Fatalf("channel = %v, %v; want %s", channel, err, tc.channelAfter)
				}
				if (after.Selected.StaleAtMs != nil) != tc.stale || after.Selected.PendingAtMs != nil {
					t.Fatalf("remembered after exit = %+v", after.Selected)
				}
				// The recorded exit is settled; the same exit never settles twice.
				settleResumeFixture(t, store, exit, false, true)
			})
		}
	}
}
