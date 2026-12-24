package storage

import (
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func startTextRow(t *testing.T, store *Storage, query string) (got string) {
	t.Helper()
	if err := store.db.QueryRowContext(t.Context(), query).Scan(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

const owedStartText = "SELECT ifnull(start_text_owed,'none') FROM bindings"

func TestALaunchAdmissionOwesOnlyItsOwnStartText(t *testing.T) {
	parallelStorageFixture(t)
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		for _, launch := range []string{"resume", "prior-gone"} {
			for _, reported := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/reported early %t", driver, launch, reported), func(t *testing.T) {
					store, intent, child := startRaceFixture(t, driver, launch)
					editResumeFixture(t, store, "UPDATE bindings SET start_text_owed='another session'")
					want := "none"
					if reported {
						captured := *resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding
						writeCapturedStart(t, store, intent, child, captured, true)
						writeBindingTest(t, store, func(tx ports.StoreTx) error { return tx.Bindings().OweStartText(captured.ID, child) })
						if got := startTextRow(t, store, owedStartText); got != "another session" {
							t.Fatalf("a staged start changed the previous session's text to %q", got)
						}
						want = savedResumeSession
					}
					if admitCodexFixture(t, store, intent, child) == nil {
						t.Fatal("launch refused")
					}
					if got := startTextRow(t, store, owedStartText); got != want {
						t.Fatalf("the launch owes %q, want %q", got, want)
					}
				})
			}
		}
	}
}

func TestSettleStartTextOnlyForTheObservedSession(t *testing.T) {
	parallelStorageFixture(t)
	const reason = "SELECT ifnull(step||' '||reason,'none') FROM launch_observations"
	for _, tc := range []struct {
		name, owed, session, before string
		late, want                  bool
		reason                      string
	}{
		{"in time", savedResumeSession, savedResumeSession, "", false, true, "none"},
		{"late", savedResumeSession, savedResumeSession, "", true, true, "context budget_timeout"},
		{"late with a reason", savedResumeSession, savedResumeSession, "worker_error", true, true, "storage worker_error"},
		{"another session's text", "other", savedResumeSession, "", true, false, "none"},
		{"the binding moved on", savedResumeSession, "other", "", true, false, "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, intent, child := startRaceFixture(t, core.DriverClaude, "resume")
			if admitCodexFixture(t, store, intent, child) == nil {
				t.Fatal("launch refused")
			}
			writeCapturedStart(t, store, intent, child, *resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding, true)
			binding := *resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding
			writeBindingTest(t, store, func(tx ports.StoreTx) error { return tx.Bindings().OweStartText(binding.ID, child) })
			if got := startTextRow(t, store, owedStartText); got != savedResumeSession {
				t.Fatalf("an admitted start owes %q", got)
			}
			editResumeFixture(t, store, "UPDATE bindings SET start_text_owed=?", tc.owed)
			editResumeFixture(t, store, `UPDATE launch_observations SET step=CASE WHEN ?1='' THEN NULL ELSE 'storage' END,
				reason=NULLIF(?1,''),detail=NULL`, tc.before)
			for i, want := range []bool{tc.want, false} {
				got, err := store.SettleStartText(t.Context(), binding, core.DriverClaude, tc.session, tc.late)
				if err != nil || got != want {
					t.Fatalf("settle %d = %t, %v; want %t", i+1, got, err, want)
				}
			}
			if got := startTextRow(t, store, owedStartText); got != "none" {
				t.Fatalf("still owes %q", got)
			}
			if got := startTextRow(t, store, reason); got != tc.reason {
				t.Fatalf("reason %q, want %q", got, tc.reason)
			}
		})
	}
}
