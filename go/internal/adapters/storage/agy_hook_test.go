package storage

import (
	"reflect"
	"strings"
	"testing"
	"time"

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
	for _, host := range []string{"tmux", "fixture"} {
		t.Run(host, func(t *testing.T) { checkAgyPreInvocationFences(t, host) })
	}
}

func checkAgyPreInvocationFences(t *testing.T, host string) {
	t.Helper()
	store, key := piHookFixture(t)
	key.Host = host
	editResumeFixture(t, store, "UPDATE bindings SET transport=?", host)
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
	if host == "fixture" {
		editResumeFixture(t, store, "UPDATE bindings SET launch_owner_pid=99,launch_owner_start_identity='fixture-owner'")
		read()
		// A managed external prompt is fenced like tmux: only its exact launch
		// owner may observe it (TestManagedAgyStartupStagesAndFencesExactForeground
		// external rows admit the exact owner).
		owned := event
		owned.Target, owned.Owner = *target, &core.ProcessIncarnation{PID: 98, StartIdentity: "other-owner"}
		ownedBefore := agyStartupRows(t, store)
		observe(owned, false)
		if agyStartupRows(t, store) != ownedBefore {
			t.Fatal("a foreign-owner external prompt changed storage")
		}
		editResumeFixture(t, store, "UPDATE bindings SET launch_owner_pid=NULL,launch_owner_start_identity=NULL")
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1")
		before = agyStartupRows(t, store)
		observe(event, false)
		if agyStartupRows(t, store) != before {
			t.Fatal("external prompt with stale selection changed storage")
		}
		read()
		event.Target = *target
	}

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

func TestAgyLaterManagedPromptPreservesRememberedMode(t *testing.T) {
	store, key, capture := agyActiveCaptureFixture(t)
	owner := core.ProcessIncarnation{PID: 121, StartIdentity: "fixture-owner"}
	editResumeFixture(t, store, "UPDATE bindings SET launch_owner_pid=?,launch_owner_start_identity=?", owner.PID, owner.StartIdentity)
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET runtime_mode='fixture-mode',
		driver_state=json_set(driver_state,'$.activity.state','waiting')`)
	readTarget := func() ports.AgyHookTarget {
		t.Helper()
		var target *ports.AgyHookTarget
		err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			var err error
			target, err = tx.Bindings().ReadAgyHookTarget(key)
			return err
		})
		if err != nil || target == nil {
			t.Fatalf("target = %+v, %v", target, err)
		}
		return *target
	}
	event := ports.AgyPreInvocationObservation{Target: readTarget(), Owner: &owner,
		Runtime: capture.Runtime, Session: capture.ProviderSession, Invocation: 2, ObservedAtMs: capture.ObservedAtMs}
	refuse := func(event ports.AgyPreInvocationObservation) {
		t.Helper()
		before := agyStartupRows(t, store)
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			got, err := tx.Bindings().ObserveAgyPreInvocation(event)
			requireBindingChange(t, got, err, false)
			return nil
		})
		if agyStartupRows(t, store) != before {
			t.Fatal("refused prompt changed stored rows")
		}
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='Invalid'")
	refuse(event)
	invalidMode := event
	invalidMode.Target = readTarget()
	refuse(invalidMode)

	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='other-mode'")
	event.Target = readTarget()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyPreInvocation(event)
		requireBindingChange(t, got, err, true)
		return nil
	})
	var mode, activity string
	var batches int
	if err := store.db.QueryRowContext(t.Context(), `SELECT runtime_mode,json_extract(driver_state,'$.activity.state'),
		(SELECT COUNT(*) FROM capture_batches) FROM identity_session_preferences`).Scan(&mode, &activity, &batches); err != nil ||
		mode != "other-mode" || activity != "working" || batches != 1 {
		t.Fatalf("later prompt stored mode=%q, activity=%q, batches=%d: %v", mode, activity, batches, err)
	}
}

func agyActiveCaptureFixture(t *testing.T) (*Storage, core.EndpointKey, ports.HookCapturePreparation) {
	t.Helper()
	store, key := piHookFixture(t)
	runtime := core.ProcessIncarnation{PID: 120, StartIdentity: "agy-runtime"}
	read := func() ports.AgyHookTarget {
		t.Helper()
		var target *ports.AgyHookTarget
		err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			var err error
			target, err = tx.Bindings().ReadAgyHookTarget(key)
			return err
		})
		if err != nil || target == nil {
			t.Fatalf("target = %+v, %v", target, err)
		}
		return *target
	}
	target := read()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
			Target: target, Runtime: runtime, Session: "fixture-session", ObservedAtMs: 10_000,
		})
		requireBindingChange(t, got, err, true)
		return nil
	})
	target = read()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyPreInvocation(ports.AgyPreInvocationObservation{
			Target: target, Runtime: runtime, Session: "fixture-session", Invocation: 1, ObservedAtMs: 12_000,
		})
		requireBindingChange(t, got, err, true)
		return nil
	})
	return store, key, ports.HookCapturePreparation{
		Expected: target.Binding, Driver: "agy", Runtime: runtime, ProviderSession: "fixture-session",
		CaptureSelectionFingerprint: target.CaptureSelectionFingerprint, ObservedAtMs: 13_000,
		Final: &core.HookFinalText{Text: "first answer", OriginalBytes: 12},
	}
}

func TestAgyIndependentPTYStartupFencesIncarnation(t *testing.T) {
	store, key := piHookFixture(t)
	key.Host = "pty"
	editResumeFixture(t, store, "UPDATE bindings SET transport='pty'")
	target := func() ports.AgyHookTarget {
		t.Helper()
		var got *ports.AgyHookTarget
		err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			var err error
			got, err = tx.Bindings().ReadAgyHookTarget(key)
			return err
		})
		if err != nil || got == nil {
			t.Fatalf("read empty PTY Agy target = %+v: %v", got, err)
		}
		return *got
	}
	initial := target()
	event := ports.AgyStartupObservation{Target: initial,
		Runtime: core.ProcessIncarnation{PID: 120, StartIdentity: "agy-runtime"},
		Session: "independent", ObservedAtMs: 10_000}
	observe := func(event ports.AgyStartupObservation, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			got, err := tx.Bindings().ObserveAgyStartup(event)
			requireBindingChange(t, got, err, want)
			return nil
		})
	}
	before := noticeChanges(t, store)
	pane := event
	pane.Runtime = core.ProcessIncarnation{PID: initial.Binding.PanePID, StartIdentity: *initial.Binding.PaneIncarnation}
	observe(pane, false)
	other := event
	other.IncumbentEvidence = ports.RuntimeIncumbentGone
	observe(other, false)
	requireNoNoticeWrites(t, store, before)
	observe(event, true)
	named := target()
	if got := named.Binding.Session; got.RuntimeState != "running" || got.LaunchOwner != nil ||
		got.Runtime == nil || *got.Runtime != event.Runtime || got.ProviderSessionID == nil || *got.ProviderSessionID != event.Session {
		t.Fatalf("independent PTY session = %+v", got)
	}
	before = noticeChanges(t, store)
	observe(event, false)
	replacement := event
	replacement.Target = named
	replacement.Runtime.PID++
	observe(replacement, false)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().RecordAgyStartRefusal(ports.AgyStartRefusalObservation{
			Target: initial, Reason: ports.StartRefusalPaneProcess, Session: event.Session, ObservedAtMs: 11_000,
		})
		requireBindingChange(t, got, err, false)
		return nil
	})
	requireNoNoticeWrites(t, store, before)
	event.Target = target()
	observe(event, true)
}

func TestAgyExternalStartupAdmitsOnlyIndependentStarted(t *testing.T) {
	store, key := piHookFixture(t)
	key.Host = "fixture"
	editResumeFixture(t, store, "UPDATE bindings SET transport='fixture'")
	var target *ports.AgyHookTarget
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		target, err = tx.Bindings().ReadAgyHookTarget(key)
		return err
	}); err != nil || target == nil {
		t.Fatalf("read external startup target = %+v, %v", target, err)
	}
	event := ports.AgyStartupObservation{
		Target: *target, Runtime: core.ProcessIncarnation{PID: 120, StartIdentity: "agy-runtime"},
		Session: "independent", ObservedAtMs: 10_000,
	}
	before := noticeChanges(t, store)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		for _, unsupported := range []func(*ports.AgyStartupObservation){
			func(event *ports.AgyStartupObservation) { event.Owner = &event.Runtime },
			func(event *ports.AgyStartupObservation) { event.InitialAdoption = true },
			func(event *ports.AgyStartupObservation) { event.FirstPreInvocation = true },
		} {
			refused := event
			unsupported(&refused)
			changed, err := repo.ObserveAgyStartup(refused)
			requireBindingChange(t, changed, err, false)
		}
		return nil
	})
	requireNoNoticeWrites(t, store, before)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		changed, err := tx.Bindings().ObserveAgyStartup(event)
		requireBindingChange(t, changed, err, true)
		return nil
	})
}

func TestAgyWritersAcceptLegacyExternalBinding(t *testing.T) {
	for _, family := range []string{"startup", "start refusal", "prompt", "tool", "continuation", "stop"} {
		t.Run(family, func(t *testing.T) {
			for _, conflict := range []bool{false, true} {
				name := "missing recorded start"
				if conflict {
					name = "known conflicting start"
				}
				t.Run(name, func(t *testing.T) {
					var store *Storage
					var key core.EndpointKey
					var capture ports.HookCapturePreparation
					if family == "startup" {
						store, key = piHookFixture(t)
					} else {
						store, key, capture = agyActiveCaptureFixture(t)
					}
					key.Host = "fixture"
					var start *string
					if conflict {
						start = new("old-pane-start")
					}
					editResumeFixture(t, store, "UPDATE bindings SET transport=?,pane_incarnation=?", key.Host, start)
					switch family {
					case "prompt", "tool", "stop":
						// A provider that execed at the pane PID still
						// has the exact stored runtime incarnation.
						editResumeFixture(t, store, "UPDATE bindings SET pane_pid=runtime_pid")
					case "continuation":
						editResumeFixture(t, store, `UPDATE bindings SET runtime_state='unknown',last_transition='cleared',
							launch_owner_pid=42,launch_owner_start_identity='agy-owner'`)
					}
					var target *ports.AgyHookTarget
					err := store.Read(t.Context(), func(tx ports.StoreTx) error {
						var err error
						target, err = tx.Bindings().ReadAgyHookTarget(key)
						return err
					})
					if err != nil || target == nil {
						t.Fatalf("external hook target = %+v, %v", target, err)
					}
					if conflict {
						// The same PID and marker now have another
						// known start after the caller froze its binding.
						editResumeFixture(t, store, "UPDATE bindings SET pane_incarnation='new-pane-start'")
					}
					before := noticeChanges(t, store)
					runtime, session := capture.Runtime, capture.ProviderSession
					if family == "startup" {
						runtime = core.ProcessIncarnation{PID: 120, StartIdentity: "agy-runtime"}
						session = "fixture-session"
					}
					var changed bool
					if family == "stop" {
						capture.Expected, capture.CaptureSelectionFingerprint = target.Binding, target.CaptureSelectionFingerprint
						event, err := store.PrepareHookCapture(t.Context(), capture)
						if err != nil {
							t.Fatal(err)
						}
						changed = event != nil && event.Capture != nil &&
							event.Capture.Admitted == core.HookCaptureCommitted && event.Capture.Response != nil
					} else {
						writeBindingTest(t, store, func(tx ports.StoreTx) error {
							repo := tx.Bindings()
							const now = 13_000
							var err error
							switch family {
							case "startup":
								changed, err = repo.ObserveAgyStartup(ports.AgyStartupObservation{
									Target: *target, Runtime: runtime, Session: session, ObservedAtMs: now})
							case "start refusal":
								changed, err = repo.RecordAgyStartRefusal(ports.AgyStartRefusalObservation{
									Target: *target, Session: "refused", Reason: ports.StartRefusalPreviousLive, ObservedAtMs: now})
							case "prompt":
								changed, err = repo.ObserveAgyPreInvocation(ports.AgyPreInvocationObservation{
									Target: *target, Runtime: runtime, Session: session, Invocation: 1, ObservedAtMs: now})
							case "tool":
								var period *uint64
								period, _, err = repo.ObserveAgyToolActivity(ports.AgyToolActivityObservation{
									Target: *target, Runtime: runtime, Session: session, Kind: ports.AgyApprovalPrompt, ObservedAtMs: now})
								changed = period != nil && *period == now
							case "continuation":
								changed, err = repo.ContinueAgySession(ports.AgySessionContinuation{
									Target: *target, Runtime: runtime, Owner: *target.Binding.Session.LaunchOwner,
									Session: "continued-session", ObservedAtMs: now})
							}
							return err
						})
					}
					if changed == conflict {
						t.Fatalf("admitted = %t, want %t", changed, !conflict)
					}
					if conflict || family == "stop" {
						requireNoNoticeWrites(t, store, before)
					}
				})
			}
		})
	}
}

func TestAgyPTYToolActivityFencesPaneAndOwner(t *testing.T) {
	parallelStorageFixture(t)
	for _, host := range []string{"pty", "fixture"} {
		t.Run(host, func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				bindingSQL string
				drift      bool
				want       bool
			}{
				{name: "exact unowned pane", want: true},
				{name: "owned pane", bindingSQL: "UPDATE bindings SET launch_owner_pid=99,launch_owner_start_identity='fixture-owner'"},
				{name: "reused pane runtime", bindingSQL: "UPDATE bindings SET runtime_start_identity='wrong-start'"},
				{name: "preference drift", drift: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					store, key, capture := agyActiveCaptureFixture(t)
					key.Host = host
					editResumeFixture(t, store, `UPDATE bindings SET transport=?,
				runtime_pid=pane_pid,runtime_start_identity=pane_incarnation`, host)
					if tc.bindingSQL != "" {
						editResumeFixture(t, store, tc.bindingSQL)
					}
					editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state=json_set(driver_state,
				'$.activity.pid',(SELECT runtime_pid FROM bindings),
				'$.activity.start',(SELECT runtime_start_identity FROM bindings))`)
					var target *ports.AgyHookTarget
					if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
						var err error
						target, err = tx.Bindings().ReadAgyHookTarget(key)
						return err
					}); err != nil || target == nil || target.Binding.Session.Runtime == nil {
						t.Fatalf("tool target = %+v: %v", target, err)
					}
					if tc.drift {
						editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1")
					}
					before := noticeChanges(t, store)
					writeBindingTest(t, store, func(tx ports.StoreTx) error {
						period, observed, err := tx.Bindings().ObserveAgyToolActivity(ports.AgyToolActivityObservation{
							Target: *target, Runtime: *target.Binding.Session.Runtime, Owner: target.Binding.Session.LaunchOwner,
							Session: capture.ProviderSession, Kind: ports.AgyApprovalPrompt, ObservedAtMs: capture.ObservedAtMs,
						})
						if err != nil || observed != tc.want || (period != nil) != tc.want || period != nil && *period != capture.ObservedAtMs {
							t.Fatalf("tool waiting period = %v, observed = %t: %v, want accepted %t", period, observed, err, tc.want)
						}
						return err
					})
					if !tc.want {
						requireNoNoticeWrites(t, store, before)
						return
					}
					var phase string
					if err := store.db.QueryRowContext(t.Context(), `SELECT json_extract(driver_state,'$.activity.state')
				FROM identity_session_preferences`).Scan(&phase); err != nil || phase != "waiting" {
						t.Fatalf("unowned pane tool activity = %q: %v", phase, err)
					}
				})
			}
		})
	}
}

