package storage

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const savedTerminalRowJSON = `SELECT json_object('id',terminal_id,'runId',last_run_id,'revision',revision,
  'command',command,'cwd',cwd,'startedMs',started_ms,'endedMs',ended_ms,
  'exitCode',exit_code,'signal',signal,'timedOut',timed_out,'truncated',truncated,
  'stdoutHex',hex(stdout),'stderrHex',hex(stderr),'roomId',room_id,'identityId',member_id,
  'shellId',shell_id,'shellPid',shell_pid,'shellStart',shell_start)
FROM saved_terminals WHERE terminal_id=?`

func savedTerminalRowBytes(t *testing.T, store *Storage, id string) []byte {
	t.Helper()
	var row []byte
	if err := store.db.QueryRowContext(t.Context(), savedTerminalRowJSON, id).Scan(&row); err != nil {
		t.Fatal(err)
	}
	return row
}

func nativeKeepInput(t *testing.T, row []byte) core.KeepSavedCommand {
	t.Helper()
	var native struct {
		ID, RunID, Command, Cwd string
		StartedMs, EndedMs      uint64
		ExitCode, Signal        *int32
		TimedOut, Truncated     int
		StdoutHex, StderrHex    string
	}
	if err := json.Unmarshal(row, &native); err != nil {
		t.Fatal(err)
	}
	var output core.SavedTerminalOutput
	output.Command, output.Cwd = native.Command, native.Cwd
	output.StartedMs, output.EndedMs = native.StartedMs, native.EndedMs
	output.ExitCode, output.Signal = native.ExitCode, native.Signal
	output.TimedOut, output.Truncated = native.TimedOut != 0, native.Truncated != 0
	var err error
	if output.Stdout, err = hex.DecodeString(native.StdoutHex); err != nil {
		t.Fatal(err)
	}
	if output.Stderr, err = hex.DecodeString(native.StderrHex); err != nil {
		t.Fatal(err)
	}
	return core.KeepSavedCommand{ID: native.ID, RunID: native.RunID, Output: output}
}

// Native api/shell.rs::standalone_result_is_invisible_until_keep_and_reopening_keeps_it_once
// and stale_rerun_keep_leaves_saved_output_and_placement_intact. A private
// Rust Session executed and kept both runs with separate lifelines. Only its
// temporary cwd is replaced with a stable fixture path.
func TestSavedCommandKeepAndRerunMatchNativeBytes(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := testStorage(t)
	raw, err := os.ReadFile("testdata/saved_command_native_rows.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	rows := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	if len(rows) != 2 {
		t.Fatalf("want two native snapshots, got %d", len(rows))
	}
	first := nativeKeepInput(t, rows[0])
	metadata, err := store.ReadSavedTerminal(ctx, first.ID)
	if err != nil || metadata != nil {
		t.Fatalf("initial metadata = %+v, %v", metadata, err)
	}
	kept, err := store.KeepSavedCommand(ctx, first)
	if err != nil || kept == nil || kept.Revision != 1 {
		t.Fatalf("keep = %+v, %v", kept, err)
	}
	if row := savedTerminalRowBytes(t, store, first.ID); !bytes.Equal(row, rows[0]) {
		t.Fatalf("keep row bytes differ from native:\n%s\nwant:\n%s", row, rows[0])
	}

	rerun := nativeKeepInput(t, rows[1])
	rerun.ExpectedRevision = &kept.Revision
	// The rerun writer owns output and status only. The caller cannot move
	// the display parent or replace command and cwd through a rerun.
	rerun.Output.Command, rerun.Output.Cwd = "ignored", "/ignored"
	rerun.Placement.RoomID = new(core.RoomID("ce178d7f-97bc-4829-b70c-d88cefb39c70"))
	updated, err := store.KeepSavedCommand(ctx, rerun)
	if err != nil || updated == nil || updated.Revision != 2 {
		t.Fatalf("rerun = %+v, %v", updated, err)
	}
	if row := savedTerminalRowBytes(t, store, first.ID); !bytes.Equal(row, rows[1]) {
		t.Fatalf("rerun row bytes differ from native:\n%s\nwant:\n%s", row, rows[1])
	}
	metadata, err = store.ReadSavedTerminal(ctx, first.ID)
	if err != nil || !reflect.DeepEqual(metadata, updated) {
		t.Fatalf("rerun preflight metadata = %+v, %v", metadata, err)
	}

	cursor := roomFixtureCursor(t, store)
	replay, err := store.KeepSavedCommand(ctx, core.KeepSavedCommand{
		ID: rerun.ID, RunID: rerun.RunID, ExpectedRevision: new(uint64(1)),
	})
	if err != nil || !reflect.DeepEqual(replay, updated) {
		t.Fatalf("exact replay did not win before stale revision: %+v, %v", replay, err)
	}
	stale := rerun
	stale.RunID = first.RunID
	expectSavedTerminalFailure(t, store, stale, core.SavedTerminalRevisionConflict)
	missing := stale
	missing.ID = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	expectSavedTerminalFailure(t, store, missing, core.SavedTerminalNotFound)
	if row := savedTerminalRowBytes(t, store, first.ID); !bytes.Equal(row, rows[1]) || roomFixtureCursor(t, store) != cursor {
		t.Fatalf("repeat/refusal changed native result bytes: %s", row)
	}
}

