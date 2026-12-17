package storage

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native commit_session (provider_hook_command.rs:2360-2430) with launch
// None and fenced preferences, and record_start_refusal (:2150-2190) under
// the same fence.
func TestCommitIndependentSessionFencesStartTurnoverAndRefusal(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverCodex)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	commit := func(event ports.IndependentSessionCommit, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().CommitIndependentSession(event)
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	state := before.PriorBinding.Session
	started, ok := state.ProposeCodex(adoption.Runtime, adoption.ProviderSession, core.LaunchTransitionStarted, true)
	if !ok {
		t.Fatal("no Started proposal")
	}
	event := ports.IndependentSessionCommit{Expected: *before.PriorBinding, Fence: before.Fence, Next: started,
		Driver: core.DriverCodex, Mode: core.ResumeRuntimeEmbedded, ProviderSession: adoption.ProviderSession, ObservedAtMs: 2700}

	// Each fence and validation refuses with no write.
	for name, edit := range map[string]func(*ports.IndependentSessionCommit){
		"preferences fence": func(e *ports.IndependentSessionCommit) { e.Fence.Digest[0]++ },
		"binding":           func(e *ports.IndependentSessionCommit) { e.Expected.PanePID++ },
		"stored state":      func(e *ports.IndependentSessionCommit) { e.Expected.Session.RuntimeState = "unknown" },
		"mode":              func(e *ports.IndependentSessionCommit) { e.Mode = core.ResumeRuntimeDefault },
		"session":           func(e *ports.IndependentSessionCommit) { e.ProviderSession = "other" },
	} {
		wrong := event
		edit(&wrong)
		commit(wrong, false)
		if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(before, after) {
			t.Fatalf("%s mismatch wrote: %+v", name, after)
		}
	}

	// A recorded start refusal is diagnostic only, under the same fence.
	reason := ports.StartRefusalPreviousLive
	refusal := ports.IndependentSessionCommit{Expected: event.Expected, Fence: event.Fence, Driver: core.DriverCodex,
		ProviderSession: adoption.ProviderSession, Refusal: &reason, ObservedAtMs: 2650}
	stale := refusal
	stale.Fence.Digest[0]++
	commit(stale, false)
	commit(refusal, true)
	refused := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if refused.PriorBinding.Session.StartRefusal == nil || refused.Fence != before.Fence ||
		!reflect.DeepEqual(refused.Selected, before.Selected) {
		t.Fatalf("refusal = %+v", refused)
	}
	expectedRefusal := before.PriorBinding.Session
	expectedRefusal.StartRefusal = refused.PriorBinding.Session.StartRefusal
	if !reflect.DeepEqual(refused.PriorBinding.Session, expectedRefusal) {
		t.Fatalf("refusal changed the session beyond its diagnostic: %+v", refused.PriorBinding.Session)
	}

	// Started clears the refusal and remembers the session.
	event.Expected = *refused.PriorBinding
	commit(event, true)
	after := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if after.PriorBinding.Session.StartRefusal != nil || after.Selected == nil || after.Selected.Driver != core.DriverCodex ||
		after.Selected.ProviderSession != adoption.ProviderSession || after.Selected.Mode != core.ResumeRuntimeEmbedded ||
		after.PriorBinding.Session.LastTransition == nil || *after.PriorBinding.Session.LastTransition != "started" {
		t.Fatalf("started = %+v", after)
	}

	// Compaction records a transition without replacing the observed key.
	session := adoption.ProviderSession
	compacted, ok := after.PriorBinding.Session.Transition(adoption.Runtime, &session, core.LaunchTransitionCompacted, nil)
	if !ok {
		t.Fatal("no Compacted proposal")
	}
	compact := event
	compact.Expected, compact.Fence, compact.Next = *after.PriorBinding, after.Fence, compacted
	wrongKey := compact
	wrongKey.Next.Runtime = &core.ProcessIncarnation{PID: adoption.Runtime.PID, StartIdentity: "reused-pid"}
	commit(wrongKey, false)
	if current := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(current, after) {
		t.Fatal("compaction for another incarnation wrote")
	}
	commit(compact, true)
	wantBinding := *after.PriorBinding
	wantBinding.Session = compacted
	after = resumeFixtureSnapshot(t, store, binding.IdentityID)
	if !reflect.DeepEqual(after.PriorBinding, &wantBinding) {
		t.Fatalf("compaction changed the binding beyond its transition: %+v", after.PriorBinding)
	}

	// A Codex same-runtime thread change is a Resumed turnover.
	const next = "019a0000-0000-7000-8000-0000000000aa"
	resumed, ok := after.PriorBinding.Session.ProposeCodex(adoption.Runtime, next, core.LaunchTransitionResumed, true)
	if !ok {
		t.Fatal("no Resumed proposal")
	}
	turnover := ports.IndependentSessionCommit{Expected: *after.PriorBinding, Fence: after.Fence, Next: resumed,
		Driver: core.DriverCodex, Mode: core.ResumeRuntimeEmbedded, ProviderSession: next, ObservedAtMs: 2800}
	commit(turnover, true)
	turned := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if session := turned.PriorBinding.Session; session.ProviderSessionID == nil || *session.ProviderSessionID != next ||
		session.LastTransition == nil || *session.LastTransition != "resumed" || session.RuntimeState != "running" ||
		turned.Selected == nil || turned.Selected.ProviderSession != next {
		t.Fatalf("turnover = %+v", turned)
	}
	commit(turnover, false) // the replaced state no longer matches

	// Native can_admit's Unknown fence: only the exact row with the same
	// recorded process and launch owner; running becomes unknown.
	fence := func(expected core.Binding) *core.Binding {
		t.Helper()
		var got *core.Binding
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			var err error
			got, err = tx.Bindings().FenceUnconfirmedRuntime(expected)
			return err
		})
		return got
	}
	other := *turned.PriorBinding
	other.Session.Runtime = &core.ProcessIncarnation{PID: 9, StartIdentity: "other"}
	if got := fence(other); got != nil {
		t.Fatalf("another recorded process fenced %+v", got)
	}
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(after.PriorBinding, turned.PriorBinding) {
		t.Fatal("a refused fence wrote")
	}
	fenced := fence(*turned.PriorBinding)
	want := *turned.PriorBinding
	want.Session.RuntimeState = "unknown"
	if fenced == nil || !reflect.DeepEqual(*fenced, want) {
		t.Fatalf("fenced = %+v", fenced)
	}
	if again := fence(*fenced); again == nil || !reflect.DeepEqual(*again, want) {
		t.Fatalf("an unknown row is kept as it is: %+v", again)
	}
}