func TestAgyPTYStopCaptureRequiresExactScope(t *testing.T) {
	store, key, input := agyActiveCaptureFixture(t)
	ctx := t.Context()
	key.Host = "pty"
	refresh := func() {
		t.Helper()
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			target, err := tx.Bindings().ReadAgyHookTarget(key)
			if err != nil {
				return err
			}
			if target == nil {
				t.Fatal("missing private Agy PTY capture target")
			}
			input.Expected, input.CaptureSelectionFingerprint = target.Binding, target.CaptureSelectionFingerprint
			input.Owner = core.ProcessIncarnation{}
			if target.Binding.Session.LaunchOwner != nil {
				input.Owner = *target.Binding.Session.LaunchOwner
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	refused := func(input ports.HookCapturePreparation) {
		t.Helper()
		before := noticeChanges(t, store)
		if event, err := store.PrepareHookCapture(ctx, input); err != nil || event != nil {
			t.Fatalf("refused PTY Stop prepared capture: %+v, %v", event, err)
		}
		requireNoNoticeWrites(t, store, before)
	}
	editResumeFixture(t, store, "UPDATE bindings SET transport='pty'")
	refresh()
	before := noticeChanges(t, store)
	if event, err := store.PrepareHookCapture(ctx, input); err != nil || event == nil ||
		event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("exact unowned PTY Stop did not prepare capture: %+v, %v", event, err)
	}
	requireNoNoticeWrites(t, store, before)
	editResumeFixture(t, store, "UPDATE bindings SET launch_owner_pid=99,launch_owner_start_identity='pty-owner'")
	refresh()
	before = noticeChanges(t, store)
	input.FollowUp = core.HookCaptureFollowUp{Usage: true, Transcript: new("/fixture/source.jsonl")}
	event, err := store.PrepareHookCapture(ctx, input)
	if err != nil || event == nil || event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted ||
		event.Capture.Response == nil || event.Capture.Turn != nil || event.FollowUp != input.FollowUp {
		t.Fatalf("exact PTY Stop did not prepare capture: %+v, %v", event, err)
	}
	requireNoNoticeWrites(t, store, before)

	for _, driver := range []core.DriverName{piDriver, core.DriverClaude, core.DriverCodex, core.DriverGemini} {
		wrong := input
		wrong.Driver = driver
		refused(wrong)
	}
	for _, mutate := range []func(*ports.HookCapturePreparation){
		func(p *ports.HookCapturePreparation) { p.Owner = core.ProcessIncarnation{} },
		func(p *ports.HookCapturePreparation) { p.Owner.StartIdentity = "wrong-owner" },
		func(p *ports.HookCapturePreparation) { p.Runtime.StartIdentity = "wrong-child" },
		func(p *ports.HookCapturePreparation) { p.ProviderSession = "wrong-session" },
		func(p *ports.HookCapturePreparation) { p.CaptureSelectionFingerprint = "" },
		func(p *ports.HookCapturePreparation) { p.Expected.Server.StartTime = "changed-supervisor" },
		func(p *ports.HookCapturePreparation) { p.Turn = new("synthetic") },
		func(p *ports.HookCapturePreparation) { p.FollowUp.Learning = &core.HookCaptureLearning{} },
	} {
		wrong := input
		mutate(&wrong)
		refused(wrong)
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1")
	refused(input)
	editResumeFixture(t, store, "UPDATE bindings SET plain_program='sh'")
	refresh()
	refused(input)
	editResumeFixture(t, store, `UPDATE bindings SET plain_program=NULL,
		launch_owner_pid=runtime_pid,launch_owner_start_identity=runtime_start_identity`)
	refresh()
	refused(input)
}

func TestAgyExternalStopCaptureRequiresUnownedBinding(t *testing.T) {
	store, key, input := agyActiveCaptureFixture(t)
	ctx := t.Context()
	key.Host = "fixture"
	editResumeFixture(t, store, "UPDATE bindings SET transport='fixture'")
	refresh := func() {
		t.Helper()
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			target, err := tx.Bindings().ReadAgyHookTarget(key)
			if err != nil {
				return err
			}
			if target == nil {
				t.Fatal("external capture target missing")
			}
			input.Expected = target.Binding
			input.CaptureSelectionFingerprint = target.CaptureSelectionFingerprint
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	before := noticeChanges(t, store)
	event, err := store.PrepareHookCapture(ctx, input)
	if err != nil || event == nil || event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted ||
		event.Capture.Response == nil {
		t.Fatalf("unowned external Stop preparation: %+v, %v", event, err)
	}
	requireNoNoticeWrites(t, store, before)

	editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1")
	before = noticeChanges(t, store)
	if event, err := store.PrepareHookCapture(ctx, input); err != nil || event != nil {
		t.Fatalf("stale external Stop selection prepared: %+v, %v", event, err)
	}
	requireNoNoticeWrites(t, store, before)

	editResumeFixture(t, store, "UPDATE bindings SET launch_owner_pid=99,launch_owner_start_identity='external-owner'")
	refresh()
	before = noticeChanges(t, store)
	// Native observe_bound_main_event_with (provider_hook_command.rs:2553-2760)
	// never compares launch_owner: the unscoped external Stop still prepares while the owner is retained
	// (CLI-29g). External callbacks carry no launch scope, so a scoped owner
	// still refuses.
	input.Owner = core.ProcessIncarnation{}
	if event, err := store.PrepareHookCapture(ctx, input); err != nil || event == nil || event.Capture == nil {
		t.Fatalf("unscoped Stop on an owned external binding = %+v, %v", event, err)
	}
	requireNoNoticeWrites(t, store, before)
	input.Owner = *input.Expected.Session.LaunchOwner
	if event, err := store.PrepareHookCapture(ctx, input); err != nil || event != nil {
		t.Fatalf("owned external Stop prepared with its owner: %+v, %v", event, err)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestAgyStopCaptureRequiresExactSelection(t *testing.T) {
	store, _, valid := agyActiveCaptureFixture(t)
	ctx := t.Context()
	event, err := store.PrepareHookCapture(ctx, valid)
	if err != nil || event == nil || event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("exact selection after activity advanced: %+v, %v", event, err)
	}
	for _, tc := range []struct {
		name string
		edit func(*ports.HookCapturePreparation)
	}{
		{"Pi cannot use Agy authority", func(p *ports.HookCapturePreparation) { p.Driver = "pi" }},
		{"Claude has no zero-owner path", func(p *ports.HookCapturePreparation) { p.Driver = core.DriverClaude }},
		{"Codex has no zero-owner path", func(p *ports.HookCapturePreparation) { p.Driver = core.DriverCodex }},
		{"fingerprint", func(p *ports.HookCapturePreparation) { p.CaptureSelectionFingerprint = "" }},
		{"binding", func(p *ports.HookCapturePreparation) { p.Expected.PanePID++ }},
		{"runtime", func(p *ports.HookCapturePreparation) { p.Runtime.StartIdentity = "other-start" }},
		{"session", func(p *ports.HookCapturePreparation) { p.ProviderSession = "other-session" }},
		{"turn", func(p *ports.HookCapturePreparation) { p.Turn = new("synthetic") }},
		{"learning", func(p *ports.HookCapturePreparation) { p.FollowUp.Learning = &core.HookCaptureLearning{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := valid
			tc.edit(&input)
			event, err := store.PrepareHookCapture(t.Context(), input)
			if err != nil || event != nil {
				t.Fatalf("refused preparation = %+v, %v", event, err)
			}
		})
	}
	path := new("/fixture/source.jsonl")
	for _, tc := range []struct {
		name        string
		input, want core.HookCaptureFollowUp
	}{
		{name: "usage", input: core.HookCaptureFollowUp{Usage: true}, want: core.HookCaptureFollowUp{Usage: true}},
		{name: "usage with bounded coordinate", input: core.HookCaptureFollowUp{Usage: true, Transcript: path},
			want: core.HookCaptureFollowUp{Usage: true, Transcript: path}},
		{name: "coordinate without usage", input: core.HookCaptureFollowUp{Transcript: path}},
		{name: "oversized coordinate", input: core.HookCaptureFollowUp{Usage: true, Transcript: new(strings.Repeat("x", 4097))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fenced := valid
			fenced.FollowUp = tc.input
			before := noticeChanges(t, store)
			event, err := store.PrepareHookCapture(ctx, fenced)
			if err != nil || event == nil || event.FollowUp != tc.want {
				t.Fatalf("usage preparation = %+v, %v, want %+v", event, err, tc.want)
			}
			requireNoNoticeWrites(t, store, before)
		})
	}
	editResumeFixture(t, store, `UPDATE bindings SET launch_owner_pid=99,launch_owner_start_identity='agy-owner' WHERE id=?`, valid.Expected.ID)
	valid.Expected.Session.LaunchOwner = &core.ProcessIncarnation{PID: 99, StartIdentity: "agy-owner"}
	// Native observe_bound_main_event_with (provider_hook_command.rs:2553-2760)
	// never compares launch_owner: an unscoped Stop from the exact runtime and
	// session prepares on a binding that retains its owner (CLI-29g).
	if event, err := store.PrepareHookCapture(ctx, valid); err != nil || event == nil || event.Capture == nil {
		t.Fatalf("zero owner on an owned tmux Agy binding = %+v, %v", event, err)
	}
	owned := valid
	owned.Owner = *valid.Expected.Session.LaunchOwner
	if event, err := store.PrepareHookCapture(ctx, owned); err != nil || event == nil ||
		event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted || event.Capture.Response == nil {
		t.Fatalf("exact owned Agy capture: %+v, %v", event, err)
	}
	interrupted := owned
	interrupted.Interrupted = true
	interrupted.FollowUp = core.HookCaptureFollowUp{Usage: true, Transcript: path}
	if event, err := store.PrepareHookCapture(ctx, interrupted); err != nil || event == nil ||
		event.Capture == nil || event.Capture.Response != nil || event.FollowUp != (core.HookCaptureFollowUp{}) {
		t.Fatalf("owned Agy interrupt retained a final or usage: %+v, %v", event, err)
	}
	for _, mutate := range []func(*ports.HookCapturePreparation){
		func(p *ports.HookCapturePreparation) { p.Owner.StartIdentity = "wrong-owner" },
		func(p *ports.HookCapturePreparation) { p.Runtime.StartIdentity = "wrong-child" },
		func(p *ports.HookCapturePreparation) { p.ProviderSession = "wrong-session" },
		func(p *ports.HookCapturePreparation) { p.CaptureSelectionFingerprint = "" },
	} {
		input := owned
		mutate(&input)
		if event, err := store.PrepareHookCapture(ctx, input); err != nil || event != nil {
			t.Fatalf("stale owned Agy evidence prepared a capture: %+v, %v", event, err)
		}
	}
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET channel=1 WHERE identity_id=?`, valid.Expected.IdentityID)
	if event, err := store.PrepareHookCapture(ctx, owned); err != nil || event != nil {
		t.Fatalf("stale owned Agy selection prepared a capture: %+v, %v", event, err)
	}
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET channel=NULL WHERE identity_id=?`, valid.Expected.IdentityID)
	editResumeFixture(t, store, `UPDATE bindings SET launch_owner_pid=NULL,launch_owner_start_identity=NULL WHERE id=?`, valid.Expected.ID)
	valid.Expected.Session.LaunchOwner = nil
	editResumeFixture(t, store, `UPDATE bindings SET plain_program='sh' WHERE id=?`, valid.Expected.ID)
	valid.Expected.Session.PlainProgram = new("sh")
	if event, err := store.PrepareHookCapture(ctx, valid); err != nil || event != nil {
		t.Fatalf("zero owner used a plain program binding: %+v, %v", event, err)
	}
	editResumeFixture(t, store, `UPDATE bindings SET plain_program=NULL WHERE id=?`, valid.Expected.ID)
	valid.Expected.Session.PlainProgram = nil
	editResumeFixture(t, store, `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		VALUES (?,'codex','embedded','earlier')`, valid.Expected.IdentityID)
	if event, err := store.PrepareHookCapture(ctx, valid); err != nil || event != nil {
		t.Fatalf("stale retained selection: %+v, %v", event, err)
	}
}

func TestAgyQueuedStopRetainsHistoricalFinalWithoutIdlingNewerBatch(t *testing.T) {
	store, key, input := agyActiveCaptureFixture(t)
	ctx := t.Context()
	event, err := store.PrepareHookCapture(ctx, input)
	if err != nil || event == nil || event.Capture == nil || event.Capture.Batch == nil {
		t.Fatalf("prepared capture = %+v, %v", event, err)
	}
	var target *ports.AgyHookTarget
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		target, err = tx.Bindings().ReadAgyHookTarget(key)
		return err
	}); err != nil || target == nil {
		t.Fatalf("newer target = %+v, %v", target, err)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyPreInvocation(ports.AgyPreInvocationObservation{
			Target: *target, Runtime: input.Runtime, Session: input.ProviderSession, Invocation: 1, ObservedAtMs: 14_000,
		})
		requireBindingChange(t, got, err, true)
		return nil
	})
	before := agyStartupRows(t, store)
	receipt, err := store.CommitCapture(ctx, *event)
	if err != nil || receipt.Outcome != core.HookCaptureCommitted || agyStartupRows(t, store) != before {
		t.Fatalf("historical receipt = %+v, error = %v, bindings/preferences changed = %t", receipt, err, agyStartupRows(t, store) != before)
	}
	var text, batch, open string
	if err := store.db.QueryRowContext(ctx, `SELECT f.text,e.batch_id,
		(SELECT id FROM capture_batches WHERE closed_ms IS NULL)
		FROM recent_responses f JOIN capture_entries e ON e.response_sequence=f.sequence`).Scan(&text, &batch, &open); err != nil ||
		text != "first answer" || batch != *event.Capture.Batch || open == batch {
		t.Fatalf("historical final = %q, batch = %q, live batch = %q: %v", text, batch, open, err)
	}
}

func TestAgyToolActivityReturnsOnlyExactWaitingPeriod(t *testing.T) {
	store, key, capture := agyActiveCaptureFixture(t)
	ctx := t.Context()
	read := func() ports.AgyHookTarget {
		t.Helper()
		var target *ports.AgyHookTarget
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			target, err = tx.Bindings().ReadAgyHookTarget(key)
			return err
		})
		if err != nil || target == nil {
			t.Fatalf("target = %+v, %v", target, err)
		}
		return *target
	}
	event := ports.AgyToolActivityObservation{
		Target: read(), Runtime: capture.Runtime, Session: capture.ProviderSession,
		Kind: ports.AgyApprovalPrompt, ObservedAtMs: 13_000,
	}
	observe := func(t *testing.T, event ports.AgyToolActivityObservation, want uint64, observed bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			got, admitted, err := tx.Bindings().ObserveAgyToolActivity(event)
			if err != nil || admitted != observed || want == 0 && got != nil || want != 0 && (got == nil || *got != want) {
				t.Fatalf("waiting period = %v, observed = %t, want period %d and observed %t: %v", got, admitted, want, observed, err)
			}
			return nil
		})
	}
	before := noticeChanges(t, store)
	foreign := event
	foreign.Session = "other"
	t.Run("wrong session", func(t *testing.T) { observe(t, foreign, 0, false) })
	foreign = event
	foreign.Runtime.StartIdentity = "other"
	t.Run("wrong runtime", func(t *testing.T) { observe(t, foreign, 0, false) })
	foreign = event
	foreign.ObservedAtMs = 11_999
	t.Run("clock rollback", func(t *testing.T) { observe(t, foreign, 0, true) })
	requireNoNoticeWrites(t, store, before)
	t.Run("approval committed", func(t *testing.T) { observe(t, event, 13_000, true) })
	before = noticeChanges(t, store)
	t.Run("stale target", func(t *testing.T) { observe(t, event, 0, false) }) // The first committed Waiting preference changed the snapshot.
	event.Target = read()
	event.ObservedAtMs++
	t.Run("repeat approval", func(t *testing.T) { observe(t, event, 13_000, true) })
	requireNoNoticeWrites(t, store, before)
	event.Kind = ports.AgyToolFinished
	t.Run("tool finish committed", func(t *testing.T) { observe(t, event, 0, true) })
	event.Target = read()
	before = noticeChanges(t, store)
	t.Run("tool finish while working", func(t *testing.T) { observe(t, event, 0, false) })
	requireNoNoticeWrites(t, store, before)
	event.Kind = ports.AgyApprovalPrompt
	event.ObservedAtMs++
	editResumeFixture(t, store, `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		VALUES (?,'codex','embedded','changed')`, capture.Expected.IdentityID)
	before = noticeChanges(t, store)
	t.Run("preferences changed", func(t *testing.T) { observe(t, event, 0, false) })
	requireNoNoticeWrites(t, store, before)
}

