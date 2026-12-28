package storage

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// A caller that ends in the middle of a transaction gets the reason of its own
// end, and nothing is written. The test waits inside the transaction until
// database/sql has rolled it back, so each commit comes after that.
func TestATransactionWhoseCallerEndedSaysSo(t *testing.T) {
	store, err := Open(t.Context(), testRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for name, readOnly := range map[string]bool{"write": false, "read": true} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := store.transact(ctx, readOnly, func(r records) error {
				if !readOnly {
					if _, err := r.exec("CREATE TABLE cut_off (id INTEGER)"); err != nil {
						return err
					}
				}
				cancel()
				for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
					if _, err := r.tx.ExecContext(context.Background(), "SELECT 1"); errors.Is(err, sql.ErrTxDone) {
						return nil
					}
					if time.Now().After(deadline) {
						t.Fatal("the transaction was not rolled back")
					}
				}
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("the end of the caller was reported as %v", err)
			}
			var tables int
			if err := store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE name='cut_off'").Scan(&tables); err != nil || tables != 0 {
				t.Fatalf("%d tables of the cut off write, %v", tables, err)
			}
		})
	}
	t.Run("another reason", func(t *testing.T) {
		if err := store.transact(t.Context(), false, func(r records) error { return r.tx.Rollback() }); !errors.Is(err, sql.ErrTxDone) {
			t.Fatalf("a lost transaction was reported as %v", err)
		}
	})
}
