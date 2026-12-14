package ops

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// checklistFixture is checklist/test_support.rs Fixture: a Python fake
// Core whose model.json holds the room, its members and the caller.
type checklistFixture struct {
	t    *testing.T
	root string
	core *Core
}

func newChecklistFixture(t *testing.T) *checklistFixture {
	t.Helper()
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	model := Obj("roomId", clRoom, "roomName", "squad-product", "roomRetired", false, "user", clUser, "caller", clWorker,
		"retired", []any{}, "absent", []any{}, "removed", []any{}, "lead", clLead, "calls", []any{}, "lockedReads", Num(0),
		"members", []any{Obj("id", clUser, "name", "Ben", "lifetime", "saved"), Obj("id", clLead, "name", "Lead", "lifetime", "saved"),
			Obj("id", clWorker, "name", "Worker", "lifetime", "saved")},
		"pending", "waiting", "agentState", "busy", "requests", []any{"unchanged request"})
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("model.json", Encode(model))
	write("ops.toml", "")
	for _, name := range []string{"pending", "agent-state", "requests", "config.json"} {
		write(name, "untouched "+name+"\n")
	}
	script, err := os.ReadFile("testdata/checklist_core.py")
	if err != nil {
		t.Fatal(err)
	}
	write("core.py", string(script))
	executable := filepath.Join(root, "tmt")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexec python3 '"+filepath.Join(root, "core.py")+"' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return &checklistFixture{t, root, &Core{executable: executable}}
}

func (f *checklistFixture) model() *Object {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, "model.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	return decodeText(f.t, string(data)).(*Object)
}

// change edits the model; the fake Core runs one call at a time, so no lock is needed here.
func (f *checklistFixture) change(edit func(*Object)) {
	f.t.Helper()
	model := f.model()
	edit(model)
	temp := filepath.Join(f.root, "model.go.tmp")
	if err := os.WriteFile(temp, []byte(Encode(model)), 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(temp, filepath.Join(f.root, "model.json")); err != nil {
		f.t.Fatal(err)
	}
}

func (f *checklistFixture) service() *ChecklistService {
	f.t.Helper()
	service, err := NewChecklistService(f.core, clRoom)
	if err != nil {
		f.t.Fatal(err)
	}
	return service
}

func (f *checklistFixture) manager() *ChecklistService {
	f.change(func(m *Object) { m.Set("caller", clLead) })
	return f.service()
}

func (f *checklistFixture) conversation(member string) *ChecklistService {
	f.t.Helper()
	service, err := ConversationChecklistService(f.core, clRoom, ChecklistID(member))
	if err != nil {
		f.t.Fatal(err)
	}
	return service
}

func (f *checklistFixture) bytes() []byte {
	f.t.Helper()
	db, refusal := OpenExistingStateDatabase(filepath.Join(f.root, "ops"))
	if refusal != nil || db == nil {
		f.t.Fatalf("open checklist fixture: %v", refusal)
	}
	defer db.Close()
	var body []byte
	if refusal := db.Snapshot(func(tx *extstate.Tx) error {
		return tx.QueryRowContext(f.t.Context(), "SELECT body FROM documents WHERE kind = 'checklist' AND key = ?1", clRoom).Scan(&body)
	}); refusal != nil {
		f.t.Fatal(refusal)
	}
	return body
}

func (f *checklistFixture) literal() *Object { return decodeText(f.t, string(f.bytes())).(*Object) }

func (f *checklistFixture) opsExists() bool {
	_, err := os.Stat(filepath.Join(f.root, "ops"))
	return err == nil
}

func sameBytes(a, b []byte) bool { return bytes.Equal(a, b) }