func TestAgyToolActivityObservationOutcome(t *testing.T) {
	for _, tc := range []struct {
		name      string
		seed      string
		kind      ports.AgyToolActivityKind
		observed  bool
		wantError string
	}{
		{name: "unknown kind"},
		{name: "approval without activity", seed: "json_remove(driver_state,'$.activity')", kind: ports.AgyApprovalPrompt, observed: true},
		{name: "tool finish without activity", seed: "json_remove(driver_state,'$.activity')", kind: ports.AgyToolFinished},
		{name: "approval while idle", seed: "json_set(driver_state,'$.activity.state','idle')", kind: ports.AgyApprovalPrompt, observed: true},
		{name: "approval with a correlated turn", seed: "json_set(driver_state,'$.activity.turn','another-turn')", kind: ports.AgyApprovalPrompt, observed: true},
		{name: "tool finish with a correlated waiting turn", seed: "json_set(driver_state,'$.activity.state','waiting','$.activity.turn','another-turn')", kind: ports.AgyToolFinished, observed: true},
		{name: "read failed", kind: ports.AgyApprovalPrompt, wantError: "identity_session_preferences"},
		{name: "write declined", kind: ports.AgyApprovalPrompt, wantError: "Antigravity preferences changed during activity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key, capture := agyActiveCaptureFixture(t)
			if tc.seed != "" {
				editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state="+tc.seed)
			}
			var target *ports.AgyHookTarget
			err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			})
			if err != nil || target == nil {
				t.Fatalf("tool target = %+v, %v", target, err)
			}
			switch tc.name {
			case "read failed":
				editResumeFixture(t, store, "ALTER TABLE identity_session_preferences RENAME TO fixture_preferences")
			case "write declined":
				editResumeFixture(t, store, `CREATE TRIGGER decline_agy_activity BEFORE UPDATE ON identity_session_preferences
					BEGIN SELECT RAISE(IGNORE); END`)
			}
			before := noticeChanges(t, store)
			err = store.Write(t.Context(), func(tx ports.StoreTx) error {
				period, observed, err := tx.Bindings().ObserveAgyToolActivity(ports.AgyToolActivityObservation{
					Target: *target, Runtime: capture.Runtime, Session: capture.ProviderSession,
					Kind: tc.kind, ObservedAtMs: capture.ObservedAtMs,
				})
				if period != nil || observed != tc.observed {
					t.Errorf("waiting period = %v, observed = %t, want no period and observed %t", period, observed, tc.observed)
				}
				return err
			})
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("observation error = %v, want %q", err, tc.wantError)
			}
			requireNoNoticeWrites(t, store, before)
		})
	}
}

