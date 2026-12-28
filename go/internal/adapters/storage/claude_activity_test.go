package storage

import (
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native tmt-core binding/session/activity.rs Activity::observe (:84-124,
// :344-369) for Claude's approval prompt and tool finish, and the form
// period of provider_hook_command.rs :2917-2934.
func TestClaudeActivityTransitionsAndTheWaitingPeriodItReturns(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running',last_transition='started',
		runtime_pid=120,runtime_start_identity='old-start',observed_provider_session_id='old-session',
		launch_owner_pid=119,launch_owner_start_identity='owner-start' WHERE id=?`, binding.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,driver_state,driver_state_version) VALUES (?,'claude','claude','default','old-session',NULL,NULL)`,
		bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	stored := func(state string, turn string, since, last uint64) {
		t.Helper()
		document := fmt.Sprintf(`{"activity":{"session":"old-session","pid":120,"start":"old-start","turn":%s,"state":%q,"sinceMs":%d,"lastActivityMs":%d}}`,
			turn, state, since, last)
		if _, err := store.db.ExecContext(ctx, "UPDATE identity_session_preferences SET driver_state=?,driver_state_version=3 WHERE identity_id=?",
			document, bindingOwnerID); err != nil {
			t.Fatal(err)
		}
	}
	activity := func() string {
		t.Helper()
		var text string
		if err := store.db.QueryRowContext(ctx, `SELECT COALESCE(json_extract(driver_state,'$.activity.state') || ' ' ||
			json_extract(driver_state,'$.activity.sinceMs') || ' ' || json_extract(driver_state,'$.activity.lastActivityMs'),'none')
			FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).Scan(&text); err != nil {
			t.Fatal(err)
		}
		return text
	}
	current := currentDigestBinding(t, store)
	event := func(kind ports.ClaudeActivityKind, now uint64) ports.ClaudeActivityObservation {
		return ports.ClaudeActivityObservation{Expected: current, Owner: *current.Session.LaunchOwner, Runtime: *current.Session.Runtime,
			ProviderSession: "old-session", Kind: kind, ObservedAtMs: now}
	}
	observe := func(what string, observation ports.ClaudeActivityObservation, period uint64, after string) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			since, _, err := tx.Bindings().ObserveClaudeActivity(observation)
			if err != nil || period == 0 && since != nil || period != 0 && (since == nil || *since != period) {
				t.Errorf("%s: period = %v, %v, want %d", what, since, err, period)
			}
			return nil
		})
		if got := activity(); got != after {
			t.Errorf("%s: activity = %q, want %q", what, got, after)
		}
	}

	// No activity yet: nothing is admitted and no period exists.
	observe("approval without activity", event(ports.ClaudeApprovalPrompt, 9500), 0, "none")
	stored("idle", "null", 9000, 9000)
	observe("approval while idle", event(ports.ClaudeApprovalPrompt, 9500), 0, "idle 9000 9000")
	observe("tool finish while idle", event(ports.ClaudeToolFinished, 9500), 0, "idle 9000 9000")

	// Working to Waiting sets both timestamps and is the form's period.
	stored("working", "null", 9000, 9100)
	observe("tool finish while working", event(ports.ClaudeToolFinished, 9500), 0, "working 9000 9100")
	observe("approval behind the clock", event(ports.ClaudeApprovalPrompt, 9099), 0, "working 9000 9100")
	observe("approval", event(ports.ClaudeApprovalPrompt, 9500), 9500, "waiting 9500 9500")
	// A second form in the same period: no write, the same period.
	observe("repeated approval", event(ports.ClaudeApprovalPrompt, 9600), 9500, "waiting 9500 9500")
	// The period is attribution by phase alone, also when the transition
	// would decline for the clock.
	observe("repeated approval behind the clock", event(ports.ClaudeApprovalPrompt, 9400), 9500, "waiting 9500 9500")
	observe("tool finish behind the clock", event(ports.ClaudeToolFinished, 9400), 0, "waiting 9500 9500")
	observe("earlier empty line", event(ports.ClaudeIdlePrompt, 9400), 0, "waiting 9500 9500")
	observe("same instant", event(ports.ClaudeIdlePrompt, 9500), 0, "waiting 9500 9500")
	observe("empty line", event(ports.ClaudeIdlePrompt, 9600), 0, "idle 9600 9600")
	stored("waiting", "null", 9500, 9500)
	// Waiting to Working; a tool finish never returns a period.
	observe("tool finish", event(ports.ClaudeToolFinished, 9700), 0, "working 9700 9700")
	observe("repeated tool finish", event(ports.ClaudeToolFinished, 9800), 0, "working 9700 9700")

	// A stored turn is never changed by an event that names none; a stored
	// Waiting period is still the form's.
	stored("working", `"live-turn"`, 9000, 9000)
	observe("approval against a stored turn", event(ports.ClaudeApprovalPrompt, 9900), 0, "working 9000 9000")
	stored("waiting", `"live-turn"`, 9000, 9000)
	observe("approval against a waiting stored turn", event(ports.ClaudeApprovalPrompt, 9900), 9000, "waiting 9000 9000")
	observe("tool finish against a stored turn", event(ports.ClaudeToolFinished, 9900), 0, "waiting 9000 9000")

	// An admitted transition keeps what else the document holds: a v6
	// document's startup-idle suppression stays, with its version.
	if _, err := store.db.ExecContext(ctx, `UPDATE identity_session_preferences SET driver_state_version=6, driver_state=
		'{"activity":{"session":"old-session","pid":120,"start":"old-start","turn":null,"state":"working","sinceMs":9000,"lastActivityMs":9000},"noStartupIdle":{"session":"old-session","pid":120,"start":"old-start"}}'
		WHERE identity_id=?`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	observe("approval on a v6 document", event(ports.ClaudeApprovalPrompt, 9950), 9950, "waiting 9950 9950")
	var kept string
	// The suppression is the object native's NoStartupIdle::read accepts
	// (driver_state.rs :146-173), kept whole.
	if err := store.db.QueryRowContext(ctx, `SELECT driver_state_version || ' ' || COALESCE(json_extract(driver_state,'$.noStartupIdle'),'dropped')
		FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).Scan(&kept); err != nil ||
		kept != `6 {"session":"old-session","pid":120,"start":"old-start"}` {
		t.Errorf("v6 document after an admitted approval = %q, %v, want version 6 with its noStartupIdle object", kept, err)
	}

	// The caller gate comes before either: another binding, session,
	// process or owner admits nothing and attributes nothing.
	stored("waiting", "null", 9000, 9000)
	for what, change := range map[string]func(*ports.ClaudeActivityObservation){
		"another binding": func(o *ports.ClaudeActivityObservation) { o.Expected.ID = bindingID2 },
		"another session": func(o *ports.ClaudeActivityObservation) { o.ProviderSession = "different-session" },
		"another process": func(o *ports.ClaudeActivityObservation) { o.Runtime.PID++ },
		"another owner":   func(o *ports.ClaudeActivityObservation) { o.Owner.PID++ },
		"no owner":        func(o *ports.ClaudeActivityObservation) { o.Owner.PID, o.Owner.StartIdentity = 0, "" },
		"an unknown kind": func(o *ports.ClaudeActivityObservation) { o.Kind = "turnEnded" },
	} {
		wrong := event(ports.ClaudeApprovalPrompt, 9950)
		change(&wrong)
		observe(what, wrong, 0, "waiting 9000 9000")
	}
	observe("the exact caller", event(ports.ClaudeApprovalPrompt, 9950), 9000, "waiting 9000 9000")
}

// An independently started Claude (no launch owner) is observed on the hosts
// its start and prompt are admitted on: a tmux pane and an approved external
// host's pane (independentHookHost; native's writers carry no host
// condition, provider_hook_command.rs commit_main_event_turn_with
// :2804-2960). On the external pane a question opens the waiting period its
// form is kept for, and the finished tool ends it. Native main-event proof
// (provider_hook_command.rs:2629–2644, binding/observation.rs:61–85)
// accepts a missing recorded start with matching PID and marker. A known
// conflicting start fails endpoint proof or the exact binding comparison
// if it changes before the write. The built-in PTY keeps its launched paths.
func TestClaudeActivityOfAnIndependentCallerOnItsHost(t *testing.T) {
	parallelStorageFixture(t)
	for _, row := range []struct {
		name, host       string
		incarnation      any
		conflictingStart bool
		admitted         bool
	}{
		{"tmux pane", "tmux", nil, false, true},
		{"approved external host's pane", "fixture", "pane-start", false, true},
		{"external host without a pane incarnation", "fixture", nil, false, true},
		{"external host with a conflicting pane incarnation", "fixture", "pane-start", true, false},
		{"built-in PTY host", "pty", "pane-start", false, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			ctx := t.Context()
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET transport=?,pane_incarnation=?,runtime_state='running',
				last_transition='started',runtime_pid=120,runtime_start_identity='old-start',
				observed_provider_session_id='old-session' WHERE id=?`, row.host, row.incarnation, binding.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,
				remembered_harness,runtime_mode,provider_session_id,driver_state,driver_state_version)
				VALUES (?,'claude','claude','default','old-session',
				'{"activity":{"session":"old-session","pid":120,"start":"old-start","turn":null,"state":"working","sinceMs":9000,"lastActivityMs":9000}}',3)`,
				bindingOwnerID); err != nil {
				t.Fatal(err)
			}
			current := currentDigestBinding(t, store)
			if current.Session.LaunchOwner != nil || current.Server.Host != row.host {
				t.Fatalf("fixture binding = host %q, owner %v", current.Server.Host, current.Session.LaunchOwner)
			}
			if row.conflictingStart {
				// Simulate replacement after caller proof, retaining the old
				// start in the expected binding and the same PID and marker.
				if _, err := store.db.ExecContext(ctx, "UPDATE bindings SET pane_incarnation='new-pane-start' WHERE id=?", current.ID); err != nil {
					t.Fatal(err)
				}
			}
			observe := func(kind ports.ClaudeActivityKind, now uint64) (period *uint64, state string) {
				t.Helper()
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					var err error
					// No owner: an independent caller.
					period, _, err = tx.Bindings().ObserveClaudeActivity(ports.ClaudeActivityObservation{Expected: current,
						Runtime: *current.Session.Runtime, ProviderSession: "old-session", Kind: kind, ObservedAtMs: now})
					return err
				})
				if err := store.db.QueryRowContext(ctx, `SELECT json_extract(driver_state,'$.activity.state')
					FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).Scan(&state); err != nil {
					t.Fatal(err)
				}
				return period, state
			}
			period, state := observe(ports.ClaudeApprovalPrompt, 9500)
			if !row.admitted {
				if period != nil || state != "working" {
					t.Fatalf("approval = period %v, %s; want nothing admitted", period, state)
				}
				return
			}
			if period == nil || *period != 9500 || state != "waiting" {
				t.Fatalf("approval = period %v, %s; want the waiting period 9500", period, state)
			}
			if period, state := observe(ports.ClaudeToolFinished, 9600); period != nil || state != "working" {
				t.Fatalf("tool finish = period %v, %s; want working and no period", period, state)
			}
		})
	}
}
