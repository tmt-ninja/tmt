package storage

import (
	"bytes"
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