func TestReadAgyRememberedStartSelectsOnlyOneCurrentSavedIdentity(t *testing.T) {
	store := bindingFixture(t)
	const session = "remembered-thread"
	check := func(thread string, want core.IdentityID) {
		t.Helper()
		before := noticeChanges(t, store)
		err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			got, err := tx.Bindings().ReadRememberedStart(core.DriverAgy, thread)
			if err != nil {
				return err
			}
			if want == "" {
				if got != nil {
					t.Fatalf("lookup %q selected %+v", thread, got)
				}
				return nil
			}
			current, err := tx.Bindings().ReadResume(want)
			if err != nil || got == nil || got.Identity.ID != want || got.Selected == nil ||
				got.Selected.ProviderSession != thread || got.Selected.Driver != "agy" || !reflect.DeepEqual(got, current) {
				t.Fatalf("lookup %q = %+v, want %+v: %v", thread, got, current, err)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		requireNoNoticeWrites(t, store, before)
	}
	check(session, "")
	editResumeFixture(t, store, `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		VALUES (?,'agy','default',?)`, bindingOwnerID, session)
	check(session, "")
	for _, id := range []core.IdentityID{bindingOwnerID, bindingOtherID} {
		editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
			VALUES (?,'agy','agy','default',?)`, id, session)
	}
	check("remembered", "")
	check(session, bindingOwnerID)
	editResumeFixture(t, store, "UPDATE identities SET lifetime='saved' WHERE id=?", bindingOtherID)
	check(session, "")
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=2000 WHERE id=?", bindingOwnerID)
	check(session, bindingOtherID)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET remembered_harness='codex',runtime_mode='embedded' WHERE identity_id=?", bindingOtherID)
	check(session, "")
}

// Mirrors native initial_session_adoption_preserves_preferences_and_loses_to_concurrent_changes.
func TestAgyInitialAdoptionRejectsOccupiedOrChangedSnapshots(t *testing.T) {
	parallelStorageFixture(t)
	const remembered = `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		SELECT identity_id,'codex','agy','default','same-session' FROM bindings`
	const retained = `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		SELECT identity_id,'codex','embedded','earlier' FROM bindings`
	const ended = `UPDATE bindings SET runtime_state='ended',last_transition='ended',runtime_pid=123,runtime_start_identity='earlier-runtime'`
	for _, tc := range []struct {
		name                  string
		beforeRead, afterRead string
		edit                  func(*ports.AgyStartupObservation)
	}{
		{name: "ended binding", beforeRead: ended},
		{name: "observed binding", beforeRead: `UPDATE bindings SET runtime_state='running',last_transition='started',runtime_pid=123,runtime_start_identity='earlier-runtime'`},
		{name: "current remembered session", beforeRead: remembered},
		{name: "retained session", beforeRead: retained},
		{name: "concurrent binding change", afterRead: "UPDATE bindings SET pane_incarnation='replaced'"},
		{name: "concurrent current selection", afterRead: `INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel)
			SELECT identity_id,'codex',1 FROM bindings`},
		{name: "concurrent retained selection", afterRead: retained},
		{name: "recorded owner", beforeRead: `UPDATE bindings SET runtime_pid=120,runtime_start_identity='agy-runtime',
			launch_owner_pid=121,launch_owner_start_identity='owner'`},
		{name: "owner", edit: func(p *ports.AgyStartupObservation) {
			p.Owner = &core.ProcessIncarnation{PID: 121, StartIdentity: "owner"}
		}},
		{name: "owned first invocation mode", edit: func(p *ports.AgyStartupObservation) { p.FirstPreInvocation = true }},
		{name: "startup model", edit: func(p *ports.AgyStartupObservation) { p.Model = new("gemini-model") }},
		{name: "reused pane process", edit: func(p *ports.AgyStartupObservation) { p.Runtime.PID = p.Target.Binding.PanePID }},
		{name: "pane process SessionStart", edit: func(p *ports.AgyStartupObservation) {
			p.InitialAdoption = false
			p.Runtime = core.ProcessIncarnation{PID: p.Target.Binding.PanePID, StartIdentity: *p.Target.Binding.PaneIncarnation}
		}},
	} {
		for _, host := range []string{"tmux", "pty"} {
			t.Run(host+"/"+tc.name, func(t *testing.T) {
				store, key := piHookFixture(t)
				key.Host = host
				if host == "pty" {
					editResumeFixture(t, store, "UPDATE bindings SET transport='pty'")
				}
				if tc.beforeRead != "" {
					editResumeFixture(t, store, tc.beforeRead)
				}
				var target *ports.AgyHookTarget
				if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
					var err error
					target, err = tx.Bindings().ReadAgyHookTarget(key)
					return err
				}); err != nil || target == nil {
					t.Fatalf("adoption target = %+v: %v", target, err)
				}
				if tc.afterRead != "" {
					editResumeFixture(t, store, tc.afterRead)
				}
				before, cursor := agyStartupRows(t, store), roomFixtureCursor(t, store)
				input := ports.AgyStartupObservation{Target: *target, InitialAdoption: true,
					Runtime: core.ProcessIncarnation{PID: 120, StartIdentity: "agy-runtime"},
					Session: "same-session", ObservedAtMs: 10000}
				if tc.edit != nil {
					tc.edit(&input)
				}
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					got, err := tx.Bindings().ObserveAgyStartup(input)
					requireBindingChange(t, got, err, false)
					return nil
				})
				if got := agyStartupRows(t, store); got != before || roomFixtureCursor(t, store) != cursor {
					t.Fatalf("refused adoption changed durable rows: %s, prior %s", got, before)
				}
			})
		}
	}
}

func TestAgyPaneStopCaptureRequiresIndependentExactSelection(t *testing.T) {
	store, key := piHookFixture(t)
	ctx := t.Context()
	target := func() ports.AgyHookTarget {
		t.Helper()
		var got *ports.AgyHookTarget
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			got, err = tx.Bindings().ReadAgyHookTarget(key)
			return err
		})
		if err != nil || got == nil {
			t.Fatalf("Agy Stop target = %+v, %v", got, err)
		}
		return *got
	}
	initial := target()
	runtime := core.ProcessIncarnation{PID: initial.Binding.PanePID, StartIdentity: *initial.Binding.PaneIncarnation}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
			Target: initial, InitialAdoption: true, Runtime: runtime, Session: "pane-session", ObservedAtMs: 10_000,
		})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	current := target()
	valid := ports.HookCapturePreparation{
		Expected: current.Binding, CaptureSelectionFingerprint: current.CaptureSelectionFingerprint,
		Driver: agyDriver, Runtime: runtime, ProviderSession: "pane-session", ObservedAtMs: 11_000,
		Final: &core.HookFinalText{Text: "unbatched final", OriginalBytes: 15},
	}
	event, err := store.PrepareHookCapture(ctx, valid)
	if err != nil || event == nil || event.Capture == nil || event.Capture.Admitted != core.HookCaptureNoAdmittedStart || event.Capture.Batch != nil {
		t.Fatalf("exact pane Stop preparation = %+v, %v", event, err)
	}
	refused := func(input ports.HookCapturePreparation) {
		t.Helper()
		before := noticeChanges(t, store)
		if event, err := store.PrepareHookCapture(ctx, input); err != nil || event != nil {
			t.Fatalf("pane Stop unexpectedly prepared: %+v, %v", event, err)
		}
		requireNoNoticeWrites(t, store, before)
	}
	for _, driver := range []core.DriverName{piDriver, core.DriverClaude, core.DriverCodex} {
		input := valid
		input.Driver = driver
		refused(input)
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness='agy',channel=1")
	refused(valid)
	current = target()
	valid.CaptureSelectionFingerprint = current.CaptureSelectionFingerprint

	editResumeFixture(t, store, "UPDATE bindings SET runtime_start_identity='another-pane-incarnation'")
	changed := valid
	changed.Expected = target().Binding
	changed.Runtime = *changed.Expected.Session.Runtime
	refused(changed)

	editResumeFixture(t, store, "UPDATE bindings SET runtime_start_identity=?,launch_owner_pid=99,launch_owner_start_identity='owner'", runtime.StartIdentity)
	owned := valid
	owned.Expected = target().Binding
	owned.Owner = *owned.Expected.Session.LaunchOwner
	refused(owned)
}

// Native observe_bound_main_event_with falls back only for a matching current
// remembered session, under the same binding and preference CAS as startup.
func TestAgyRememberedPromptRefusesDriftWithoutWrites(t *testing.T) {
	parallelStorageFixture(t)
	const remembered = `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		SELECT identity_id,'agy','agy','default','same-session' FROM bindings`
	const retained = `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		SELECT identity_id,'agy','default','same-session' FROM bindings`
	for _, tc := range []struct {
		name, selection, drift, callbackSession string
	}{
		{name: "foreign session", selection: remembered, callbackSession: "foreign"},
		{name: "retained only", selection: retained},
		{name: "binding drift", selection: remembered, drift: "UPDATE bindings SET pane_incarnation='replaced'"},
		{name: "current preference drift", selection: remembered, drift: "UPDATE identity_session_preferences SET channel=1"},
		{name: "retained preference drift", selection: remembered, drift: `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
			SELECT identity_id,'codex','embedded','other-session' FROM bindings`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			editResumeFixture(t, store, tc.selection)
			var target *ports.AgyHookTarget
			err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			})
			if err != nil || target == nil {
				t.Fatalf("remembered prompt target = %+v: %v", target, err)
			}
			if tc.drift != "" {
				editResumeFixture(t, store, tc.drift)
			}
			session := tc.callbackSession
			if session == "" {
				session = "same-session"
			}
			before, cursor := agyStartupRows(t, store), roomFixtureCursor(t, store)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
					Target: *target, FirstPreInvocation: true, Session: session, ObservedAtMs: 10000,
					Runtime: core.ProcessIncarnation{PID: 120, StartIdentity: "agy-runtime"},
				})
				requireBindingChange(t, ok, err, false)
				return nil
			})
			if after := agyStartupRows(t, store); after != before || roomFixtureCursor(t, store) != cursor {
				t.Fatalf("refused remembered prompt changed durable rows: %s, prior %s", after, before)
			}
		})
	}
}

func TestAgyReplacementFencesExactIncumbentAndKeepsOtherAuthority(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name     string
		driver   string
		drift    string
		edit     func(*ports.AgyStartupObservation)
		admitted bool
	}{
		{name: "gone replacement", admitted: true},
		{name: "unproved", edit: func(event *ports.AgyStartupObservation) {
			event.IncumbentEvidence = ports.RuntimeIncumbentUnproved
		}},
		{name: "invalid", edit: func(event *ports.AgyStartupObservation) {
			event.IncumbentEvidence = "invalid"
		}},
		{name: "alive running", edit: func(event *ports.AgyStartupObservation) {
			event.IncumbentEvidence = ports.RuntimeIncumbentAlive
		}},
		{name: "same incarnation", edit: func(event *ports.AgyStartupObservation) {
			event.Runtime = *event.Target.Binding.Session.Runtime
		}},
		{name: "pane PID", edit: func(event *ports.AgyStartupObservation) {
			event.Runtime = core.ProcessIncarnation{
				PID: event.Target.Binding.PanePID, StartIdentity: *event.Target.Binding.PaneIncarnation,
			}
		}},
		{name: "managed incoming", edit: func(event *ports.AgyStartupObservation) {
			event.Owner = event.Target.Binding.Session.LaunchOwner
		}},
		{name: "foreign driver", driver: "codex"},
		{name: "foreign prompt session", edit: func(event *ports.AgyStartupObservation) {
			event.FirstPreInvocation = true
		}},
		{name: "binding drift", drift: "UPDATE bindings SET pane_incarnation='replaced'"},
		{name: "preference drift", drift: "UPDATE identity_session_preferences SET channel=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			key.Host = "pty"
			editResumeFixture(t, store, "UPDATE bindings SET transport='pty'")
			driver := tc.driver
			if driver == "" {
				driver = "agy"
			}
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',
				runtime_pid=123,runtime_start_identity='old-runtime',observed_provider_session_id='older-session',
				launch_owner_pid=124,launch_owner_start_identity='old-owner',runtime_start_refusal='{}'`)
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,
				remembered_harness,runtime_mode,provider_session_id)
				SELECT identity_id,?,?,'default','older-session' FROM bindings`, driver, driver)
			editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,
				runtime_pid,runtime_start,created_ms) SELECT 'prior',identity_id,id,'agy','older-session',123,'old-runtime',100 FROM bindings`)
			editResumeFixture(t, store, `INSERT INTO launch_observations(binding_id,preferences_fingerprint,
				owner_pid,owner_start,driver,created_at_ms,expires_at_ms,status)
				SELECT id,?,124,'old-owner','agy',100,20000,'admitted' FROM bindings`, strings.Repeat("1", 64))
			handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
			var target *ports.AgyHookTarget
			err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			})
			if err != nil || target == nil {
				t.Fatalf("replacement target = %+v: %v", target, err)
			}
			if tc.drift != "" {
				editResumeFixture(t, store, tc.drift)
			}
			event := ports.AgyStartupObservation{Target: *target, IncumbentEvidence: ports.RuntimeIncumbentGone,
				Runtime: core.ProcessIncarnation{PID: 120, StartIdentity: "new-runtime"},
				Session: "new-session", ObservedAtMs: 10000}
			if tc.edit != nil {
				tc.edit(&event)
			}
			before, cursor := agyStartupRows(t, store), roomFixtureCursor(t, store)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveAgyStartup(event)
				requireBindingChange(t, ok, err, tc.admitted)
				return nil
			})
			var closed *uint64
			if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='prior'").Scan(&closed); err != nil {
				t.Fatal(err)
			}
			if tc.admitted {
				got := currentDigestBinding(t, store).Session
				if got.Runtime == nil || *got.Runtime != event.Runtime ||
					got.ProviderSessionID == nil || *got.ProviderSessionID != event.Session ||
					got.LaunchOwner != nil || got.StartRefusal != nil || closed == nil || *closed != event.ObservedAtMs {
					t.Fatalf("replacement state = %+v, prior batch closed at %v", got, closed)
				}
			} else if closed != nil || agyStartupRows(t, store) != before || roomFixtureCursor(t, store) != cursor {
				t.Fatal("refused Agy replacement changed storage")
			}
			var observation string
			if err := store.db.QueryRowContext(t.Context(), `SELECT json_array(owner_pid,owner_start,driver,
				created_at_ms,expires_at_ms,status,preferences_fingerprint) FROM launch_observations`).Scan(&observation); err != nil ||
				observation != `[124,"old-owner","agy",100,20000,"admitted","`+strings.Repeat("1", 64)+`"]` {
				t.Fatalf("old launch observation = %s, %v", observation, err)
			}
			assertDigestContinuation(t, store, !tc.admitted)
			if tc.admitted {
				var confirmed uint64
				err := store.db.QueryRowContext(t.Context(), "SELECT confirmed_at_ms FROM focus_checklists WHERE id=?", digestTestChecklist).Scan(&confirmed)
				if err != nil || confirmed != event.ObservedAtMs {
					t.Fatalf("replacement continuation confirmation = %d, %v", confirmed, err)
				}
			}
		})
	}
}