func TestCommitIndependentSessionFencesSharedCodexLifecycle(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	const thread = "shared-thread"
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='unknown',last_transition='ended',
		runtime_pid=42,runtime_start_identity='ps-v1:old',observed_provider_session_id=? WHERE id=?`, thread, binding.ID)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
		VALUES(?,'codex','codex','embedded',?,1,'{"model":"gpt-5"}')`, binding.IdentityID, thread)
	current := resumeFixtureSnapshot(t, store, binding.IdentityID)
	server := core.ProcessIncarnation{PID: 43, StartIdentity: "ps-v1:shared"}
	resumed, ok := current.PriorBinding.Session.Admit(server, new(thread), core.LaunchTransitionResumed)
	if !ok {
		t.Fatal("no shared Resume proposal")
	}
	event := ports.IndependentSessionCommit{Expected: *current.PriorBinding, Fence: current.Fence,
		Next: resumed, Driver: core.DriverCodex, Mode: core.ResumeRuntimeShared, ProviderSession: thread, ObservedAtMs: 2700}
	commit := func(event ports.IndependentSessionCommit, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().CommitIndependentSession(event)
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	wrong := event
	wrong.ProviderSession, wrong.Next.ProviderSessionID = "other", new("other")
	commit(wrong, false)
	wrong = event
	wrong.Next.LastTransition = new(string(core.LaunchTransitionCleared))
	commit(wrong, false)
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(current, after) {
		t.Fatal("a refused shared Resume wrote")
	}
	// The preference fence includes the observed mode even though native's
	// shared proposal accepts both modes on the exact thread.
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='shared' WHERE identity_id=?", binding.IdentityID)
	drift := resumeFixtureSnapshot(t, store, binding.IdentityID)
	commit(event, false)
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(after, drift) {
		t.Fatal("a stale shared Resume changed the binding or preferences")
	}
	event.Fence = drift.Fence
	commit(event, true)
	current = resumeFixtureSnapshot(t, store, binding.IdentityID)
	if !reflect.DeepEqual(current.PriorBinding.Session, resumed) || current.Selected == nil ||
		current.Selected.Mode != core.ResumeRuntimeShared || current.Selected.State == nil ||
		current.Selected.State.JSON != `{"model":"gpt-5"}` {
		t.Fatalf("shared Resume = %+v, preference = %+v", current.PriorBinding.Session, current.Selected)
	}
	sharedPreference := current.Selected
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='embedded' WHERE identity_id=?", binding.IdentityID)
	current = resumeFixtureSnapshot(t, store, binding.IdentityID)
	event.Expected, event.Fence = *current.PriorBinding, current.Fence
	event.Next, ok = resumed.Transition(server, new(thread), core.LaunchTransitionCompacted, nil)
	if !ok {
		t.Fatal("no shared Compact proposal")
	}
	wrong = event
	wrong.Next.Runtime = &core.ProcessIncarnation{PID: 44, StartIdentity: "ps-v1:other"}
	commit(wrong, false)
	commit(event, true)
	after := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if !reflect.DeepEqual(after.PriorBinding.Session, event.Next) || !reflect.DeepEqual(after.Selected, sharedPreference) {
		t.Fatalf("shared Compact = %+v, preference = %+v", after.PriorBinding.Session, after.Selected)
	}

	stale := event
	stale.Next = resumed
	commit(stale, false)
	event.Expected, event.Fence, event.Next = *after.PriorBinding, after.Fence, resumed
	// The CLI proves Gone for moves even when the old mode says shared.
	// The private pair checks live and stopped incumbents for that route.
	wrong = event
	wrong.ProviderSession, wrong.Next.ProviderSessionID = "other", new("other")
	commit(wrong, false)
	commit(event, true)
	sameProcess := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if !reflect.DeepEqual(sameProcess.PriorBinding.Session, resumed) || !reflect.DeepEqual(sameProcess.Selected, after.Selected) {
		t.Fatalf("same-process shared Resume = %+v, preference = %+v", sameProcess.PriorBinding.Session, sameProcess.Selected)
	}

	editResumeFixture(t, store, "UPDATE bindings SET runtime_state='ended', last_transition='ended' WHERE id=?", binding.ID)
	ended := resumeFixtureSnapshot(t, store, binding.IdentityID)
	event.Expected, event.Fence = *ended.PriorBinding, ended.Fence
	commit(event, false)
	for _, transition := range []core.LaunchTransition{core.LaunchTransitionStarted, core.LaunchTransitionCleared, core.LaunchTransitionForked} {
		event.Next.LastTransition = new(string(transition))
		commit(event, false)
	}
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(after, ended) {
		t.Fatal("a forged shared start changed the ended binding")
	}

	editResumeFixture(t, store, "UPDATE bindings SET runtime_state='unknown', last_transition='ended' WHERE id=?", binding.ID)
	current = resumeFixtureSnapshot(t, store, binding.IdentityID)
	for _, transition := range []core.LaunchTransition{core.LaunchTransitionCleared, core.LaunchTransitionStarted, core.LaunchTransitionForked} {
		event.Expected, event.Fence, event.Next = *current.PriorBinding, current.Fence, resumed
		event.Next.LastTransition = new(string(transition))
		commit(event, true)
		next := resumeFixtureSnapshot(t, store, binding.IdentityID)
		if !reflect.DeepEqual(next.PriorBinding.Session, event.Next) || !reflect.DeepEqual(next.Selected, current.Selected) {
			t.Fatalf("shared %s = %+v, preference = %+v", transition, next.PriorBinding.Session, next.Selected)
		}
		current = next
	}
}