func expectSavedTerminalFailure(t *testing.T, store *Storage, input core.KeepSavedCommand, code core.SavedTerminalFailureCode) {
	t.Helper()
	result, err := store.KeepSavedCommand(t.Context(), input)
	var failure *core.SavedTerminalFailure
	if result != nil || !errors.As(err, &failure) || failure.Code != code {
		t.Fatalf("expected %s: %+v, %v", code, result, err)
	}
}

func fixtureKeepCommand(i int) core.KeepSavedCommand {
	return core.KeepSavedCommand{
		ID:    fmt.Sprintf("20000000-0000-4000-8000-%012d", i),
		RunID: fmt.Sprintf("30000000-0000-4000-8000-%012d", i),
		Output: core.SavedTerminalOutput{SavedTerminal: core.SavedTerminal{
			Command: "fixture", Cwd: "/private/fixture", StartedMs: 10, EndedMs: 20, TimedOut: true,
		}},
	}
}

// Native storage/saved_terminal.rs::placement_available and the saved cap.
func TestSavedCommandKeepsNativePlacementAndRefusesTheSixtyFifth(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := testStorage(t)
	room := core.RoomID("ce178d7f-97bc-4829-b70c-d88cefb39c70")
	retired := core.RoomID("187b0069-587c-4b85-995c-a8addf59034a")
	owner := core.IdentityID("2f91b050-4c9a-4287-b8b5-1b11cc1899d3")
	inactive := core.IdentityID("87498da4-721c-4dfb-8e07-73aaaf9ddce1")
	editResumeFixture(t, store, `INSERT INTO office_meeting_rooms(room_id,name,revision,retired)
		VALUES(?1,'Active',1,0),(?2,'Retired',2,1);
		INSERT INTO identities(id,name,canonical_name,created_at,updated_at,retired_at_ms)
		VALUES(?3,'Owner','owner','1','1',NULL),(?4,'Inactive','inactive','1','1',20);
		INSERT INTO office_meeting_members(room_id,identity_id) VALUES(?1,?3)`, room, retired, owner, inactive)
	for i, tc := range []struct {
		placement core.SavedTerminalPlacement
		room      *core.RoomID
		identity  *core.IdentityID
	}{
		{core.SavedTerminalPlacement{RoomID: &room, IdentityID: &owner}, &room, &owner},
		{core.SavedTerminalPlacement{RoomID: &room, IdentityID: &inactive}, &room, nil},
		{core.SavedTerminalPlacement{RoomID: &retired, IdentityID: &owner}, nil, nil},
		{core.SavedTerminalPlacement{IdentityID: &owner}, nil, nil},
	} {
		input := fixtureKeepCommand(i + 1)
		input.Placement = tc.placement
		kept, err := store.KeepSavedCommand(ctx, input)
		if err != nil || kept == nil || !reflect.DeepEqual(kept.RoomID, tc.room) ||
			!reflect.DeepEqual(kept.IdentityID, tc.identity) {
			t.Fatalf("placement %d = %+v, %v", i, kept, err)
		}
	}
	_, err := store.db.ExecContext(ctx, `
		WITH RECURSIVE n(i) AS (SELECT 5 UNION ALL SELECT i+1 FROM n WHERE i < 64)
		INSERT INTO saved_terminals(terminal_id,last_run_id,command,cwd,started_ms,ended_ms,exit_code,stdout,stderr)
		SELECT printf('20000000-0000-4000-8000-%012d',i), printf('30000000-0000-4000-8000-%012d',i),
			'fixture','/private/fixture',1,i,0,x'',x'' FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	cursor := roomFixtureCursor(t, store)
	expectSavedTerminalFailure(t, store, fixtureKeepCommand(65), core.SavedTerminalLimit)
	if replay, err := store.KeepSavedCommand(ctx, fixtureKeepCommand(1)); err != nil || replay == nil || replay.Revision != 1 {
		t.Fatalf("full-store replay = %+v, %v", replay, err)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, "SELECT count(*) FROM saved_terminals").Scan(&count); err != nil ||
		count != 64 || roomFixtureCursor(t, store) != cursor {
		t.Fatalf("full-store refusal/replay changed rows: %d, %v", count, err)
	}
}

func TestSavedCommandRerunPreservesNativeShellReservation(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := testStorage(t)
	first := fixtureKeepCommand(1)
	kept, err := store.KeepSavedCommand(ctx, first)
	if err != nil || kept == nil {
		t.Fatalf("keep = %+v, %v", kept, err)
	}
	const shell = "s_3cf79a0c-48e8-4aee-b972-adcc591b98ba"
	editResumeFixture(t, store, `UPDATE saved_terminals SET revision=2,shell_id=?,shell_pid=321,shell_start='exact-shell'
		WHERE terminal_id=?`, shell, first.ID)
	rerun := fixtureKeepCommand(2)
	rerun.ID, rerun.ExpectedRevision = first.ID, new(uint64(2))
	updated, err := store.KeepSavedCommand(ctx, rerun)
	if err != nil || updated == nil || updated.Revision != 3 {
		t.Fatalf("rerun = %+v, %v", updated, err)
	}
	var reserved, start sql.NullString
	var pid sql.NullInt64
	if err := store.db.QueryRowContext(ctx, "SELECT shell_id,shell_pid,shell_start FROM saved_terminals WHERE terminal_id=?",
		first.ID).Scan(&reserved, &pid, &start); err != nil || reserved.String != shell || pid.Int64 != 321 || start.String != "exact-shell" {
		t.Fatalf("rerun changed shell coordinates = %v, %v, %v, %v", reserved, pid, start, err)
	}
}