func TestAgySameIncarnationTurnoverFencesAndRollsBack(t *testing.T) {
	parallelStorageFixture(t)
	for _, host := range []string{"tmux", "pty"} {
		t.Run(host, func(t *testing.T) {
			for _, tc := range []struct {
				name, mutation string
				writeFailure   bool
			}{
				{name: "binding drift", mutation: "UPDATE bindings SET pane_incarnation='changed'"},
				{name: "preference drift", mutation: "UPDATE identity_session_preferences SET channel=1"},
				{name: "remembering failure", writeFailure: true, mutation: `CREATE TRIGGER fail_agy_remember
			BEFORE UPDATE ON identity_session_preferences BEGIN SELECT RAISE(ABORT,'fixture: remember failed'); END`},
			} {
				t.Run(tc.name, func(t *testing.T) {
					store, key := piHookFixture(t)
					key.Host = host
					editResumeFixture(t, store, "UPDATE bindings SET transport=?", host)
					editResumeFixture(t, store, `UPDATE bindings SET runtime_state='unknown',last_transition='ended',
				runtime_pid=120,runtime_start_identity='agy-runtime',observed_provider_session_id='old-session'`)
					editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,
				remembered_harness,runtime_mode,provider_session_id)
				SELECT identity_id,'agy','agy','default','old-session' FROM bindings`)
					editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,
				runtime_pid,runtime_start,created_ms) SELECT 'prior',identity_id,id,'agy','old-session',120,'agy-runtime',100 FROM bindings`)
					handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
					var target *ports.AgyHookTarget
					if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
						var err error
						target, err = tx.Bindings().ReadAgyHookTarget(key)
						return err
					}); err != nil || target == nil {
						t.Fatalf("turnover target = %+v: %v", target, err)
					}
					editResumeFixture(t, store, tc.mutation)
					before, cursor := agyStartupRows(t, store), roomFixtureCursor(t, store)
					err := store.Write(t.Context(), func(tx ports.StoreTx) error {
						ok, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
							Target: *target, Runtime: *target.Binding.Session.Runtime,
							Session: "next-session", ObservedAtMs: 10_000,
						})
						if ok {
							t.Error("turnover admitted despite drift or failure")
						}
						return err
					})
					if tc.writeFailure {
						if err == nil || !strings.Contains(err.Error(), "fixture: remember failed") {
							t.Fatalf("turnover error = %v", err)
						}
					} else if err != nil {
						t.Fatal(err)
					}
					var closed *uint64
					if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='prior'").Scan(&closed); err != nil {
						t.Fatal(err)
					}
					if closed != nil || agyStartupRows(t, store) != before || roomFixtureCursor(t, store) != cursor {
						t.Fatal("refused or rolled-back turnover changed durable state")
					}
					assertDigestContinuation(t, store, true)
				})
			}
		})
	}
}