func TestCommitIndependentSessionKeepsRunningCodexTransitionModel(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverCodex)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state_version=1,
		driver_state='{"model":"fixture-model"}' WHERE identity_id=?`, binding.IdentityID)
	commit := func(event ports.IndependentSessionCommit, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().CommitIndependentSession(event)
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	for index, row := range []struct {
		transition core.LaunchTransition
		thread     string
	}{
		{core.LaunchTransitionCleared, "clear-successor"},
		{core.LaunchTransitionResumed, "resume-successor"},
		{core.LaunchTransitionForked, "resume-successor"},
	} {
		before := resumeFixtureSnapshot(t, store, binding.IdentityID)
		next, ok := before.PriorBinding.Session.ProposeCodex(adoption.Runtime, row.thread, row.transition, true)
		if !ok {
			t.Fatalf("no %s proposal for the exact running key", row.transition)
		}
		event := ports.IndependentSessionCommit{Expected: *before.PriorBinding, Fence: before.Fence, Next: next,
			Driver: core.DriverCodex, Mode: core.ResumeRuntimeEmbedded, ProviderSession: row.thread,
			ObservedAtMs: 3000 + uint64(index)}
		stale := event
		stale.Fence.Digest[0]++
		commit(stale, false)
		if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(after, before) {
			t.Fatalf("stale %s changed snapshot: %+v", row.transition, after)
		}
		commit(event, true)
		after := resumeFixtureSnapshot(t, store, binding.IdentityID)
		if !reflect.DeepEqual(after.PriorBinding.Session, next) || after.Selected == nil ||
			after.Selected.ProviderSession != row.thread || after.Selected.State == nil ||
			after.Selected.State.Version != 1 || after.Selected.State.JSON != `{"model":"fixture-model"}` {
			t.Fatalf("%s did not keep the exact key proposal and model: %+v", row.transition, after)
		}
	}
}

func TestCommitIndependentSessionResumedRetainsSameHarnessModel(t *testing.T) {
	for _, name := range []string{"keyless", "same process after end"} {
		t.Run(name, func(t *testing.T) {
			parallelStorageFixture(t)
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			runtime := core.ProcessIncarnation{PID: 43, StartIdentity: "ps-v1:caller"}
			if name != "keyless" {
				editResumeFixture(t, store, `UPDATE bindings SET runtime_state='unknown',last_transition='ended',
					runtime_pid=?,runtime_start_identity=?,observed_provider_session_id='old' WHERE id=?`,
					runtime.PID, runtime.StartIdentity, binding.ID)
			}
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences
				(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
				VALUES(?,'codex','codex','embedded','old',1,'{"model":"gpt-5"}')`, binding.IdentityID)
			current := resumeFixtureSnapshot(t, store, binding.IdentityID)
			next, ok := current.PriorBinding.Session.Admit(runtime, new("next"), core.LaunchTransitionResumed)
			if !ok {
				t.Fatal("no independent Resume proposal")
			}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{
					Expected: *current.PriorBinding, Fence: current.Fence, Next: next, Driver: core.DriverCodex,
					Mode: core.ResumeRuntimeEmbedded, ProviderSession: "next", ObservedAtMs: 2700})
				requireBindingChange(t, ok, err, true)
				return nil
			})
			after := resumeFixtureSnapshot(t, store, binding.IdentityID)
			if !reflect.DeepEqual(after.PriorBinding.Session, next) || after.Selected == nil ||
				after.Selected.ProviderSession != "next" || after.Selected.State == nil ||
				after.Selected.State.JSON != `{"model":"gpt-5"}` {
				t.Fatalf("resumed = %+v, preference = %+v", after.PriorBinding.Session, after.Selected)
			}
		})
	}
}

