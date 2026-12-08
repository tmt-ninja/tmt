package storage

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// The writers of an independent Claude or Codex hook serve a tmux pane and an
// approved external host's pane; the built-in PTY host keeps its launched
// paths. An approved external binding can lack a recorded pane start.
func TestIndependentHookHostIsTmuxOrAnExternalPane(t *testing.T) {
	start := "pane-start"
	for _, row := range []struct {
		name        string
		host        string
		incarnation *string
		want        bool
	}{
		{"tmux", "tmux", &start, true},
		{"tmux without an incarnation", "tmux", nil, true},
		{"external host pane", "herdr", &start, true},
		{"external host without a pane incarnation", "herdr", nil, true},
		{"built-in PTY", "pty", &start, false},
		{"no host", "", &start, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			binding := core.Binding{Server: core.ServerEvidence{Host: row.host}, PaneIncarnation: row.incarnation}
			if got := independentHookHost(&binding); got != row.want {
				t.Fatalf("independentHookHost = %t, want %t", got, row.want)
			}
		})
	}
}

// A verified caller can compact a legacy external row without a stored pane
// incarnation. Native's optional-start check leaves the PID and marker to
// establish ownership (binding/observation.rs:61–76), then commit_session
// fences the original binding and preferences (provider_hook_command.rs:2384–2416).
func TestIndependentCompactKeepsLegacyExternalBinding(t *testing.T) {
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		for _, row := range []struct {
			name, host string
			wrongKey   bool
			commits    bool
		}{
			{name: "legacy external", host: "herdr", commits: true},
			{name: "different runtime", host: "herdr", wrongKey: true},
			{name: "built-in PTY", host: "pty"},
		} {
			t.Run(string(driver)+"/"+row.name, func(t *testing.T) {
				parallelStorageFixture(t)
				store := bindingFixture(t)
				binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
				adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), driver)
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().AdoptInitialSession(adoption)
					requireBindingChange(t, ok, err, true)
					return nil
				})
				editResumeFixture(t, store, "UPDATE bindings SET transport=?, pane_incarnation=NULL WHERE id=?", row.host, binding.ID)
				editResumeFixture(t, store, `UPDATE identity_session_preferences SET preferred_harness=?, driver_state_version=1,
					driver_state='{"model":"fixture-model"}' WHERE identity_id=?`, driver, binding.IdentityID)
				before := resumeFixtureSnapshot(t, store, binding.IdentityID)
				want := *before.PriorBinding
				var ok bool
				want.Session, ok = want.Session.Transition(adoption.Runtime, &adoption.ProviderSession, core.LaunchTransitionCompacted, nil)
				if !ok {
					t.Fatal("could not propose Compact on the exact fixture key")
				}
				next := want.Session
				if row.wrongKey {
					next.Runtime = &core.ProcessIncarnation{PID: adoption.Runtime.PID, StartIdentity: "reused-pid"}
				}
				event := ports.IndependentSessionCommit{
					Expected: *before.PriorBinding, Fence: before.Fence, Next: next, Driver: driver,
					Mode: before.Selected.Mode, ProviderSession: adoption.ProviderSession, ObservedAtMs: 2700,
				}
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().CommitIndependentSession(event)
					requireBindingChange(t, ok, err, row.commits)
					return nil
				})
				after := resumeFixtureSnapshot(t, store, binding.IdentityID)
				if !row.commits {
					want = *before.PriorBinding
				}
				if !reflect.DeepEqual(after.PriorBinding, &want) || !reflect.DeepEqual(after.Selected, before.Selected) {
					t.Fatalf("Compact binding = %+v, preference = %+v, want binding %+v and preference %+v",
						after.PriorBinding, after.Selected, want, before.Selected)
				}
			})
		}
	}
}