func TestAgyPlainStartupFencesSelectionAndRollsBack(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, mutation     string
		writeFailure, same bool
	}{
		{name: "plain binding drift", mutation: "UPDATE bindings SET plain_program='changed'"},
		{name: "retained choice drift", mutation: "UPDATE identity_resume_records SET channel=1"},
		{name: "selection failure", writeFailure: true, mutation: `CREATE TRIGGER fail_agy_selection
			BEFORE DELETE ON identity_resume_records WHEN OLD.harness='agy'
			BEGIN SELECT RAISE(ABORT,'fixture: selection failed'); END`},
		{name: "same runtime binding drift", same: true, mutation: "UPDATE bindings SET pane_incarnation='changed'"},
		{name: "same runtime current choice drift", same: true, mutation: "UPDATE identity_session_preferences SET channel=0"},
		{name: "same runtime retained choice drift", same: true, mutation: "UPDATE identity_resume_records SET channel=1"},
		{name: "same runtime selection failure", same: true, writeFailure: true, mutation: `CREATE TRIGGER fail_agy_selection
			BEFORE DELETE ON identity_resume_records WHEN OLD.harness='agy'
			BEGIN SELECT RAISE(ABORT,'fixture: selection failed'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',
				runtime_pid=120,runtime_start_identity='plain-runtime',plain_program='sh',
				launch_owner_pid=121,launch_owner_start_identity='old-owner'`)
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,
				remembered_harness,runtime_mode,provider_session_id,channel)
				SELECT identity_id,'codex','codex','embedded','old-session',1 FROM bindings`)
			editResumeFixture(t, store, `INSERT INTO identity_resume_records(identity_id,harness,
				runtime_mode,provider_session_id,channel) SELECT identity_id,'agy','default','retained-agy',0 FROM bindings`)
			editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,
				runtime_pid,runtime_start,created_ms) SELECT 'prior',identity_id,id,'codex','old-session',120,'plain-runtime',100 FROM bindings`)
			handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
			var target *ports.AgyHookTarget
			if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			}); err != nil || target == nil {
				t.Fatalf("plain startup target = %+v: %v", target, err)
			}
			event := ports.AgyStartupObservation{
				Target: *target, Runtime: core.ProcessIncarnation{PID: 125, StartIdentity: "agy-runtime"},
				IncumbentEvidence: ports.RuntimeIncumbentGone, Session: "next-session", ObservedAtMs: 10_000,
			}
			if tc.same {
				event.Runtime = *target.Binding.Session.Runtime
				event.IncumbentEvidence = ports.RuntimeIncumbentUnproved
			}
			editResumeFixture(t, store, tc.mutation)
			before, cursor := agyStartupRows(t, store), roomFixtureCursor(t, store)
			err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveAgyStartup(event)
				if ok {
					t.Error("plain startup admitted despite drift or failure")
				}
				return err
			})
			if tc.writeFailure {
				if err == nil || !strings.Contains(err.Error(), "fixture: selection failed") {
					t.Fatalf("plain startup error = %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			var closed *uint64
			if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='prior'").Scan(&closed); err != nil {
				t.Fatal(err)
			}
			if closed != nil || agyStartupRows(t, store) != before || roomFixtureCursor(t, store) != cursor {
				t.Fatal("refused or rolled-back plain startup changed durable state")
			}
			assertDigestContinuation(t, store, true)
		})
	}
}

