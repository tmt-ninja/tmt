package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

type failingWriteStore struct{ ports.Store }

func (failingWriteStore) Write(context.Context, func(ports.StoreTx) error) error {
	return errors.New("cleanup cause")
}

// TestSettleCreationLeavesNativeRowsAndKeepsTheRefusal ports native
// binding/operations.rs abandon_creation and binding_error.rs
// binding_failure: a deterministic refusal leaves the created temporary
// identity retired, an uncertain failure leaves it unretired, and a failed
// cleanup is only a secondary error (tmt-command-output with_secondary_error,
// never rendered), so the refusal is returned unchanged.
func TestSettleCreationLeavesNativeRowsAndKeepsTheRefusal(t *testing.T) {
	name, err := core.ValidateName("Retry")
	if err != nil {
		t.Fatal(err)
	}
	now := func() uint64 { return 1000 }
	for _, row := range []struct {
		failure *outputFailureRow
		retired bool
	}{
		{&outputFailureRow{"PANE_ALREADY_BOUND", 5}, true},
		{&outputFailureRow{"RECONCILIATION_FAILED", 1}, false},
	} {
		root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
		store, err := storage.Open(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		b := bindingCLI{store: store, now: now}
		refusal := bindingFailure(row.failure.code, "refused", row.failure.status)
		if got := b.settleCreation(t.Context(), bindingSelection{name: name}, refusal); got != refusal {
			t.Fatalf("%s: settle replaced the failure: %+v", row.failure.code, got)
		}
		rows := func() string {
			t.Helper()
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var got []string
			result, err := db.QueryContext(t.Context(), `SELECT lifetime, retired_at_ms IS NOT NULL FROM identities WHERE canonical_name='retry'`)
			if err != nil {
				t.Fatal(err)
			}
			defer result.Close()
			for result.Next() {
				var lifetime string
				var retired bool
				if err := result.Scan(&lifetime, &retired); err != nil {
					t.Fatal(err)
				}
				got = append(got, fmt.Sprintf("%s retired=%t", lifetime, retired))
			}
			return strings.Join(got, ",")
		}
		if got, want := rows(), fmt.Sprintf("temporary retired=%t", row.retired); got != want {
			t.Fatalf("%s: rows %q, want %q", row.failure.code, got, want)
		}
		// The same name settles again only while it has no identity.
		_ = b.settleCreation(t.Context(), bindingSelection{name: name}, refusal)
		want := fmt.Sprintf("temporary retired=%t", row.retired)
		if row.retired {
			// A retired row frees the name: native would create again.
			want += "," + want
		}
		if got := rows(); got != want {
			t.Fatalf("%s: second settle rows %q, want %q", row.failure.code, got, want)
		}
	}
	// The creation's own transaction fails: native returns that repository
	// error (binding_failure's RECONCILIATION_FAILED), not the refusal.
	refusal := bindingFailure("PANE_ALREADY_BOUND", "Pane is already bound to another name.", 5)
	b := bindingCLI{store: failingWriteStore{}, now: now}
	if got := b.settleCreation(t.Context(), bindingSelection{name: name}, refusal); got == nil ||
		got.Code != "RECONCILIATION_FAILED" || got.Status != 1 {
		t.Fatalf("a failed creation = %+v, want the repository failure", got)
	}
	// The retire's transaction fails: the creation stays committed and the
	// refusal is returned unchanged (the cleanup is a secondary error).
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	b = bindingCLI{store: &secondWriteFails{Store: store}, now: now}
	if got := b.settleCreation(t.Context(), bindingSelection{name: name}, refusal); got != refusal {
		t.Fatalf("a failed retire changed the refusal: %+v", got)
	}
	var kept bool
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName("retry")
		kept = identity != nil
		return err
	}); err != nil || !kept {
		t.Fatalf("the committed creation is gone after a failed retire: %v", err)
	}
}

type secondWriteFails struct {
	ports.Store
	writes int
}

func (s *secondWriteFails) Write(ctx context.Context, fn func(ports.StoreTx) error) error {
	s.writes++
	if s.writes == 2 {
		return errors.New("cleanup cause")
	}
	return s.Store.Write(ctx, fn)
}

type outputFailureRow struct {
	code   string
	status int
}