// A Stop from an independent Claude on an external host's pane is prepared
// like one on tmux, with the same PID-reuse fence: the provider may be the
// pane's own process (after an exec) only with the pane's start identity.
func TestIndependentClaudeStopOnAnExternalPaneKeepsThePIDReuseFence(t *testing.T) {
	parallelStorageFixture(t)
	for _, row := range []struct {
		name     string
		sameTime bool
		prepared bool
	}{
		{"pane process with the pane's start", true, true},
		{"pane PID with another start", false, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			ctx := t.Context()
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			editResumeFixture(t, store, "UPDATE bindings SET transport='herdr'")
			adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverClaude)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().AdoptInitialSession(adoption)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			start := adoption.Runtime.StartIdentity
			if !row.sameTime {
				start = "another-start"
			}
			if _, err := store.db.ExecContext(ctx, "UPDATE bindings SET pane_pid=?, pane_incarnation=?",
				adoption.Runtime.PID, start); err != nil {
				t.Fatal(err)
			}
			binding = *resumeFixtureSnapshot(t, store, binding.IdentityID).PriorBinding
			if binding.Server.Host != "herdr" || binding.PanePID != adoption.Runtime.PID {
				t.Fatalf("fixture is not an external pane running the provider: %+v", binding)
			}
			now := uint64(time.Now().UnixMilli())
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveDigestPrompt(ports.DigestPromptObservation{Expected: binding,
					Runtime: adoption.Runtime, ProviderSession: adoption.ProviderSession, ObservedAtMs: now})
				requireBindingChange(t, ok, err, true)
				return nil
			})
			var fingerprint string
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				fingerprint, err = tx.Bindings().ReadCaptureSelectionFingerprint(binding.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			event, err := store.PrepareHookCapture(ctx, ports.HookCapturePreparation{Expected: binding, Runtime: adoption.Runtime,
				Driver: core.DriverClaude, ProviderSession: adoption.ProviderSession, CaptureSelectionFingerprint: fingerprint,
				ObservedAtMs: now + 2, Final: &core.HookFinalText{Text: "answer", OriginalBytes: 6}})
			if err != nil || (event != nil) != row.prepared {
				t.Fatalf("prepared = %+v (%v), want prepared %t", event, err, row.prepared)
			}
		})
	}
}

// A direct capture of an independent Stop leaves its wake turn open when a
// usage follow-up will measure it on the recorded batch, and closes it
// unmeasured otherwise, as native does only without usage
// (provider_hook_command.rs:593-602).
func TestIndependentDirectCaptureLeavesTheWakeTurnToItsUsageFollowUp(t *testing.T) {
	parallelStorageFixture(t)
	for _, usage := range []bool{true, false} {
		t.Run(map[bool]string{true: "usage follow-up", false: "no follow-up"}[usage], func(t *testing.T) {
			ctx := t.Context()
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverClaude)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().AdoptInitialSession(adoption)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			binding = *resumeFixtureSnapshot(t, store, binding.IdentityID).PriorBinding
			now := uint64(time.Now().UnixMilli())
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveDigestPrompt(ports.DigestPromptObservation{Expected: binding,
					Runtime: adoption.Runtime, ProviderSession: adoption.ProviderSession, ObservedAtMs: now})
				requireBindingChange(t, ok, err, true)
				return nil
			})
			if _, err := store.db.ExecContext(ctx, `INSERT INTO wake_turns(identity_id,started_ms) VALUES(?,?)
				ON CONFLICT DO NOTHING`, binding.IdentityID, now); err != nil {
				t.Fatal(err)
			}
			var fingerprint string
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				fingerprint, err = tx.Bindings().ReadCaptureSelectionFingerprint(binding.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			source := "/private/claude/projects/p/session.jsonl"
			p := ports.HookCapturePreparation{Expected: binding, Runtime: adoption.Runtime, Driver: core.DriverClaude,
				ProviderSession: adoption.ProviderSession, CaptureSelectionFingerprint: fingerprint, ObservedAtMs: now + 2,
				Final: &core.HookFinalText{Text: "answer", OriginalBytes: 6}}
			if usage {
				p.FollowUp = core.HookCaptureFollowUp{Usage: true, Transcript: &source}
			}
			event, err := store.PrepareHookCapture(ctx, p)
			if err != nil || event == nil || event.Capture.Batch == nil || event.Capture.Provisional {
				t.Fatalf("prepared event = %+v (%v), want one on the recorded batch", event, err)
			}
			receipt, err := store.CommitIndependentDirectCapture(ctx, *event, p)
			if err != nil || receipt.Outcome != core.HookCaptureCommitted {
				t.Fatalf("direct capture = %+v (%v)", receipt, err)
			}
			var open int
			if err := store.db.QueryRowContext(ctx, "SELECT count(*) FROM wake_turns WHERE identity_id=? AND ended_ms IS NULL",
				binding.IdentityID).Scan(&open); err != nil {
				t.Fatal(err)
			}
			if (open == 1) != usage {
				t.Fatalf("open wake turns after the direct capture = %d, usage follow-up %t", open, usage)
			}
			if usage {
				// The follow-up's coordinates carry neither the final nor the path.
				coordinates, capture := *event, *event.Capture
				capture.Response = nil
				coordinates.Capture, coordinates.FollowUp.Transcript = &capture, nil
				target, err := store.ReadHookUsageTarget(ctx, coordinates)
				if err != nil || target == nil || target.WakeEndedAtMs == nil {
					t.Fatalf("usage target after the direct capture = %+v (%v), want one that closes the wake", target, err)
				}
			}
		})
	}
}