func TestAgySessionStartPaneProcessRequiresExactSessionlessPlainRuntime(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, state        string
		plain, key, reused bool
	}{
		{name: "known provider on the exact pane", state: "running", key: true},
		{name: "plain with a provider key", state: "running", plain: true, key: true},
		{name: "reused pane PID", state: "running", plain: true, reused: true},
		{name: "ended plain runtime", state: "ended", plain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			var plain, session *string
			if tc.plain {
				plain = new("sh")
			}
			if tc.key {
				session = new("same-session")
			}
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state=?,last_transition='started',
				runtime_pid=pane_pid,runtime_start_identity=pane_incarnation,plain_program=?,observed_provider_session_id=?`,
				tc.state, plain, session)
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences
				(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
				SELECT identity_id,'agy','agy','default','same-session' FROM bindings`)
			var target *ports.AgyHookTarget
			if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			}); err != nil || target == nil || target.Binding.Session.Runtime == nil {
				t.Fatalf("plain pane target = %+v: %v", target, err)
			}
			candidate := *target.Binding.Session.Runtime
			if tc.reused {
				candidate.StartIdentity = "reused"
			}
			before, cursor := agyStartupRows(t, store), roomFixtureCursor(t, store)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
					Target: *target, Runtime: candidate, Session: "same-session", ObservedAtMs: 10_000,
				})
				requireBindingChange(t, ok, err, false)
				return err
			})
			if agyStartupRows(t, store) != before || roomFixtureCursor(t, store) != cursor {
				t.Fatal("refused pane SessionStart changed durable state")
			}
		})
	}
}

