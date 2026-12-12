package ops

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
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
	db.Close()
	raw, _ := sql.Open("sqlite", filepath.Join(root, "ops.db"))
	raw.ExecContext(context.Background(), "INSERT INTO _tmt_state_migrations(version,name,sql) VALUES(3,'future','SELECT 1')")
	raw.Close()
	if _, refusal := OpenExistingStateDatabase(root); refusal == nil || refusal.Cause != StateNewer || !strings.Contains(refusal.Message, "was written by a newer Ops and was not changed") {
		t.Fatal(refusal)
	}
	raw, _ = sql.Open("sqlite", filepath.Join(root, "ops.db"))
	raw.ExecContext(context.Background(), "DELETE FROM _tmt_state_migrations WHERE version = 3; UPDATE _tmt_state_migrations SET name = 'renamed' WHERE version = 2")
	raw.Close()
	if _, refusal := OpenExistingStateDatabase(root); refusal == nil || refusal.Cause != StateFailed {
		t.Fatal(refusal)
	}
}

// The Ops database is shared with native tmt-ops during rollout and
// rollback, so each migration is the native one byte for byte.
func TestStateMigrationSQLMatchesNative(t *testing.T) {
	source, err := os.ReadFile("../../../extensions/tmt-ops/rust/tmt-ops/src/state.rs")
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`(?s)Migration \{\s*name: "([^"]+)",\s*sql: "((?:[^"\\]|\\.)*)",\s*\}`)
	var native []extstate.Migration
	for _, match := range pattern.FindAllStringSubmatch(string(source), -1) {
		sql := strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n").Replace(match[2])
		native = append(native, extstate.Migration{Name: match[1], SQL: sql})
	}
	if len(native) == 0 || !reflect.DeepEqual(native, stateMigrations) {
		t.Fatalf("Go migrations differ from native state.rs:\n%#v\n%#v", stateMigrations, native)
	}
}
