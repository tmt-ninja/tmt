package storage

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Match native saved_terminal.rs::METADATA, including an absent member in a
// live room and a live member whose saved room has been retired.
func TestSavedTerminalReadsUseNativePlacementAndExactOutput(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := testStorage(t)
	var room core.RoomID = "40e6935f-05fd-4c70-926e-49b8080300f1"
	var retiredRoom core.RoomID = "b634406b-e2ff-43b1-9db4-347cc32f1b4d"
	var active core.IdentityID = "f0b5734e-2f3c-444f-8848-da44da544f61"
	var retired core.IdentityID = "cd026fbf-aa25-49db-ac08-89b9c9d96c81"
	_, err := store.db.ExecContext(ctx, `
		INSERT INTO office_meeting_rooms(room_id,name,revision,retired)
		VALUES (?1,'Active',1,0),(?2,'Retired',2,1);
		INSERT INTO identities(id,name,canonical_name,created_at,updated_at,retired_at_ms)
		VALUES (?3,'Active','active','1','1',NULL),(?4,'Retired','retired','1','2',2000)`,
		room, retiredRoom, active, retired)
	if err != nil {
		t.Fatal(err)
	}

	exitCode, signal := int32(7), int32(15)
	fixtures := []struct {
		id          string
		storedRoom  *core.RoomID
		storedOwner *core.IdentityID
		want        core.SavedTerminal
	}{
		{"00000001-0000-4000-8000-000000000001", &room, &retired,
			core.SavedTerminal{EndedMs: 200, RoomID: &room, ExitCode: &exitCode}},
		{"00000002-0000-4000-8000-000000000001", &retiredRoom, &active,
			core.SavedTerminal{EndedMs: 200, Signal: &signal, Truncated: true}},
		{"00000003-0000-4000-8000-000000000001", nil, &active,
			core.SavedTerminal{EndedMs: 201, IdentityID: &active, TimedOut: true}},
		{"00000004-0000-4000-8000-000000000001", &room, &active,
			core.SavedTerminal{EndedMs: 199, RoomID: &room, IdentityID: &active, ExitCode: &exitCode}},
	}
	stdout, stderr := []byte{0xff, 0x00, 'a'}, []byte{0x80, '\n'}
	for i := range fixtures {
		item := &fixtures[i]
		item.want.ID = item.id
		item.want.Revision = 2
		item.want.Command = "fixture command"
		item.want.Cwd = "/private/fixture"
		item.want.StartedMs = 150
		_, err := store.db.ExecContext(ctx, `
			INSERT INTO saved_terminals(terminal_id,last_run_id,revision,command,cwd,started_ms,ended_ms,
				exit_code,signal,timed_out,truncated,stdout,stderr,room_id,member_id)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, item.id, fmt.Sprintf("10000000-0000-4000-8000-%012d", i),
			item.want.Revision, item.want.Command, item.want.Cwd, item.want.StartedMs, item.want.EndedMs,
			item.want.ExitCode, item.want.Signal, item.want.TimedOut, item.want.Truncated,
			stdout, stderr, item.storedRoom, item.storedOwner)
		if err != nil {
			t.Fatal(err)
		}
	}
	before, usageBefore, err := store.ReadChangeCursors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list, err := store.ListSavedTerminals(ctx)
	wantOrder := []int{2, 0, 1, 3}
	if err != nil || len(list) != len(wantOrder) {
		t.Fatalf("list = %+v, %v", list, err)
	}
	for index, fixtureIndex := range wantOrder {
		item := fixtures[fixtureIndex]
		if !reflect.DeepEqual(list[index], item.want) {
			t.Fatalf("list row %d = %+v, want %+v", index, list[index], item.want)
		}
		output, err := store.ReadSavedTerminalOutput(ctx, item.id)
		if err != nil || output == nil || !reflect.DeepEqual(output.SavedTerminal, item.want) ||
			!bytes.Equal(output.Stdout, stdout) || !bytes.Equal(output.Stderr, stderr) {
			t.Fatalf("exact output for %s = %+v, %v", item.id, output, err)
		}
	}
	for _, query := range []string{"00000001", "ffffffff-ffff-4fff-8fff-ffffffffffff"} {
		if missing, err := store.ReadSavedTerminalOutput(ctx, query); err != nil || missing != nil {
			t.Fatalf("missing/prefix lookup %q = %+v, %v", query, missing, err)
		}
	}
	after, usageAfter, err := store.ReadChangeCursors(ctx)
	if err != nil || after != before || usageAfter != usageBefore {
		t.Fatalf("reads changed cursors: before (%d,%d), after (%d,%d), %v", before, usageBefore, after, usageAfter, err)
	}
}

// Mirrors the existing Rust 64-row reader assertion in
// api/shell.rs::the_saved_terminal_limit_refuses_keep_without_writing_a_row.
func TestSavedTerminalListReturnsNativeRetentionLimit(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := testStorage(t)
	empty, err := store.ListSavedTerminals(ctx)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty list = %+v, %v", empty, err)
	}
	_, err = store.db.ExecContext(ctx, `
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 64)
		INSERT INTO saved_terminals(terminal_id,last_run_id,command,cwd,started_ms,ended_ms,exit_code,stdout,stderr)
		SELECT printf('00000000-0000-4000-8000-%012d', i),
			printf('10000000-0000-4000-8000-%012d', i), 'fixture', '/private/fixture', 1, i, 0, x'', x''
		FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	list, err := store.ListSavedTerminals(ctx)
	if err != nil || len(list) != 64 || list[0].EndedMs != 64 || list[63].EndedMs != 1 {
		t.Fatalf("64-row metadata list length = %d, %v", len(list), err)
	}
}

// Native move_saved_terminal updates only raw placement and revision.
func TestMoveSavedTerminalPreservesOutputAndNoOpRevision(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := testStorage(t)
	const id, run = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	room := core.RoomID("33333333-3333-4333-8333-333333333333")
	stdout, stderr := []byte{0xff, 0}, []byte{0x80, '\n'}
	_, err := store.db.ExecContext(ctx, `INSERT INTO office_meeting_rooms (room_id,name,revision) VALUES (?,'Room',1)`, room)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.KeepSavedCommand(ctx, core.KeepSavedCommand{
		ID: id, RunID: run, Output: core.SavedTerminalOutput{
			SavedTerminal: core.SavedTerminal{Command: "fixture", Cwd: "/fixture", StartedMs: 1, EndedMs: 2, ExitCode: new(int32(0))},
			Stdout:        stdout, Stderr: stderr,
		},
	}); err != nil {
		t.Fatal(err)
	}
	before, _, err := store.ReadChangeCursors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	placement := core.SavedTerminalPlacement{RoomID: &room}
	for _, expected := range []uint64{1, 2} {
		moved, err := store.MoveSavedTerminal(ctx, id, expected, placement)
		if err != nil || moved == nil || moved.Revision != 2 || moved.RoomID == nil || *moved.RoomID != room {
			t.Fatalf("move at revision %d = %+v, %v", expected, moved, err)
		}
	}
	if _, err := store.MoveSavedTerminal(ctx, id, 2, core.SavedTerminalPlacement{RoomID: new(core.RoomID("55555555-5555-4555-8555-555555555555"))}); !errors.Is(err, ErrSavedTerminalParentUnavailable) {
		t.Fatalf("unavailable placement: %v", err)
	}
	after, _, err := store.ReadChangeCursors(ctx)
	if err != nil || after != before+1 {
		t.Fatalf("change cursor: %d to %d, %v", before, after, err)
	}
	output, err := store.ReadSavedTerminalOutput(ctx, id)
	if err != nil || output == nil || !bytes.Equal(output.Stdout, stdout) || !bytes.Equal(output.Stderr, stderr) {
		t.Fatalf("retained output = %+v, %v", output, err)
	}
}

func TestSavedShellWritersRequireExactLeaseAndRevision(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := testStorage(t)
	const id, run = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	const shellID = "saved_11111111111141118111111111111111"
	if _, err := store.KeepSavedCommand(ctx, core.KeepSavedCommand{ID: id, RunID: run,
		Output: core.SavedTerminalOutput{SavedTerminal: core.SavedTerminal{
			Command: "fixture", Cwd: "/fixture", StartedMs: 1, EndedMs: 2, ExitCode: new(int32(0)),
		}, Stdout: []byte("kept")},
	}); err != nil {
		t.Fatal(err)
	}
	reserved, err := store.ReserveSavedShell(ctx, id, 1, shellID)
	lease := SavedShellLease{ID: shellID}
	if err != nil || reserved.Revision != 2 || reserved.Shell == nil || *reserved.Shell != lease {
		t.Fatalf("reserve = %+v, %v", reserved, err)
	}
	process := core.ProcessIncarnation{PID: 42, StartIdentity: "ps-v1:Mon Jan 1 00:00:00 2024"}
	published, err := store.FinishSavedShell(ctx, id, lease, &process)
	if err != nil || published.Revision != 3 || published.Shell == nil ||
		*published.Shell != (SavedShellLease{ID: shellID, PID: process.PID, Start: process.StartIdentity}) {
		t.Fatalf("publish = %+v, %v", published, err)
	}
	before, _, err := store.ReadChangeCursors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A stale startup can neither clear the accepted shell nor delete its output.
	_, err = store.FinishSavedShell(ctx, id, lease, nil)
	var failure *core.SavedTerminalFailure
	if !errors.As(err, &failure) || failure.Code != core.SavedTerminalRevisionConflict {
		t.Fatalf("clear after lease drift: %v", err)
	}
	if err := store.RemoveSavedTerminal(ctx, id, 3, &lease); !errors.Is(err, ErrSavedTerminalShellOccupied) {
		t.Fatalf("remove after lease drift: %v", err)
	}
	if err := store.RemoveSavedTerminal(ctx, id, 2, published.Shell); !errors.As(err, &failure) ||
		failure.Code != core.SavedTerminalRevisionConflict {
		t.Fatalf("remove after revision drift: %v", err)
	}
	after, _, err := store.ReadChangeCursors(ctx)
	if err != nil || after != before {
		t.Fatalf("refusals changed cursor from %d to %d: %v", before, after, err)
	}
	output, err := store.ReadSavedTerminalOutput(ctx, id)
	if err != nil || output == nil || string(output.Stdout) != "kept" {
		t.Fatalf("retained output = %+v, %v", output, err)
	}
	if err := store.RemoveSavedTerminal(ctx, id, 3, published.Shell); err != nil {
		t.Fatal(err)
	}
	if row, err := store.ReadSavedTerminalOutput(ctx, id); row != nil || err != nil {
		t.Fatalf("removed row = %+v, %v", row, err)
	}
}
