package storage

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// The writers of an independent Claude or Codex hook serve a tmux pane and an
// approved external host's pane; the built-in PTY host keeps its launched
// paths and an external binding without a pane incarnation is not a pane.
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
		{"external host without a pane incarnation", "herdr", nil, false},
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