// Native SessionPreferences::remember retains the previous same-harness
// document across threads. The ownerless after_start keeps its model but
// records a new observation only when the startup supplies one.
func TestCommitIndependentSessionKeylessStartedRetainsOnlySameHarnessModel(t *testing.T) {
	const valid = `{"model":"old-model","observed":{"model":"old-model","observedAtMs":1400}}`
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		mode, other, otherMode := core.ResumeRuntimeDefault, core.DriverCodex, core.ResumeRuntimeEmbedded
		if driver == core.DriverCodex {
			mode, other, otherMode = core.ResumeRuntimeEmbedded, core.DriverClaude, core.ResumeRuntimeDefault
		}
		for _, row := range []struct {
			name        string
			priorDriver core.DriverName
			priorMode   core.ResumeRuntimeMode
			previous    string
			reported    *string
			want        *core.ResumeDriverState
		}{
			{"unreported", driver, mode, valid, nil, &core.ResumeDriverState{Version: 1, JSON: `{"model":"old-model"}`}},
			{"reported", driver, mode, valid, new("new-model"), &core.ResumeDriverState{Version: 5,
				JSON: `{"model":"new-model","observed":{"model":"new-model","observedAtMs":2700}}`}},
			{"unreadable", driver, mode, `{"model":"old-model"}`, nil, nil},
			{"foreign harness", other, otherMode, valid, nil, nil},
		} {
			t.Run(string(driver)+"/"+row.name, func(t *testing.T) {
				parallelStorageFixture(t)
				store := bindingFixture(t)
				binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
				editResumeFixture(t, store, `INSERT INTO identity_session_preferences
					(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
					VALUES(?,?,?,?, 'old',5,?)`, binding.IdentityID, row.priorDriver, row.priorDriver, row.priorMode, row.previous)
				before := resumeFixtureSnapshot(t, store, binding.IdentityID)
				process := core.ProcessIncarnation{PID: 43, StartIdentity: "ps-v1:caller"}
				next, ok := before.PriorBinding.Session.Admit(process, new("next"), core.LaunchTransitionStarted)
				if !ok {
					t.Fatal("no keyless Started proposal")
				}
				event := ports.IndependentSessionCommit{
					Expected: *before.PriorBinding, Fence: before.Fence, Next: next, Driver: driver,
					Mode: mode, ProviderSession: "next", Model: row.reported, ObservedAtMs: 2700,
				}
				stale := event
				stale.Fence.Digest[0]++
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().CommitIndependentSession(stale)
					requireBindingChange(t, ok, err, false)
					return nil
				})
				if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(after, before) {
					t.Fatal("a stale keyless start changed the binding or preferences")
				}
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().CommitIndependentSession(event)
					requireBindingChange(t, ok, err, true)
					return nil
				})
				after := resumeFixtureSnapshot(t, store, binding.IdentityID)
				if !reflect.DeepEqual(after.PriorBinding.Session, next) || after.Selected == nil ||
					after.Selected.Driver != driver || after.Selected.Mode != mode || after.Selected.ProviderSession != "next" ||
					!reflect.DeepEqual(after.Selected.State, row.want) {
					t.Fatalf("Started = %+v, preference = %+v, want state %+v", after.PriorBinding.Session, after.Selected, row.want)
				}
			})
		}
	}
}

