package storage

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// TestClaudeActivityObservationOutcome holds, for each way the observation
// can end, whether native names the bound server for it ("observed") and
// whether it fails. Native observe_bound_main_event_with for an activity
// event (tmt-cli provider_hook_command.rs): a caller that is not the
// current session ends as Ok(Observation::default()), no server
// (:2543-2562, :2630-2646); a verified event returns the binding's server
// whether Activity::observe admitted a transition or none (:2781-2784,
// tmt-core activity.rs :75-108), an unreadable stored document reading as
// no activity (driver_state.rs after_activity :566); and an admitted
// transition whose write is not committed is Err (:2936-2960). It reads as
// go-1's TestAgyToolActivityObservationOutcome does for the Agy route.
func TestClaudeActivityObservationOutcome(t *testing.T) {
	const working = `'{"activity":{"session":"old-session","pid":120,"start":"old-start","turn":null,"state":"working","sinceMs":9000,"lastActivityMs":9100}}'`
	const waiting = `'{"activity":{"session":"old-session","pid":120,"start":"old-start","turn":null,"state":"waiting","sinceMs":9000,"lastActivityMs":9100}}'`
	for _, tc := range []struct {
		name string
		// seed is the stored driver_state expression; edit runs after the
		// expected binding is read; change alters the event.
		seed, edit string
		kind       ports.ClaudeActivityKind
		change     func(*ports.ClaudeActivityObservation)
		period     uint64
		observed   bool
		wantError  string
		state      string
	}{
		{name: "an event without a valid time", seed: working, kind: ports.ClaudeApprovalPrompt,
			change: func(event *ports.ClaudeActivityObservation) { event.ObservedAtMs = 0 }, state: "working"},
		{name: "another binding than the expected one", seed: working, kind: ports.ClaudeApprovalPrompt,
			change: func(event *ports.ClaudeActivityObservation) { event.Expected.PaneID = "%9" }, state: "working"},
		{name: "another runtime than the stored one", seed: working, kind: ports.ClaudeApprovalPrompt,
			change: func(event *ports.ClaudeActivityObservation) { event.Runtime.PID = 999 }, state: "working"},
		{name: "no remembered session row", seed: working, kind: ports.ClaudeApprovalPrompt,
			edit: "UPDATE identity_session_preferences SET provider_session_id='other-session'", state: "working"},
		{name: "approval without a stored activity", seed: "NULL", kind: ports.ClaudeApprovalPrompt, observed: true, state: "none"},
		{name: "approval over an unreadable document", seed: `'{"activity":7}'`, kind: ports.ClaudeApprovalPrompt, observed: true, state: "none"},
		{name: "tool finish while working", seed: working, kind: ports.ClaudeToolFinished, observed: true, state: "working"},
		{name: "approval while already waiting", seed: waiting, kind: ports.ClaudeApprovalPrompt, period: 9000, observed: true, state: "waiting"},
		{name: "approval committed", seed: working, kind: ports.ClaudeApprovalPrompt, period: 9500, observed: true, state: "waiting"},
		{name: "tool finish committed", seed: waiting, kind: ports.ClaudeToolFinished, observed: true, state: "working"},
		{name: "write declined", seed: working, kind: ports.ClaudeApprovalPrompt, state: "working",
			edit: `CREATE TRIGGER decline_claude_activity BEFORE UPDATE ON identity_session_preferences
				BEGIN SELECT RAISE(IGNORE); END`,
			wantError: "Claude preferences changed during activity"},
		{name: "read failed", seed: working, kind: ports.ClaudeApprovalPrompt,
			edit: "ALTER TABLE identity_session_preferences RENAME TO fixture_preferences", wantError: "identity_session_preferences"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running',last_transition='started',
				runtime_pid=120,runtime_start_identity='old-start',observed_provider_session_id='old-session',
				launch_owner_pid=119,launch_owner_start_identity='owner-start' WHERE id=?`, binding.ID); err != nil {
				t.Fatal(err)
			}
			version := "3"
			if tc.seed == "NULL" {
				version = "NULL"
			}
			if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
				runtime_mode,provider_session_id,driver_state,driver_state_version) VALUES (?,'claude','claude','default','old-session',`+
				tc.seed+`,`+version+`)`, bindingOwnerID); err != nil {
				t.Fatal(err)
			}
			current := currentDigestBinding(t, store)
			event := ports.ClaudeActivityObservation{Expected: current, Owner: *current.Session.LaunchOwner, Runtime: *current.Session.Runtime,
				ProviderSession: "old-session", Kind: tc.kind, ObservedAtMs: 9500}
			if tc.change != nil {
				tc.change(&event)
			}
			if tc.edit != "" {
				if _, err := store.db.ExecContext(ctx, tc.edit); err != nil {
					t.Fatal(err)
				}
			}
			err := store.Write(ctx, func(tx ports.StoreTx) error {
				period, observed, err := tx.Bindings().ObserveClaudeActivity(event)
				if tc.period == 0 && period != nil || tc.period != 0 && (period == nil || *period != tc.period) || observed != tc.observed {
					t.Errorf("waiting period = %v, observed = %t, want period %d and observed %t", period, observed, tc.period, tc.observed)
				}
				return err
			})
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("observation error = %v, want %q", err, tc.wantError)
			}
			if tc.state == "" {
				return
			}
			var state string
			if err := store.db.QueryRowContext(ctx, `SELECT COALESCE(json_extract(driver_state,'$.activity.state'),'none')
				FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if state != tc.state {
				t.Errorf("stored activity = %s, want %s", state, tc.state)
			}
		})
	}
}