// The six independent writers receive a caller-proved binding. Native's
// lifecycle, main-event and Stop callers all accept the exact pane PID and
// marker with a missing recorded start (binding/observation.rs:61–83).
func TestIndependentWritersAcceptLegacyExternalBinding(t *testing.T) {
	for _, row := range []struct {
		name     string
		driver   core.DriverName
		stop     bool
		direct   bool
		conflict bool
	}{
		{name: "claude startup", driver: core.DriverClaude},
		{name: "codex lifecycle", driver: core.DriverCodex},
		{name: "claude prompt", driver: core.DriverClaude},
		{name: "codex prompt", driver: core.DriverCodex},
		{name: "claude approval", driver: core.DriverClaude},
		{name: "prepare stop", driver: core.DriverClaude, stop: true},
		{name: "direct stop", driver: core.DriverCodex, stop: true, direct: true},
		{name: "prepare stop with conflicting start", driver: core.DriverClaude, stop: true, conflict: true},
		{name: "direct stop with conflicting start", driver: core.DriverCodex, stop: true, direct: true, conflict: true},
	} {
		t.Run(row.name, func(t *testing.T) {
			parallelStorageFixture(t)
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), row.driver)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().AdoptInitialSession(adoption)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			// This also covers a provider that exec'd in place of the pane shell.
			var paneStart *string
			if row.conflict {
				paneStart = new("conflicting-pane-start")
			}
			editResumeFixture(t, store, "UPDATE bindings SET transport='herdr', pane_incarnation=?, pane_pid=? WHERE id=?",
				paneStart, adoption.Runtime.PID, binding.ID)
			before := resumeFixtureSnapshot(t, store, binding.IdentityID)
			if row.stop {
				checkLegacyIndependentStop(t, store, *before.PriorBinding, adoption, row.direct, !row.conflict)
				return
			}
			if row.name == "claude approval" {
				seedLegacyIndependentActivity(t, store, adoption, nil)
				before = resumeFixtureSnapshot(t, store, binding.IdentityID)
			}
			binding = *before.PriorBinding
			const now = 2700
			model := "fixture-model"
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				var ok bool
				var err error
				switch row.name {
				case "claude startup":
					ok, err = repo.ObserveIndependentClaudeStart(ports.IndependentClaudeStart{
						Expected: binding, Fence: before.Fence, Runtime: adoption.Runtime, ProviderSession: adoption.ProviderSession,
						Model: &model, ObservedAtMs: now,
					})
				case "codex lifecycle":
					ok, err = repo.ObserveIndependentCodexLifecycle(ports.IndependentCodexLifecycle{
						Expected: binding, Fence: before.Fence, Runtime: adoption.Runtime, ProviderSession: adoption.ProviderSession,
						Model: &model, Transition: core.LaunchTransitionStarted, ObservedAtMs: now,
					})
				case "claude approval":
					var period *uint64
					period, _, err = repo.ObserveClaudeActivity(ports.ClaudeActivityObservation{
						Expected: binding, Runtime: adoption.Runtime, ProviderSession: adoption.ProviderSession,
						Kind: ports.ClaudeApprovalPrompt, ObservedAtMs: now,
					})
					ok = period != nil && *period == now
				case "claude prompt":
					ok, err = repo.ObserveDigestPrompt(ports.DigestPromptObservation{
						Expected: binding, Runtime: adoption.Runtime, ProviderSession: adoption.ProviderSession, ObservedAtMs: now,
					})
				case "codex prompt":
					ok, err = repo.ObserveCodexHook(ports.CodexHookObservation{
						Expected: binding, Runtime: adoption.Runtime, Session: adoption.ProviderSession, Turn: "turn",
						Kind: core.CodexHookTurnStarted, Mode: core.ResumeRuntimeEmbedded, ObservedAtMs: now,
					})
				}
				requireBindingChange(t, ok, err, true)
				return nil
			})
			after := resumeFixtureSnapshot(t, store, binding.IdentityID)
			if !reflect.DeepEqual(after.PriorBinding, before.PriorBinding) || after.Selected == nil || after.Selected.State == nil {
				t.Fatalf("legacy observation changed the binding or lost the driver state: %+v", after)
			}
			state := readDriverState(after.Selected.State)
			if state == nil {
				t.Fatalf("invalid driver state after legacy observation: %+v", after.Selected.State)
			}
			switch row.name {
			case "claude startup", "codex lifecycle":
				if state.model == nil || *state.model != model {
					t.Fatalf("legacy startup model = %+v, want %q", state.model, model)
				}
			case "claude prompt", "codex prompt", "claude approval":
				want := "working"
				if row.name == "claude approval" {
					want = "waiting"
				}
				if state.activity == nil || state.activity.State != want || state.activity.PID != adoption.Runtime.PID {
					t.Fatalf("activity after legacy observation = %+v, want %s", state.activity, want)
				}
			}
		})
	}
}