func TestIndependentCompactionPreservesCountersAndTurn(t *testing.T) {
	const model = `"model":"gpt-5"`
	const activity = `"activity":{"session":"sess","pid":42,"start":"birth","state":"idle","turn":null,"sinceMs":1,"lastActivityMs":2}`
	const consumption = `"consumption":{"value":{"inputTokens":3,"outputTokens":2,"cachedInputTokens":1,"epoch":"a0be3c52-44c8-44e5-922b-44a0201a9715","sequence":1,"observedAtMs":2,"complete":true,"gap":false}}`
	before := &core.ResumeDriverState{Version: 5, JSON: `{` + model + `,` + activity + `,` +
		`"usage":{"tokens":1,"observedAtMs":2},"observed":{"model":"gpt-5","observedAtMs":1},` + consumption + `}`}
	got, version, err := independentCompactionDocument(before, ports.IndependentSessionCommit{ObservedAtMs: 3})
	want := `{` + model + `,` + activity + `,` + consumption + `}`
	if err != nil || got == nil || *got != want || version == nil || *version != 4 {
		t.Fatalf("compacted document = %v version %v error %v; want %s version 4", got, version, err, want)
	}
	if got, version, err = independentCompactionDocument(nil, ports.IndependentSessionCommit{}); got != nil || version != nil || err != nil {
		t.Fatalf("absent prior state produced a document: %v %v %v", got, version, err)
	}
}

