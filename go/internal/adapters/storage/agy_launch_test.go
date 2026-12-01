package storage

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestManagedAgyStartupStagesAndFencesExactForeground(t *testing.T) {
	parallelStorageFixture(t)
	for _, scenario := range []string{"early", "conflicting stage", "stale foreground", "late", "first prompt", "reaped"} {
		t.Run(scenario, func(t *testing.T) {
			store, key := piHookFixture(t)
			target := func() ports.AgyHookTarget {
				t.Helper()
				var found *ports.AgyHookTarget
				if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
					var err error
					found, err = tx.Bindings().ReadAgyHookTarget(key)
					return err
				}); err != nil || found == nil {
					t.Fatalf("Antigravity target = %+v: %v", found, err)
				}
				return *found
			}
			owner := core.ProcessIncarnation{PID: 42, StartIdentity: "owner"}
			child := core.ProcessIncarnation{PID: 120, StartIdentity: "agy-child"}
			start := ports.AgyStartupObservation{Target: target(), Owner: &owner, Runtime: child,
				Session: "agy-test", ObservedAtMs: 10000, Model: new("gemini-2.5-pro-high")}
			intent := ports.LaunchIntent{Expected: start.Target.Binding, Owner: owner, Driver: agyDriver,
				CreatedAtMs: 9000, ExpiresAtMs: 20000}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().CreateLaunchIntent(intent)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			observe := func(input ports.AgyStartupObservation, want bool) {
				t.Helper()
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().ObserveAgyStartup(input)
					requireBindingChange(t, ok, err, want)
					return nil
				})
			}
			admit := func(runtime core.ProcessIncarnation, exited bool) *core.Binding {
				t.Helper()
				var got *core.Binding
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					var err error
					got, err = tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: intent,
						Runtime: runtime, Channel: new(false), ObservedAtMs: 11000, AlreadyExited: exited})
					return err
				})
				return got
			}

			wrong := start
			wrong.Owner = &core.ProcessIncarnation{PID: owner.PID, StartIdentity: "reused-owner"}
			before := noticeChanges(t, store)
			observe(wrong, false)
			requireNoNoticeWrites(t, store, before)
			if scenario == "first prompt" {
				first := start
				first.FirstPreInvocation = true
				before := noticeChanges(t, store)
				observe(first, false)
				first.Owner = nil
				observe(first, false)
				requireNoNoticeWrites(t, store, before)
			}
			if scenario != "late" && scenario != "first prompt" {
				observe(start, true)
				if got := target().Binding.Session; got.Runtime != nil || got.ProviderSessionID != nil || got.LaunchOwner != nil {
					t.Fatalf("early staging learned a session: %+v", got)
				}
				row := piStoredRow(t, store, "launch_observations")
				if !strings.Contains(row, `"pending"`) || !strings.Contains(row, `"not_admitted"`) ||
					!strings.Contains(row, `noStartupIdle`) {
					t.Fatalf("unexpected native pending shape: %s", row)
				}
				before := noticeChanges(t, store)
				repeat := start
				repeat.ObservedAtMs++
				repeat.Model = new("ignored")
				observe(repeat, true)
				requireNoNoticeWrites(t, store, before)
				if got := piStoredRow(t, store, "launch_observations"); got != row {
					t.Fatalf("replay changed pending row: %s", got)
				}
			}
			switch scenario {
			case "conflicting stage", "stale foreground":
				if scenario == "conflicting stage" {
					conflict := start
					conflict.Session = "different"
					observe(conflict, false)
				} else if got := admit(core.ProcessIncarnation{PID: child.PID, StartIdentity: "reused-child"}, false); got != nil {
					t.Fatalf("admitted stale staged child: %+v", got)
				}
				if got := admit(child, false); got != nil || target().Binding.Session.Runtime != nil {
					t.Fatalf("settled conflict admitted a child: %+v", got)
				}
				if row := piStoredRow(t, store, "launch_observations"); !strings.Contains(row, `"settled"`) || !strings.Contains(row, `"conflict"`) {
					t.Fatalf("missing native conflict: %s", row)
				}
				return
			}
			binding := admit(child, scenario == "reaped")
			if binding == nil || binding.Session.Runtime == nil || *binding.Session.Runtime != child ||
				binding.Session.LaunchOwner == nil || *binding.Session.LaunchOwner != owner {
				t.Fatalf("foreground binding = %+v", binding)
			}
			if scenario == "reaped" {
				if binding.Session.RuntimeState != "ended" || binding.Session.ProviderSessionID != nil {
					t.Fatalf("reaped process learned a staged session: %+v", binding.Session)
				}
				return
			}
			if scenario == "late" || scenario == "first prompt" {
				if binding.Session.ProviderSessionID != nil {
					t.Fatalf("sessionless launch invented a session: %+v", binding.Session)
				}
				wrong := start
				wrong.Target, wrong.ObservedAtMs = target(), 12000
				wrong.FirstPreInvocation = scenario == "first prompt"
				wrong.Runtime.StartIdentity = "reused-child"
				before := noticeChanges(t, store)
				observe(wrong, false)
				requireNoNoticeWrites(t, store, before)
				wrong.Runtime = child
				stale := wrong
				stale.Target.PreferencesFingerprint = "stale"
				observe(stale, false)
				requireNoNoticeWrites(t, store, before)
				observe(wrong, true)
			}
			got := target().Binding
			if got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != start.Session {
				t.Fatalf("exact Antigravity session not learned: %+v", got)
			}
			if scenario == "first prompt" && (got.Session.LastTransition == nil ||
				*got.Session.LastTransition != string(core.LaunchTransitionResumed)) {
				t.Fatalf("first prompt did not name the owned launch as Resumed: %+v", got.Session)
			}
			var document string
			var version int
			if err := store.db.QueryRowContext(t.Context(), "SELECT driver_state,driver_state_version FROM identity_session_preferences").Scan(&document, &version); err != nil ||
				version != 6 || !strings.Contains(document, `"noStartupIdle":{"session":"agy-test","pid":120,"start":"agy-child"}`) ||
				strings.Contains(document, `"activity"`) {
				t.Fatalf("managed Antigravity state = %d %s: %v", version, document, err)
			}
			if scenario == "first prompt" {
				start.ObservedAtMs = 12000
				testOwnedAgyActivityFence(t, store, target, start)
			}
		})
	}
}

