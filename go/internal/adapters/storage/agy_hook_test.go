package storage

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func agyStartupRows(t *testing.T, store *Storage) string {
	t.Helper()
	var snapshot strings.Builder
	for _, table := range []string{"bindings", "identity_session_preferences", "identity_resume_records"} {
		var columns, rows string
		if err := store.db.QueryRowContext(t.Context(), "SELECT group_concat(name) FROM pragma_table_info(?)", table).Scan(&columns); err != nil {
			t.Fatal(err)
		}
		if err := store.db.QueryRowContext(t.Context(), "SELECT json_group_array(json_array("+columns+")) FROM "+table).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		snapshot.WriteString(rows)
	}
	return snapshot.String()
}

func TestAgyStartupRefusesBindingAndPreferenceDriftWithoutWrites(t *testing.T) {
	for _, tc := range []struct {
		name, mutation string
	}{
		{"binding", "UPDATE bindings SET pane_incarnation='changed'"},
		{"current", "INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel) SELECT identity_id,'agy',0 FROM bindings"},
		{"retained", "INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id) SELECT identity_id,'codex','embedded','retained' FROM bindings"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			var target *ports.AgyHookTarget
			if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			}); err != nil || target == nil {
				t.Fatalf("target = %+v, %v", target, err)
			}
			editResumeFixture(t, store, tc.mutation)
			cursor := roomFixtureCursor(t, store)
			before := agyStartupRows(t, store)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				got, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
					Target: *target, Runtime: core.ProcessIncarnation{PID: 120, StartIdentity: "agy-runtime"},
					Session: "fixture-session", ObservedAtMs: 10_000,
				})
				requireBindingChange(t, got, err, false)
				return nil
			})
			if got := agyStartupRows(t, store); got != before || roomFixtureCursor(t, store) != cursor {
				t.Fatalf("stale observation changed storage: %s, want %s", got, before)
			}
		})
	}
}
