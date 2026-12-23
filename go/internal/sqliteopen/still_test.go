package sqliteopen

import (
	"errors"
	"path/filepath"
	"testing"
)

// Transactions and queries inside During see one moment while another
// connection commits, and the next one after it sees the commits.
func TestDuringKeepsOneMoment(t *testing.T) {
	for _, journal := range []string{"WAL", "DELETE"} {
		t.Run(journal, func(t *testing.T) {
			directory, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dsn := fixtureDSN(filepath.Join(directory, "space.db"))
			writer := openFixture(t, dsn.String())
			writer.SetMaxOpenConns(1)
			fixtureExec(t, writer, "PRAGMA journal_mode="+journal+"; CREATE TABLE proof(value INTEGER); INSERT INTO proof VALUES(1)")
			dsn.RawQuery += "&mode=ro&_txlock=immediate"
			db, err := OpenStill(configuredFixture(t, dsn, Options{NoFollow: true}))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			add := func() error {
				_, err := writer.ExecContext(t.Context(), "INSERT INTO proof VALUES(1)")
				return err
			}
			want := 1
			for range 2 {
				if err := During(t.Context(), db, func() error {
					for range 3 {
						// With a rollback journal the writer waits for the reader.
						if err := add(); (err == nil) != (journal == "WAL") {
							t.Fatalf("a write beside the reader: %v", err)
						}
						tx, err := db.BeginTx(t.Context(), nil)
						if err != nil {
							t.Fatal(err)
						}
						var sum int
						if err := tx.QueryRowContext(t.Context(), "SELECT sum(value) FROM proof").Scan(&sum); err != nil || sum != want {
							t.Fatalf("read %d in the moment of %d: %v", sum, want, err)
						}
						if err := tx.Rollback(); err != nil {
							t.Fatal(err)
						}
						checkSum(t, db, want)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if err := add(); err != nil {
					t.Fatalf("the moment did not end: %v", err)
				}
				want++
				if journal == "WAL" {
					want += 3
				}
				checkSum(t, db, want)
			}
			// What read finds wrong comes back as it is, and ends the moment.
			damage := errors.New("damage")
			if err := During(t.Context(), db, func() error { return damage }); err != damage {
				t.Fatal(err)
			}
			if err := add(); err != nil {
				t.Fatalf("the moment outlived its error: %v", err)
			}
		})
	}
}

// Two moments must not pass for one.
func TestDuringReportsALostMoment(t *testing.T) {
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dsn := fixtureDSN(filepath.Join(directory, "space.db"))
	db, err := OpenStill(configuredFixture(t, dsn, Options{NoFollow: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := During(t.Context(), db, func() error {
		_, err := db.ExecContext(t.Context(), "ROLLBACK")
		return err
	}); err == nil {
		t.Fatal("a read that lost its moment passed")
	}
	plain := openFixture(t, dsn.String())
	if err := During(t.Context(), plain, func() error { return nil }); err == nil {
		t.Fatal("a database without OpenStill took a moment")
	}
}
