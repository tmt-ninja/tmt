package storage

import (
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native drivers/claude/tests.rs a_compact_start_names_a_running_launch_owned_unnamed_key
// and clear_keeps_the_binding_runtime_..., compaction rows, through the
// storage writer that owns Go's Claude starts: a compaction of the running
// launch-owned key records `compacted` and keeps the driver state's turn
// evidence and source counters (driver_state::after_compaction); one of
// another conversation, after an end, or of an ended runtime admits nothing.
// claudeCompactionConsumption is a valid recorded consumption source.
const claudeCompactionConsumption = `{"value":{"inputTokens":3,"outputTokens":2,"cachedInputTokens":1,"epoch":"a0be3c52-44c8-44e5-922b-44a0201a9715","sequence":1,"observedAtMs":2400,"complete":true,"gap":false}}`

func TestClaudeCompactionKeepsTheRunningKeyLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	published := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', last_transition='started',
		runtime_pid=777, runtime_start_identity='runtime', observed_provider_session_id='current',
		launch_owner_pid=666, launch_owner_start_identity='owner'`)
	const previousState = `{"model":"claude-old","activity":{"session":"current","pid":777,"start":"runtime","state":"idle","turn":null,"sinceMs":100,"lastActivityMs":100},"consumption":` + claudeCompactionConsumption + `}`
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,driver_state_version,driver_state) VALUES (?,'claude','claude','default','current',4,?)`,
		bindingOwnerID, previousState)
	binding := readClaudeLifecycleBinding(t, store, published.IdentityID)
	observe := func(expected core.Binding, session string, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{
				Expected: expected, Owner: core.ProcessIncarnation{PID: 666, StartIdentity: "owner"},
				Runtime:         core.ProcessIncarnation{PID: 777, StartIdentity: "runtime"},
				ProviderSession: session, Transition: core.LaunchTransitionCompacted, ObservedAtMs: 2600,
			})
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	// A compaction of another conversation is refused and recorded, which
	// changes the binding: the next hook captures it afresh.
	observe(binding, "other", false)
	observe(readClaudeLifecycleBinding(t, store, published.IdentityID), "current", true)
	compacted := readClaudeLifecycleBinding(t, store, published.IdentityID)
	if s := compacted.Session; s.RuntimeState != "running" || *s.LastTransition != "compacted" ||
		*s.ProviderSessionID != "current" || s.Runtime.PID != 777 {
		t.Fatalf("compacted session = %+v", s)
	}
	var raw string
	var version uint16
	if err := store.db.QueryRowContext(t.Context(), `SELECT driver_state, driver_state_version FROM identity_session_preferences
		WHERE identity_id=?`, bindingOwnerID).Scan(&raw, &version); err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &state); err != nil || version != 4 || string(state["model"]) != `"claude-old"` ||
		state["activity"] == nil || string(state["consumption"]) != claudeCompactionConsumption || state["noStartupIdle"] != nil {
		t.Fatalf("compacted driver state v%d = %s (%v)", version, raw, err)
	}
	// Another compaction of the named key is a plain transition again.
	observe(compacted, "current", true)
	// After a provider end, and once the runtime ended, compaction admits nothing.
	for _, edit := range []string{`UPDATE bindings SET runtime_state='unknown', last_transition='ended'`,
		`UPDATE bindings SET runtime_state='ended', last_transition='compacted'`} {
		editResumeFixture(t, store, edit)
		observe(readClaudeLifecycleBinding(t, store, published.IdentityID), "current", false)
	}
}