// Native refused_start (provider_hook_command.rs:2097-2106) and admit: Claude
// starting in a plain program's own process is admitted; the same commit
// clears the plain program, keeps that process's launch owner, remembers the
// session with its reported model and ties the owner's launch preset to it.
func TestCommitIndependentSessionReplacesAPlainProgramInItsProcess(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', last_transition='started',
		runtime_pid=77, runtime_start_identity='ps-v1:child', launch_owner_pid=41,
		launch_owner_start_identity='ps-v1:owner', plain_program='claude_mini' WHERE id=?`, bindingID1)
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "ps-v1:owner"}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().RecordLaunchPreset(binding.IdentityID, &ports.LaunchPresetCapture{
			Executable: "/w/claude_mini", Model: new("opus"), Binding: bindingID1, Owner: owner}, false)
		return err
	})
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	runtime := core.ProcessIncarnation{PID: 77, StartIdentity: "ps-v1:child"}
	const session = "55555555-5555-4555-8555-555555555555"
	commit := func(next core.BindingSessionState, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{Expected: *before.PriorBinding,
				Fence: before.Fence, Next: next, Driver: core.DriverClaude, Mode: core.ResumeRuntimeDefault,
				ProviderSession: session, Model: new("sonnet"), ObservedAtMs: 2700})
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	// Another process, or a dropped owner, is not this replacement.
	other := core.ProcessIncarnation{PID: 78, StartIdentity: "ps-v1:other"}
	if next, ok := before.PriorBinding.Session.Admit(other, new(session), core.LaunchTransitionStarted); ok {
		commit(next, false)
	}
	adopted, ok := before.PriorBinding.Session.Admit(runtime, new(session), core.LaunchTransitionStarted)
	if !ok || adopted.LaunchOwner == nil || *adopted.LaunchOwner != owner {
		t.Fatalf("admit = %+v %t", adopted, ok)
	}
	ownerless := adopted
	ownerless.LaunchOwner = nil
	commit(ownerless, false)
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused replacement wrote: %+v", after)
	}
	commit(adopted, true)
	after := resumeFixtureSnapshot(t, store, binding.IdentityID)
	state := after.PriorBinding.Session
	// The kept owner takes the launch state (provider_hook_command.rs:2420-2424):
	// startup idle is suppressed for the new exact session and runtime.
	if after.Selected == nil || after.Selected.State == nil ||
		!strings.Contains(after.Selected.State.JSON, `"noStartupIdle":{"session":"`+session+`","pid":77,"start":"ps-v1:child"}`) {
		t.Fatalf("remembered state = %+v", after.Selected)
	}
	if state.PlainProgram != nil || state.LaunchOwner == nil || *state.LaunchOwner != owner ||
		state.ProviderSessionID == nil || *state.ProviderSessionID != session ||
		after.Selected == nil || after.Selected.Driver != core.DriverClaude || after.Selected.ProviderSession != session {
		t.Fatalf("replaced = %+v selected %+v", state, after.Selected)
	}
	// The CLI associates the owner's preset in its own step after the commit.
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		return tx.Bindings().AssociateAdmittedLaunchPreset(*after.PriorBinding, owner, nil)
	})
	var preset string
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		metadata, err := tx.Identities().ReadMetadata(binding.IdentityID)
		preset = metadata["resume.launch"]
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preset, `"model":"sonnet"`) || !strings.Contains(preset, `"harness":"claude","session":"`+session+`"`) {
		t.Fatalf("preset = %s", preset)
	}
}

// A provider started by hand after a launch finished in its pane is admitted
// as another process (binding/session.rs admit): the same CAS drops the
// launch owner, fenced on it. A start refusal on that binding is recorded as
// for any other (record_start_refusal).
func TestCommitIndependentSessionReplacesAFinishedLaunchsProcess(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	const old = "44444444-4444-4444-8444-444444444444"
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='ended', last_transition='ended',
		runtime_pid=77, runtime_start_identity='ps-v1:child', observed_provider_session_id='`+old+`',
		launch_owner_pid=41, launch_owner_start_identity='ps-v1:owner' WHERE id=?`, bindingID1)
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	launched := core.ProcessIncarnation{PID: 77, StartIdentity: "ps-v1:child"}
	hand := core.ProcessIncarnation{PID: 78, StartIdentity: "ps-v1:hand"}
	const session = "55555555-5555-4555-8555-555555555555"
	commit := func(expected core.Binding, next core.BindingSessionState, refusal *ports.StartRefusalReason, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{Expected: expected,
				Fence: before.Fence, Next: next, Driver: core.DriverClaude, Mode: core.ResumeRuntimeDefault,
				ProviderSession: session, Refusal: refusal, ObservedAtMs: 2700})
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	replaced, ok := before.PriorBinding.Session.Admit(hand, new(session), core.LaunchTransitionStarted)
	if !ok || replaced.LaunchOwner != nil {
		t.Fatalf("admit = %+v %t", replaced, ok)
	}
	// The launch's own process, a kept owner or another owner is not this replacement.
	same := replaced
	same.Runtime = &launched
	kept := replaced
	kept.LaunchOwner = before.PriorBinding.Session.LaunchOwner
	moved := *before.PriorBinding
	moved.Session.LaunchOwner = &core.ProcessIncarnation{PID: 42, StartIdentity: "ps-v1:owner"}
	commit(*before.PriorBinding, same, nil, false)
	commit(*before.PriorBinding, kept, nil, false)
	commit(moved, replaced, nil, false)
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused replacement wrote: %+v", after)
	}

	reason := ports.StartRefusalPreviousLive
	commit(*before.PriorBinding, core.BindingSessionState{}, &reason, true)
	refused := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if refused.PriorBinding.Session.StartRefusal == nil || refused.PriorBinding.Session.LaunchOwner == nil {
		t.Fatalf("refusal = %+v", refused.PriorBinding.Session)
	}

	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{Expected: *refused.PriorBinding,
			Fence: refused.Fence, Next: replaced, Driver: core.DriverClaude, Mode: core.ResumeRuntimeDefault,
			ProviderSession: session, ObservedAtMs: 2800})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	after := resumeFixtureSnapshot(t, store, binding.IdentityID)
	state := after.PriorBinding.Session
	if state.LaunchOwner != nil || state.StartRefusal != nil || state.RuntimeState != "running" ||
		state.LastTransition == nil || *state.LastTransition != "started" || state.Runtime == nil || *state.Runtime != hand ||
		state.ProviderSessionID == nil || *state.ProviderSessionID != session ||
		after.Selected == nil || after.Selected.Driver != core.DriverClaude || after.Selected.ProviderSession != session {
		t.Fatalf("replaced = %+v selected %+v", state, after.Selected)
	}
}

