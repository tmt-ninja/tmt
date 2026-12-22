package storage

import (
	"fmt"
	"reflect"
	"testing"

	"modernc.org/sqlite"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// pagesRead counts the database pages the store's one connection has asked for.
func pagesRead(t *testing.T, store *Storage) int {
	t.Helper()
	conn, err := store.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var total int
	if err := conn.Raw(func(driverConn any) error {
		for _, op := range []sqlite.DBStatusOp{sqlite.DBStatusCacheHit, sqlite.DBStatusCacheMiss} {
			count, _, err := driverConn.(sqlite.DBStatus).Status(op, false)
			if err != nil {
				return err
			}
			total += count
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return total
}

// A page's cost follows the turns it returns, not the requests the store retains: the same
// page reads about the same after the recipient's history and other turns' requests grow.
func TestWakeTurnPageReadsOnlyWhatItReturns(t *testing.T) {
	parallelStorageFixture(t)
	store, svc, _ := seedRequestService(t)
	ctx := t.Context()
	request := inboxRequest("req_1f2f8c9c-ecc4-46e5-9230-e08a7bf54f61")
	if _, err := svc.Enqueue(ctx, request); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMP TABLE template AS SELECT * FROM request_attempts")
	// hand adds a request to the same recipient and the turn that took it.
	hand := func(id string, room any, preparedAt, startedAt uint64) {
		t.Helper()
		exec("UPDATE template SET attempt_id=?1,request_id=?2,room_id=?3,prepared_at_ms=?4", "attempt-"+id, id, room, preparedAt)
		exec("INSERT INTO request_attempts SELECT * FROM template")
		exec("INSERT INTO request_turns(request_id,started_ms) VALUES (?,?)", id, startedAt)
	}
	// One turn's requests answer in no-room first, then by room, newest first. They are
	// handed over in another order.
	hand("room-b", "b", 3000, 11000)
	hand("old", nil, 1000, 11000)
	hand("room-a", "a", 2000, 11000)
	hand("new", nil, 4000, 11000)
	exec(`INSERT INTO wake_turns(identity_id,started_ms,ended_ms) VALUES ('receiver',11000,12000),('receiver',13000,14000)`)
	hand("later", nil, 5000, 13000)

	query := core.WakeTurnQuery{FromMs: 12000, ThroughMs: 14000, Limit: 10}
	read := func() (core.WakeTurnPage, int) {
		t.Helper()
		if _, err := store.WakeTurns(ctx, query); err != nil {
			t.Fatal(err)
		}
		before := pagesRead(t, store)
		page, err := store.WakeTurns(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		return page, pagesRead(t, store) - before
	}
	page, small := read()
	if len(page.Turns) != 2 || page.More ||
		!reflect.DeepEqual(page.Turns[0].RequestIDs, []core.RequestID{"new", "old", "room-a", "room-b"}) ||
		!reflect.DeepEqual(page.Turns[1].RequestIDs, []core.RequestID{"later"}) {
		t.Fatalf("page = %+v", page)
	}

	exec("BEGIN")
	for i := range 3000 {
		hand(fmt.Sprintf("unrelated-%04d", i), nil, uint64(6000+i), uint64(20000+i))
	}
	exec("COMMIT")
	grown, large := read()
	if !reflect.DeepEqual(grown, page) {
		t.Fatalf("page changed: %+v", grown)
	}
	// Deeper indexes may cost each lookup a page; a walk of the history costs hundreds.
	if small == 0 || large > 2*small {
		t.Fatalf("page read %d pages, then %d after 3,000 requests it does not return", small, large)
	}
}
