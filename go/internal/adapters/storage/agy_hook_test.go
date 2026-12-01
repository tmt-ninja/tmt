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

func TestAgyPreInvocationFencesNoOpsAndBatchRollback(t *testing.T) {
	store, key := piHookFixture(t)
	ctx := t.Context()
	runtime := core.ProcessIncarnation{PID: 120, StartIdentity: "agy-runtime"}
	var target *ports.AgyHookTarget
	read := func() {
		t.Helper()
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			target, err = tx.Bindings().ReadAgyHookTarget(key)
			return err
		}); err != nil || target == nil {
			t.Fatalf("target = %+v, %v", target, err)
		}
	}
	read()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
			Target: *target, Runtime: runtime, Session: "fixture-session", ObservedAtMs: 10_000,
		})
		requireBindingChange(t, got, err, true)
		return nil
	})
	read()
	event := ports.AgyPreInvocationObservation{
		Target: *target, Runtime: runtime, Session: "fixture-session", Invocation: 1, ObservedAtMs: 12_000,
	}
	observe := func(event ports.AgyPreInvocationObservation, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			got, err := tx.Bindings().ObserveAgyPreInvocation(event)
			requireBindingChange(t, got, err, want)
			return nil
		})
	}
	countBatches := func(want uint64) {
		t.Helper()
		var got uint64
		if err := store.db.QueryRowContext(ctx, "SELECT count(*) FROM capture_batches").Scan(&got); err != nil || got != want {
			t.Fatalf("batches = %d, want %d: %v", got, want, err)
		}
	}
	before := agyStartupRows(t, store)
	foreign := event
	foreign.Runtime.StartIdentity = "foreign-start"
	observe(foreign, false)
	foreign = event
	foreign.Session = "foreign-session"
	observe(foreign, false)
	later := event
	later.Invocation = 2
	observe(later, true)
	if got := agyStartupRows(t, store); got != before {
		t.Fatalf("foreign and no-op callbacks changed storage: %s", got)
	}
	countBatches(0)

	editResumeFixture(t, store, `CREATE TRIGGER fail_agy_prompt BEFORE INSERT ON capture_batches
		BEGIN SELECT RAISE(ABORT,'fixture batch error'); END`)
	beforeCursor := roomFixtureCursor(t, store)
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyPreInvocation(event)
		if got {
			t.Fatal("faulted prompt reported admission")
		}
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "fixture batch error") ||
		roomFixtureCursor(t, store) != beforeCursor || agyStartupRows(t, store) != before {
		t.Fatalf("prompt rollback: %v", err)
	}
	countBatches(0)
	editResumeFixture(t, store, "DROP TRIGGER fail_agy_prompt")
	observe(event, true)
	countBatches(1)
	before = agyStartupRows(t, store)
	observe(event, false)
	read()
	event.Target = *target
	observe(event, true) // Equal state at the same clock grants context, without another batch.
	event.ObservedAtMs--
	observe(event, true) // Older activity does not change the current turn.
	if got := agyStartupRows(t, store); got != before {
		t.Fatalf("stale and no-op callbacks changed storage: %s", got)
	}
	countBatches(1)
}
