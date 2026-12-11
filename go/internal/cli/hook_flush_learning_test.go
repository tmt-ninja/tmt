package cli

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestHookFlusherProvesExactLearningOwnerBeforeAcknowledging(t *testing.T) {
	ctx := t.Context()
	root, queue := hookFlushFixture(t)
	owner := ownNoticeProcess(ctx)
	if owner == nil {
		t.Fatal("could not observe test process incarnation")
	}
	const identity = "45b3c40b-195f-4800-91d0-1e04045ffc32"
	const binding = "ba7df390-63bb-41b5-ad6f-25f403780080"
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
		VALUES(?1,'Fixture','fixture','1','1');
		INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,
			server_pid,server_start_time,pane_pid,bound_at,last_verified_at,runtime_state)
		VALUES(?2,?1,'tmux','%1','server','/tmp/fixture-socket',10,'start',11,'1','1','unknown')`,
		identity, binding); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		start  string
		detail *string
	}{
		{owner.StartIdentity, new("refused:turn:Stop")},
		{"ps-v1:Mon Jan 1 00:00:00 2024", nil},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO launch_observations
			(binding_id,preferences_fingerprint,owner_pid,owner_start,driver,created_at_ms,expires_at_ms,status)
			VALUES(?,?,?,?,'claude',1,2000000000000,'admitted')`,
			binding, strings.Repeat("a", 64), owner.PID, tc.start); err != nil {
			t.Fatal(err)
		}
		event := core.HookCaptureEvent{
			ID: core.HookEventID(talkUUID()), Version: 1, DiagnosticFence: &core.HookDiagnosticFence{},
			FollowUp: core.HookCaptureFollowUp{Learning: &core.HookCaptureLearning{
				Launch:   core.HookCaptureLaunch{IdentityID: identity, BindingID: binding, OwnerPID: owner.PID, OwnerStart: tc.start},
				Provider: "claude", Step: new("storage"), Detail: new("refused:turn:Stop"),
			}},
		}
		enqueueHookFlushTestEvent(t, queue, event)
		if err := runHookFlushDatabase(ctx, root); err != nil {
			t.Fatal(err)
		}
		var detail *string
		if err := db.QueryRowContext(ctx, "SELECT detail FROM launch_observations WHERE binding_id=? AND owner_pid=? AND owner_start=?", binding, owner.PID, tc.start).
			Scan(&detail); err != nil || (detail == nil) != (tc.detail == nil) || detail != nil && *detail != *tc.detail {
			t.Fatalf("learning detail = %v, %v", detail, err)
		}
		if entry, err := queue.Next(ctx); err != nil || entry != nil {
			t.Fatalf("supported learning/skip left queue row = %+v, %v", entry, err)
		}
	}
}
