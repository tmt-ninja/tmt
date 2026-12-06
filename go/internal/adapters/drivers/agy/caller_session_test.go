package agy_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Native drivers/agy.rs caller_session::verify_root has no unit test; this
// pins its branches: a recorded child conversation is not root, while a
// missing database or an unrecorded conversation proves nothing and passes.
func TestAgyCallerSessionRefusesOnlyARecordedChildConversation(t *testing.T) {
	const conversation = "4a7e2c1d-0b3f-4e5a-9c8d-1f2e3d4c5b6a"
	appData := filepath.Join(t.TempDir(), "agy")
	env := runtime.ProviderEnvironment{Cwd: appData, Home: appData, Lookup: func(name string) (string, bool) {
		return appData, name == "ANTIGRAVITY_APP_DATA_DIR"
	}}
	verify := func() error {
		return agy.VerifyCallerSessionRoot(t.Context(), core.CallerSession{Session: conversation}, env, storage.AgyConversationIsChild)
	}
	if err := verify(); err != nil {
		t.Fatalf("missing database: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(appData, "conversation_summaries.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verify(); !errors.Is(err, core.CallerSessionIndexUnavailable) {
		t.Fatalf("directory database: %v", err)
	}
	if err := os.Remove(filepath.Join(appData, "conversation_summaries.db")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(appData, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE conversation_summaries
		(conversation_id TEXT, parent_conversation_id TEXT, nesting_depth INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err != nil {
		t.Fatalf("unrecorded conversation: %v", err)
	}
	for _, row := range []struct {
		parent any
		depth  any
		want   error
	}{{nil, nil, nil}, {"", 0, nil}, {"parent", 0, core.CallerSessionNotRoot}, {nil, 1, core.CallerSessionNotRoot}} {
		if _, err := db.ExecContext(t.Context(), "DELETE FROM conversation_summaries"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO conversation_summaries VALUES(?, ?, ?)", conversation, row.parent, row.depth); err != nil {
			t.Fatal(err)
		}
		if err := verify(); !errors.Is(err, row.want) && (err != nil || row.want != nil) {
			t.Fatalf("parent %v depth %v: %v", row.parent, row.depth, err)
		}
	}
	marker := agy.CallerSessionMarker(func(string) (string, bool) { return conversation, true })
	if marker.State != core.CallerSessionValid || marker.Session.Session != conversation {
		t.Fatalf("marker = %+v", marker)
	}
	if marker := agy.CallerSessionMarker(func(string) (string, bool) { return "conversation", true }); marker.State != core.CallerSessionInvalid {
		t.Fatalf("invalid marker = %+v", marker)
	}
}
