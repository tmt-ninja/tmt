package cli

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestHookFlusherDispatchesQueuedUsageAgainstExactPrivateSource(t *testing.T) {
	t.Run("sample and learning", func(t *testing.T) { verifyHookFlusherFollowUp(t, "") })
	t.Run("learning failure still samples", func(t *testing.T) { verifyHookFlusherFollowUp(t, "learning") })
	t.Run("sample failure keeps learning", func(t *testing.T) { verifyHookFlusherFollowUp(t, "usage") })
}

func verifyHookFlusherFollowUp(t *testing.T, failing string) {
	t.Helper()
	ctx := t.Context()
	root, queue := hookFlushFixture(t)
	config := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	observer := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/fixture/%s' __hook claude","timeout":3}]}]}}`, flavor.Binary)
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(observer), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(config, "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "session.jsonl")
	const privateText = "FAKE-QUEUED-MESSAGE-MUST-NOT-ESCAPE"
	line := fmt.Sprintf(`{"type":"assistant","requestId":"request-1","message":{"id":"m1","model":"claude-sonnet","content":[{"type":"text","text":"%s"}],"usage":{"input_tokens":10,"output_tokens":3,"cache_read_input_tokens":2,"cache_creation_input_tokens":3}}}`+"\n", privateText)
	if err := os.WriteFile(source, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	const identity core.IdentityID = "45b3c40b-195f-4800-91d0-1e04045ffc32"
	const binding core.BindingID = "ba7df390-63bb-41b5-ad6f-25f403780080"
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// The runtime IDs are fixture coordinates. The worker uses durable
	// evidence for usage and cannot use these as live process authority.
	now := hookNowMs()
	owner := ownNoticeProcess(ctx)
	if owner == nil {
		t.Fatal("could not observe test launch owner")
	}
	_, err = db.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
		VALUES(?1,'Fixture','fixture','1','1');
		INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,
			server_pid,server_start_time,pane_pid,bound_at,last_verified_at,runtime_state,last_transition,
			runtime_pid,runtime_start_identity,observed_provider_session_id,launch_owner_pid,launch_owner_start_identity)
		VALUES(?2,?1,'tmux','%1','server','/tmp/fixture-socket',10,'start',11,'1','1','running','started',
			120,'runtime','fixture-session',?4,?5);
		INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
			runtime_mode,provider_session_id,driver_state_version,driver_state)
		VALUES(?1,'claude','claude','default','fixture-session',3,
			json_object('activity',json_object('session','fixture-session','pid',120,'start','runtime',
				'state','working','turn',NULL,'sinceMs',?3,'lastActivityMs',?3)));
		INSERT INTO wake_turns(identity_id,started_ms) VALUES(?1,?3);
		INSERT INTO launch_observations
			(binding_id,preferences_fingerprint,owner_pid,owner_start,driver,created_at_ms,expires_at_ms,status)
		VALUES(?2,?6,?4,?5,'claude',1,2000000000000,'admitted')`,
		identity, binding, now-1, owner.PID, owner.StartIdentity, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenExistingCapture(ctx, root, 0)
	if err != nil || store == nil {
		t.Fatalf("open capture = %v, %v", store, err)
	}
	defer store.Close()
	var exact *core.Binding
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		exact, err = tx.Bindings().FindByIdentity(identity)
		return err
	}); err != nil || exact == nil {
		t.Fatalf("binding = %+v, %v", exact, err)
	}
	followUp := core.HookCaptureFollowUp{Usage: true, Transcript: &source,
		Learning: &core.HookCaptureLearning{Provider: "claude", Step: new("storage"), Detail: new("refused:turn:Stop"),
			Launch: core.HookCaptureLaunch{IdentityID: identity, BindingID: binding, OwnerPID: owner.PID, OwnerStart: owner.StartIdentity}},
	}
	event, err := store.PrepareHookCapture(ctx, ports.HookCapturePreparation{
		Expected: *exact, Owner: *exact.Session.LaunchOwner, Runtime: *exact.Session.Runtime,
		ProviderSession: "fixture-session", Driver: core.DriverClaude, ObservedAtMs: now,
		Final:    &core.HookFinalText{Text: "fixture final", OriginalBytes: 13},
		FollowUp: followUp,
	})
	if err != nil || event == nil || event.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("prepare exact fixture = %+v, %v", event, err)
	}
	// Abort just the supported follow-up writer; capture and queue
	// acknowledgement use their ordinary transactions.
	var fault string
	switch failing {
	case "learning":
		fault = "BEFORE UPDATE OF detail ON launch_observations"
	case "usage":
		fault = "BEFORE INSERT ON consumption_sources"
	}
	if fault != "" {
		if _, err := db.ExecContext(ctx, "CREATE TRIGGER reject_fixture_follow_up "+fault+
			" BEGIN SELECT RAISE(ABORT, 'fixture follow-up failed'); END"); err != nil {
			t.Fatal(err)
		}
	}
	enqueueHookFlushTestEvent(t, queue, *event)
	if err := runHookFlushDatabase(ctx, root); err != nil {
		t.Fatal(err)
	}
	if entry, err := queue.Next(ctx); err != nil || entry != nil {
		t.Fatalf("supported sample left queue row = %+v, %v", entry, err)
	}
	var outcome, final string
	if err := db.QueryRowContext(ctx, `SELECT outcome,
		(SELECT text FROM recent_responses WHERE identity_id=?2)
		FROM hook_capture_receipts WHERE event_id=?1`, event.ID, identity).
		Scan(&outcome, &final); err != nil || outcome != string(core.HookCaptureCommitted) || final != "fixture final" {
		t.Fatalf("retained capture = %q, %q, %v", outcome, final, err)
	}
	var detail *string
	if err := db.QueryRowContext(ctx, "SELECT detail FROM launch_observations WHERE binding_id=?", binding).
		Scan(&detail); err != nil || (detail == nil) != (failing == "learning") ||
		detail != nil && *detail != "refused:turn:Stop" {
		t.Fatalf("mixed learning diagnostic = %v, %v", detail, err)
	}
	if failing == "usage" {
		var ended *uint64
		if err := db.QueryRowContext(ctx, "SELECT ended_ms FROM wake_turns WHERE identity_id=?", identity).
			Scan(&ended); err != nil || ended != nil {
			t.Fatalf("failed usage transaction changed the wake: %v (%v)", ended, err)
		}
		var locator string
		if err := db.QueryRowContext(ctx, "SELECT locator FROM consumption_sources WHERE identity_id=?", identity).
			Scan(&locator); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("failed usage transaction retained a sample: %q (%v)", locator, err)
		}
		return
	}
	var driver, session, locator, latest string
	var sampledAt uint64
	if err := db.QueryRowContext(ctx, "SELECT driver,session,locator,sampled_at_ms,latest FROM consumption_sources WHERE identity_id=?", identity).
		Scan(&driver, &session, &locator, &sampledAt, &latest); err != nil || driver != "claude" ||
		session != "fixture-session" || locator != "fixture/session.jsonl" || sampledAt < now ||
		strings.Contains(latest, privateText) || strings.Contains(latest, source) {
		t.Fatalf("queued sample = %q, %q, %q, %d, %v", driver, session, locator, sampledAt, err)
	}
	var ended uint64
	var measured bool
	if err := db.QueryRowContext(ctx, "SELECT ended_ms,measured FROM wake_turns WHERE identity_id=?", identity).
		Scan(&ended, &measured); err != nil || ended != now || measured {
		t.Fatalf("queued wake close = %d, %v, %v", ended, measured, err)
	}
}