func seedLegacyIndependentActivity(t *testing.T, store *Storage, adoption ports.InitialSessionAdoption, turn *string) {
	t.Helper()
	doc, version, err := activityDocument(make(map[string]json.RawMessage), launchActivity{
		Session: adoption.ProviderSession, PID: adoption.Runtime.PID, Start: adoption.Runtime.StartIdentity,
		State: "working", Turn: turn, SinceMs: 2600, LastActivityMs: 2600,
	})
	if err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state=?, driver_state_version=? WHERE identity_id=?",
		doc, version, adoption.Expected.IdentityID)
}

func checkLegacyIndependentStop(t *testing.T, store *Storage, binding core.Binding, adoption ports.InitialSessionAdoption, direct, admitted bool) {
	t.Helper()
	ctx := t.Context()
	var turn *string
	if adoption.Driver == core.DriverCodex {
		turn = new("turn")
	}
	seedLegacyIndependentActivity(t, store, adoption, turn)
	var selection, fingerprint string
	if err := store.readCaptureSnapshot(ctx, func(r records) error {
		var err error
		selection, err = captureSelectionFingerprint(r, binding.ID)
		if err != nil {
			return err
		}
		fingerprint, err = captureBindingFingerprint(r, binding.IdentityID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p := ports.HookCapturePreparation{Expected: binding, Runtime: adoption.Runtime, Driver: adoption.Driver,
		ProviderSession: adoption.ProviderSession, CaptureSelectionFingerprint: selection, Turn: turn, ObservedAtMs: 2700,
		Final: &core.HookFinalText{Text: "legacy final", OriginalBytes: 12}}
	if !direct {
		event, err := store.PrepareHookCapture(ctx, p)
		if err != nil || (event != nil) != admitted || event != nil && event.Capture.Admitted != core.HookCaptureCommitted {
			t.Fatalf("prepare legacy Stop = %+v (%v), want admitted %t", event, err, admitted)
		}
		return
	}
	// This exercises the direct writer independently of the preparation gate.
	event := core.HookCaptureEvent{Version: 1, ID: "22222222-2222-4222-8222-222222222222", Capture: &core.HookPendingCapture{
		Identity: binding.IdentityID, Binding: binding.ID, BindingFingerprint: fingerprint, Provider: string(p.Driver),
		Session: p.ProviderSession, PID: p.Runtime.PID, Start: p.Runtime.StartIdentity, Turn: turn,
		NowMs: p.ObservedAtMs, Response: p.Final, Admitted: core.HookCaptureCommitted,
	}}
	receipt, err := store.CommitIndependentDirectCapture(ctx, event, p)
	want := core.HookCaptureCommitted
	if !admitted {
		want = core.HookCaptureNotApplicable
	}
	if err != nil || receipt.Outcome != want {
		t.Fatalf("commit legacy Stop = %+v (%v), want %s", receipt, err, want)
	}
}
