package colabstore

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// A held store shows one moment to transactions and single queries alike, and
// a store opened later shows what was committed meanwhile.
func TestAHeldReadKeepsItsMomentWhileAServeWrites(t *testing.T) {
	root, s := heldFixture(t)
	if err := s.UseLog(t.Context()); err != nil {
		t.Fatal(err)
	}
	reader := readHeld(t, root)
	for want := 1; want <= 3; want++ {
		if err := s.CreatePage(t.Context(), string(rune('a'+want))); err != nil {
			t.Fatal(err)
		}
		if n := pagesInTx(t, reader); n != 1 {
			t.Fatalf("a transaction of a held read saw %d pages", n)
		}
		assertCount(t, reader, "SELECT count(*) FROM pages", 1)
	}
	if n := pagesInTx(t, readHeld(t, root)); n != 4 {
		t.Fatalf("a later read saw %d pages", n)
	}
}

// Without a serve the space has a rollback journal: a write waits for the read
// and then lands.
func TestAHeldReadMakesAWriteWaitWithoutALog(t *testing.T) {
	root, s := heldFixture(t)
	reader := readHeld(t, root)
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := s.CreatePage(short, "early"); err == nil {
		t.Fatal("a write landed during a held read")
	}
	if n := pagesInTx(t, reader); n != 1 {
		t.Fatalf("the held read saw %d pages", n)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.CreatePage(t.Context(), "late"); err != nil {
		t.Fatal(err)
	}
	assertCount(t, s, "SELECT count(*) FROM pages", 2)
}

// A new connection would show another moment, so a held read that lost its own
// ends instead.
func TestAHeldReadNeverContinuesOnAnotherConnection(t *testing.T) {
	root, s := heldFixture(t)
	reader := readHeld(t, root)
	reader.db.SetMaxIdleConns(-1) // closes the idle connection
	if _, err := reader.db.BeginTx(t.Context(), nil); err == nil {
		t.Fatal("a held read went on with another connection")
	}
	if err := s.HoldRead(t.Context()); err == nil {
		t.Fatal("a writer was held")
	}
}

func heldFixture(t *testing.T) (string, *Store) {
	t.Helper()
	root := t.TempDir()
	s, err := Open(t.Context(), root, func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.CreatePage(t.Context(), "page"); err != nil {
		t.Fatal(err)
	}
	return root, s
}

func readHeld(t *testing.T, root string) *Store {
	t.Helper()
	s, err := Read(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.HoldRead(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func pagesInTx(t *testing.T, s *Store) (n int) {
	t.Helper()
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	}()
	if err := tx.QueryRowContext(t.Context(), "SELECT count(*) FROM pages").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
