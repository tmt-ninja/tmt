package colabstore

import (
	"database/sql"
	"errors"
	"testing"
)

// The mark of a page has to be on the disk before text that only the page store
// has. SQLite promises that for a rollback journal with EXTRA alone, and on a
// Mac with fullfsync. Other writes stay as they are.
func TestTheMarkWaitsForTheDisk(t *testing.T) {
	root := t.TempDir()
	s, err := Open(t.Context(), root, func(err error) { t.Errorf("store preparation: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	type row interface{ QueryRow(string, ...any) *sql.Row }
	waits := func(db row) (sync, full int) {
		t.Helper()
		if err := errors.Join(db.QueryRow("PRAGMA synchronous").Scan(&sync), db.QueryRow("PRAGMA fullfsync").Scan(&full)); err != nil {
			t.Fatal(err)
		}
		return sync, full
	}
	before, beforeFull := waits(s.db)
	stop := errors.New("stop")
	for _, want := range []error{nil, stop} {
		if err := s.onDisk(t.Context(), func(tx *sql.Tx) error {
			if sync, full := waits(tx); sync != 3 || full != 1 {
				t.Errorf("the mark waits with synchronous %d and fullfsync %d", sync, full)
			}
			return want
		}); !errors.Is(err, want) {
			t.Fatal(err)
		}
		if sync, full := waits(s.db); sync != before || full != beforeFull {
			t.Errorf("other writes now wait with %d and %d, and did with %d and %d", sync, full, before, beforeFull)
		}
	}
}