// A start hook can race a plain launch's foreground admission
// (run_command/run.rs:941-952): the hook adopts the unkeyed binding first,
// then admit_foreground keeps that hook key on the same child (channel.rs
// admitted_key), adds the owner and the plain program, and the launch's
// preset takes the session.
func TestPlainLaunchAdmissionKeepsAStartThatRacedItLikeNative(t *testing.T) {
	for _, outcome := range []ports.PlainOutcome{ports.PlainRunning, ports.PlainExited} {
		t.Run(map[ports.PlainOutcome]string{ports.PlainRunning: "running", ports.PlainExited: "exited"}[outcome], func(t *testing.T) {
			plainLaunchKeepsARacedStart(t, outcome)
		})
	}
}

func plainLaunchKeepsARacedStart(t *testing.T, outcome ports.PlainOutcome) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "ps-v1:owner"}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().RecordLaunchPreset(binding.IdentityID, &ports.LaunchPresetCapture{
			Executable: "/w/claude_mini", Model: new("opus"), Binding: bindingID1, Owner: owner}, false)
		return err
	})
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	claimed := *before.PriorBinding
	child := core.ProcessIncarnation{PID: 77, StartIdentity: "ps-v1:child"}
	const session = "55555555-5555-4555-8555-555555555555"
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(ports.InitialSessionAdoption{Expected: claimed, Fence: before.Fence,
			Runtime: child, Driver: core.DriverClaude, ProviderSession: session, ObservedAtMs: 2700})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	// The hook's run has an open capture and a Stop continuation.
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		SELECT 'open',identity_id,id,'claude','`+session+`',77,'ps-v1:child',2750 FROM bindings`)
	handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
	program := "claude_mini"
	var admitted *core.Binding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{Expected: claimed, Owner: owner, Runtime: child,
			PlainProgram: &program, Outcome: outcome, ObservedAtMs: 2800})
		if err != nil {
			return err
		}
		return tx.Bindings().AssociateAdmittedLaunchPreset(claimed, owner, admitted)
	})
	if admitted == nil {
		t.Fatal("the foreground admission refused the hook-keyed child")
	}
	state := admitted.Session
	if state.Runtime == nil || *state.Runtime != child || state.ProviderSessionID == nil || *state.ProviderSessionID != session ||
		state.LaunchOwner == nil || *state.LaunchOwner != owner || state.PlainProgram == nil || *state.PlainProgram != program {
		t.Fatalf("admitted = %+v", state)
	}
	// Native set_session_state and the binding writer: the same run keeps its
	// continuation and capture while running; a terminal state ends both.
	running := outcome == ports.PlainRunning
	if want := map[bool]string{true: "running", false: "ended"}[running]; state.RuntimeState != want {
		t.Fatalf("state = %s, want %s", state.RuntimeState, want)
	}
	assertDigestContinuation(t, store, running)
	var closed *uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil ||
		(closed == nil) != running {
		t.Fatalf("capture closed = %v, %v (running %t)", closed, err, running)
	}
	if !running {
		return
	}
	var preset string
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		metadata, err := tx.Identities().ReadMetadata(binding.IdentityID)
		preset = metadata["resume.launch"]
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preset, `"harness":"claude","session":"`+session+`"`) {
		t.Fatalf("preset = %s", preset)
	}
}

// driver_state.rs:386-418: unreadable prior activity of the same remembered
// session counts as absent; the owned start still records itself and
// suppresses startup idle for its exact session and runtime.
func TestCommitIndependentSessionTreatsUnreadablePriorActivityAsAbsent(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	const session = "55555555-5555-4555-8555-555555555555"
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', last_transition='started',
		runtime_pid=77, runtime_start_identity='ps-v1:child', launch_owner_pid=41,
		launch_owner_start_identity='ps-v1:owner', plain_program='claude_mini' WHERE id=?`, bindingID1)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
		VALUES(?,'claude','claude','default',?,3,'{"activity":7}')`, bindingOwnerID, session)
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	runtime := core.ProcessIncarnation{PID: 77, StartIdentity: "ps-v1:child"}
	adopted, ok := before.PriorBinding.Session.Admit(runtime, new(session), core.LaunchTransitionStarted)
	if !ok {
		t.Fatal("no admission")
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{Expected: *before.PriorBinding,
			Fence: before.Fence, Next: adopted, Driver: core.DriverClaude, Mode: core.ResumeRuntimeDefault,
			ProviderSession: session, Model: new("sonnet"), ObservedAtMs: 2700})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	after := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if after.Selected == nil || after.Selected.State == nil || strings.Contains(after.Selected.State.JSON, `"activity"`) ||
		!strings.Contains(after.Selected.State.JSON, `"noStartupIdle":{"session":"`+session+`","pid":77,"start":"ps-v1:child"}`) {
		t.Fatalf("remembered state = %+v", after.Selected)
	}
}