func TestAgyStartRefusalFencesDiagnosticAndNativeHousekeeping(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, state, drift string
		reason             ports.StartRefusalReason
		written, rollback  bool
	}{
		{name: "running changes only diagnostic", state: "running", reason: ports.StartRefusalPreviousLive, written: true},
		{name: "non-running closes capture and continuation", state: "unknown", reason: ports.StartRefusalPreviousUnknown, written: true},
		{name: "capture failure rolls back everything", state: "unknown", reason: ports.StartRefusalPaneProcess, rollback: true},
		{name: "binding drift", state: "running", reason: ports.StartRefusalPreviousLive, drift: "UPDATE bindings SET pane_incarnation='replacement'"},
		{name: "current preferences drift", state: "running", reason: ports.StartRefusalPreviousLive, drift: "UPDATE identity_session_preferences SET channel=1"},
		{name: "retained preferences drift", state: "running", reason: ports.StartRefusalPreviousLive,
			drift: `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
				SELECT identity_id,'codex','embedded','retained' FROM bindings`},
		{name: "invalid reason", state: "running", reason: "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state=?,last_transition='started',
				runtime_pid=123,runtime_start_identity='incumbent',observed_provider_session_id='remembered',
				launch_owner_pid=124,launch_owner_start_identity='owner'`, tc.state)
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,
				remembered_harness,runtime_mode,provider_session_id)
				SELECT identity_id,'agy','agy','default','remembered' FROM bindings`)
			editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,
				runtime_pid,runtime_start,created_ms) SELECT 'prior',identity_id,id,'agy','remembered',123,'incumbent',100 FROM bindings`)
			editResumeFixture(t, store, `INSERT INTO launch_observations(binding_id,preferences_fingerprint,
				owner_pid,owner_start,driver,created_at_ms,expires_at_ms,status)
				SELECT id,?,124,'owner','agy',100,20000,'admitted' FROM bindings`, strings.Repeat("1", 64))
			handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
			var target *ports.AgyHookTarget
			err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			})
			if err != nil || target == nil {
				t.Fatalf("diagnostic target = %+v: %v", target, err)
			}
			if tc.drift != "" {
				editResumeFixture(t, store, tc.drift)
			}
			if tc.rollback {
				editResumeFixture(t, store, `CREATE TRIGGER fail_refusal_capture BEFORE UPDATE ON capture_batches
					BEGIN SELECT RAISE(ABORT,'fixture refusal rollback'); END`)
			}
			before, cursor := agyStartupRows(t, store), roomFixtureCursor(t, store)
			at := uint64(10000)
			var written bool
			err = store.Write(t.Context(), func(tx ports.StoreTx) error {
				var err error
				written, err = tx.Bindings().RecordAgyStartRefusal(ports.AgyStartRefusalObservation{
					Target: *target, Reason: tc.reason, Session: "attempted <&> 世界", ObservedAtMs: at,
				})
				return err
			})
			if written != tc.written || (err != nil) != tc.rollback {
				t.Fatalf("diagnostic write = %t, %v", written, err)
			}
			if tc.written {
				want := target.Binding
				want.Session.StartRefusal = new(`{"driver":"agy","session":"attempted <&> 世界","reason":"` + string(tc.reason) + `","atMs":10000}`)
				if got := currentDigestBinding(t, store); !reflect.DeepEqual(got, want) {
					t.Fatalf("diagnostic binding = %+v, want %+v", got, want)
				}
				var remembered, launch string
				err := store.db.QueryRowContext(t.Context(), `SELECT p.provider_session_id,l.status
					FROM identity_session_preferences p JOIN bindings b ON b.identity_id=p.identity_id
					JOIN launch_observations l ON l.binding_id=b.id`).Scan(&remembered, &launch)
				if err != nil || remembered != "remembered" || launch != "admitted" {
					t.Fatalf("remembered and launch = %q, %q, %v", remembered, launch, err)
				}
			} else if before != agyStartupRows(t, store) || cursor != roomFixtureCursor(t, store) {
				t.Fatal("refused or rolled-back diagnostic changed durable state")
			}
			closePrior := tc.written && tc.state != "running"
			assertDigestContinuation(t, store, !closePrior)
			for _, query := range []string{
				"SELECT closed_ms FROM capture_batches WHERE id='prior'",
				"SELECT confirmed_at_ms FROM focus_checklists WHERE id='" + string(digestTestChecklist) + "'",
			} {
				var stamp *uint64
				err := store.db.QueryRowContext(t.Context(), query).Scan(&stamp)
				if err != nil || closePrior && (stamp == nil || *stamp != at) || !closePrior && stamp != nil {
					t.Fatalf("%s timestamp = %v, %v", query, stamp, err)
				}
			}
		})
	}
}

func TestAgyStopCannotAddAnotherOrdinaryFinalWithoutANewStart(t *testing.T) {
	store, _, input := agyActiveCaptureFixture(t)
	ctx := t.Context()
	input.ObservedAtMs = uint64(time.Now().UnixMilli())
	prepare := func() *core.HookCaptureEvent {
		t.Helper()
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			input.CaptureSelectionFingerprint, err = tx.Bindings().ReadCaptureSelectionFingerprint(input.Expected.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		e, err := store.PrepareHookCapture(ctx, input)
		if err != nil || e == nil || e.Capture == nil {
			t.Fatalf("prepare: %+v %v", e, err)
		}
		return e
	}
	check := func(e *core.HookCaptureEvent, want core.HookCaptureOutcome) {
		t.Helper()
		receipt, err := store.CommitCapture(ctx, *e)
		if err != nil || receipt.Outcome != want {
			t.Fatalf("receipt = %+v, want %s (%v)", receipt, want, err)
		}
	}
	first := prepare()
	input.ObservedAtMs++
	input.Final = &core.HookFinalText{Text: "next", OriginalBytes: 4}
	pending := prepare()
	check(first, core.HookCaptureCommitted)
	check(prepare(), core.HookCaptureNoAdmittedStart)
	check(pending, core.HookCaptureNoAdmittedStart)
	input.Final = first.Capture.Response
	check(prepare(), core.HookCaptureDuplicate)
	var finals string
	if err := store.db.QueryRowContext(ctx, "SELECT group_concat(text) FROM recent_responses").Scan(&finals); err != nil || finals != "first answer" {
		t.Fatalf("finals %q %v", finals, err)
	}
}
