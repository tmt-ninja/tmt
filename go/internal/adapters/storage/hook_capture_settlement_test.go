package storage

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// #9751: each old turn costs a look through every member's messages. A member
// that was away for long had hundreds of them, and removing all in one write
// kept every other command from the store for many seconds.
func TestOldTurnsLeaveTheStoreAFewAtATime(t *testing.T) {
	store, _, _ := seedRequestService(t)
	const now = responseTimelineRetentionMs + 1000
	write := func(fn func(records) error) {
		t.Helper()
		if err := store.transact(t.Context(), false, fn); err != nil {
			t.Fatal(err)
		}
	}
	add := func(r records, turn string, atMs int) error {
		if _, err := r.exec(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms,closed_ms)
			VALUES(?,'receiver','b','claude','s',1,'s',?,?)`, turn, atMs, atMs); err != nil {
			return err
		}
		_, err := r.exec("INSERT INTO capture_entries(identity_id,batch_id,kind,failure,created_ms) VALUES('receiver',?,'failure','worker_error',?)", turn, atMs)
		return err
	}
	const old = 3*timelineTurnsPerWrite - 1
	write(func(r records) error {
		for i := range old {
			if err := add(r, fmt.Sprintf("old-%02d", i), 1+i); err != nil {
				return err
			}
		}
		return add(r, "new", now)
	})
	for _, want := range []int{2*timelineTurnsPerWrite - 1, timelineTurnsPerWrite - 1, 0, 0} {
		write(func(r records) error { return pruneCaptureTimeline(r, "receiver", now) })
		var turns, entries int
		var first string
		if err := store.db.QueryRowContext(t.Context(), `SELECT count(*),(SELECT count(*) FROM capture_entries),
			(SELECT id FROM capture_batches ORDER BY created_ms LIMIT 1) FROM capture_batches`).Scan(&turns, &entries, &first); err != nil {
			t.Fatal(err)
		}
		// The messages of the old turns go at once, the oldest turns go first.
		oldest := "new"
		if want > 0 {
			oldest = fmt.Sprintf("old-%02d", old-want)
		}
		if turns != want+1 || entries != 1 || first != oldest {
			t.Fatalf("%d turns, %d entries, first %s; want %d old turns and the new one, first %s", turns, entries, first, want, oldest)
		}
	}
}

// #9751: a look at an answer cleans up first, and failed while another wrote.
func TestAResultIsReadBesideAnotherWriter(t *testing.T) {
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	in := inboxRequest("answered")
	prepared, err := service.Enqueue(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "done"}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+store.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	other, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	id, result, err := service.ResultByPrefix(ctx, "answered")
	if _, rollback := other.ExecContext(ctx, "ROLLBACK"); rollback != nil {
		t.Fatal(rollback)
	}
	if err != nil || id != in.RequestID || result.Final == nil || result.Final.Body != "done" {
		t.Fatalf("%s %+v, %v", id, result, err)
	}
}
