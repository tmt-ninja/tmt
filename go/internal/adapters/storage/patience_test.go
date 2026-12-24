package storage_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// A start waits for a store that another command holds for longer than one
// wait, and runs its write once. Without patience the write gives up.
func TestAPatientWriteOutwaitsABusyStore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	holder, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	conn, err := holder.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	patient := storage.WithPatience(ctx, time.Now().Add(30*time.Second), nil)
	type result struct {
		runs int
		err  error
	}
	write := func(ctx context.Context) <-chan result {
		done := make(chan result, 1)
		go func() {
			var got result
			store, err := storage.Open(ctx, root)
			if err == nil {
				err = store.Write(ctx, func(ports.StoreTx) error { got.runs++; return nil })
				_ = store.Close()
			}
			got.err = err
			done <- got
		}()
		return done
	}
	renewed := storage.WithPatience(ctx, time.Now(), nil)
	storage.RenewPatience(renewed, time.Now().Add(30*time.Second))
	storage.RenewPatience(ctx, time.Now()) // has none
	waits, waitsToo := write(patient), write(renewed)
	gives := write(storage.WithoutPatience(patient))
	off := write(storage.WithPatience(ctx, time.Now().Add(30*time.Second), func() bool { return false }))
	if got := <-gives; !storage.IsBusy(got.err) || got.runs != 0 {
		t.Errorf("without patience: %+v", got)
	}
	if got := <-off; !errors.Is(got.err, storage.ErrNotWanted) || got.runs != 0 {
		t.Errorf("called off: %+v", got)
	}
	select {
	case got := <-waits:
		t.Fatalf("the patient write ended while the store was held: %+v", got)
	case <-time.After(time.Second):
	}
	if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	for _, done := range []<-chan result{waits, waitsToo} {
		if got := <-done; got.err != nil || got.runs != 1 {
			t.Errorf("with patience: %+v", got)
		}
	}
}