func testOwnedAgyActivityFence(t *testing.T, store *Storage, target func() ports.AgyHookTarget, startup ports.AgyStartupObservation) {
	t.Helper()
	valid := ports.AgyPreInvocationObservation{Target: target(), Runtime: startup.Runtime, Owner: startup.Owner,
		Session: startup.Session, Invocation: 1, ObservedAtMs: startup.ObservedAtMs + 1}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyPreInvocation(valid)
		requireBindingChange(t, got, err, true)
		return nil
	})
	valid.Target, valid.Invocation = target(), 2
	valid.ObservedAtMs++
	observeTool := func(event ports.AgyPreInvocationObservation, allowed bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			got, err := tx.Bindings().ObserveAgyToolActivity(ports.AgyToolActivityObservation{
				Target: event.Target, Owner: event.Owner, Runtime: event.Runtime, Session: event.Session,
				Kind: ports.AgyApprovalPrompt, ObservedAtMs: event.ObservedAtMs,
			})
			if err != nil || (got != nil) != allowed || got != nil && *got != event.ObservedAtMs {
				t.Fatalf("tool waiting period = %v, %v, allowed %t", got, err, allowed)
			}
			return nil
		})
	}
	for _, edit := range []func(*ports.AgyPreInvocationObservation){
		func(p *ports.AgyPreInvocationObservation) { p.Prompt = new("must not be captured") },
		func(p *ports.AgyPreInvocationObservation) { p.Runtime.StartIdentity = "reused-child" },
		func(p *ports.AgyPreInvocationObservation) { p.Session = "foreign" },
		func(p *ports.AgyPreInvocationObservation) { p.Target.PreferencesFingerprint = "stale" },
		func(p *ports.AgyPreInvocationObservation) { p.Target.Binding.PanePID++ },
		func(p *ports.AgyPreInvocationObservation) { p.Owner = nil },
		func(p *ports.AgyPreInvocationObservation) {
			p.Owner = &core.ProcessIncarnation{PID: startup.Owner.PID, StartIdentity: "reused-owner"}
		},
	} {
		event := valid
		edit(&event)
		before := noticeChanges(t, store)
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			got, err := tx.Bindings().ObserveAgyPreInvocation(event)
			requireBindingChange(t, got, err, false)
			return nil
		})
		requireNoNoticeWrites(t, store, before)
		if event.Prompt != nil {
			continue // Tool observations have no prompt text.
		}
		observeTool(event, false)
		requireNoNoticeWrites(t, store, before)
	}
	observeTool(valid, true)
}
