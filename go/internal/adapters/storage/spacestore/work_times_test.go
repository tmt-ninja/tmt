package spacestore

import (
	"context"
	"errors"
	"testing"
)

// A stamp does not wait for another program, and leaves the store's one
// connection waiting as long as before.
func TestAStampPutsTheStoresPatienceBack(t *testing.T) {
	s, _ := fixtureStore(t)
	patience := func() (ms int) {
		t.Helper()
		if err := s.db.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&ms); err != nil {
			t.Fatal(err)
		}
		return ms
	}
	token, err := s.ListToken(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const before = 5000
	if _, err := s.db.ExecContext(t.Context(), "PRAGMA busy_timeout=5000"); err != nil {
		t.Fatal(err)
	}
	mark := WorkMark{Item: "page", Kind: "done"}
	if err := s.StampWork(t.Context(), token, WorkTimes{mark: 1}, nil); err != nil || patience() != before {
		t.Fatal(err, patience())
	}
	if err := s.StampWork(t.Context(), "another", nil, []WorkMark{mark}); !errors.Is(err, ErrConflict) || patience() != before {
		t.Fatal(err, patience())
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.StampWork(gone, token, nil, []WorkMark{mark}); err == nil || patience() != before {
		t.Fatal(err, patience())
	}
	if after, err := s.ListToken(t.Context()); err != nil || after != token {
		t.Fatal("a stamp moved the token", after, err)
	}
}
