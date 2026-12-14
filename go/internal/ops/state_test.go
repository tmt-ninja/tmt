package ops

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// Ports of state/tests.rs.
func TestAnAbsentStateDatabaseReadsAsNothingAndCreatesNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ops")
	if db, refusal := OpenExistingStateDatabase(root); db != nil || refusal != nil {
		t.Fatal(db, refusal)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created the root")
	}
	os.Mkdir(root, 0o700)
	if db, refusal := OpenExistingStateDatabase(root); db != nil || refusal != nil {
		t.Fatal(db, refusal)
	}
	if _, err := os.Stat(filepath.Join(root, "ops.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created the database")
	}
}

func TestADocumentOverItsLimitIsRefusedAndTheStoredOneStays(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ops")
	db, refusal := OpenStateDatabase(root)
	if refusal != nil {
		t.Fatal(refusal)
	}
	defer db.Close()
	slot := Slot{Kind: "checklist", Key: "k", Limit: 4}
	if err := db.Update(slot, func([]byte) ([]byte, error) { return []byte("ok"), nil }, nil); err != nil {
		t.Fatal(err)
	}
	slot.Limit = 1024 * 1024
	small := Slot{Kind: "checklist", Key: "k", Limit: 4}
	err := db.Update(small, func([]byte) ([]byte, error) { return []byte("too long"), nil }, nil)
	var refused *Refusal
	if !errors.As(err, &refused) || !strings.Contains(refused.Message, "limit") {
		t.Fatal(err)
	}
	if body, _ := db.Read(slot); string(body) != "ok" {
		t.Fatalf("%q", body)
	}
	declined := errors.New("declined")
	if err := db.Update(slot, func([]byte) ([]byte, error) { return nil, declined }, nil); err != declined {
		t.Fatal(err)
	}
}

func TestOnlyANewerHistoryIsReportedAsNewer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ops")
	db, refusal := OpenStateDatabase(root)
	if refusal != nil {
		t.Fatal(refusal)
	}
	defer db.Close()
	changeHistory := func(query string) {
		t.Helper()
		if err := db.store.Write(t.Context(), func(tx *extstate.Tx) error {
			_, err := tx.ExecContext(t.Context(), query)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	changeHistory("INSERT INTO _tmt_state_migrations(version,name,sql) VALUES(3,'future','SELECT 1')")
	if _, refusal := OpenExistingStateDatabase(root); refusal == nil || refusal.Cause != StateNewer || !strings.Contains(refusal.Message, "was written by a newer Ops and was not changed") {
		t.Fatal(refusal)
	}
	changeHistory("DELETE FROM _tmt_state_migrations WHERE version = 3; UPDATE _tmt_state_migrations SET name = 'renamed' WHERE version = 2")
	if _, refusal := OpenExistingStateDatabase(root); refusal == nil || refusal.Cause != StateFailed {
		t.Fatal(refusal)
	}
}

// Frozen from tmt-ops src/state.rs at 6104f22618. An installed Rust
// predecessor must recognize the same migration names and SQL on rollback.
func TestStateMigrationSQLMatchesNative(t *testing.T) {
	raw, err := os.ReadFile("testdata/migrations_native.json")
	if err != nil {
		t.Fatal(err)
	}
	var native []extstate.Migration
	if err := json.Unmarshal(raw, &native); err != nil {
		t.Fatal(err)
	}
	if len(native) == 0 || !reflect.DeepEqual(native, stateMigrations) {
		t.Fatalf("Go migrations differ from the Rust ledger: %#v", stateMigrations)
	}
}
