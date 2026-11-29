package workspace

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestWorkspaceBuiltinCodecAndGenerationInventory(t *testing.T) {
	wire := []byte(`{"version":1,"host":"pty","capturedAtMs":7,"members":[{"cwd":null,"identity":{"id":"same","name":"Worker","lifetime":"saved","binding":"first","harness":null,"session":null,"mode":null,"channel":false}},{"cwd":"/tmp/private","identity":{"id":"same","name":"Worker","lifetime":"saved","binding":"second","harness":"codex","session":null,"mode":null,"channel":null}}]}`)
	snapshot, err := DecodeBuiltin(wire)
	if err != nil || snapshot.agents() != 1 || len(snapshot.Members) != 2 {
		t.Fatalf("built-in fixture = %+v, %v", snapshot, err)
	}
	encoded, err := EncodeBuiltin(snapshot)
	if err != nil || !bytes.Equal(wire, encoded) {
		t.Fatalf("native wire round trip = %s, %v", encoded, err)
	}
	snapshot.Members[1].Identity.Binding = "first"
	if _, err := EncodeBuiltin(snapshot); err == nil {
		t.Fatal("accepted second member with the same binding")
	}

	root := home.Root{Dir: t.TempDir()}
	store := filepath.Join(root.Dir, "workspace", "pty")
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	digest := digestHex(wire)
	id := "g:" + digest
	if err := os.WriteFile(filepath.Join(store, "auto-"+digest+".json"), wire, 0600); err != nil {
		t.Fatal(err)
	}
	index := func(agents int) []byte {
		return fmt.Appendf(nil, `{"version":1,"protected":%q,"entries":[{"id":%q,"capturedAtMs":7,"panes":2,"agents":%d,"shrink":false}]}`, id, id, agents)
	}
	path := filepath.Join(store, "generations.json")
	if err := os.WriteFile(path, index(1), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := InventoryBuiltin(root)
	if err != nil || len(rows) != 1 || rows[0].Generation == nil || *rows[0].Generation != id ||
		!rows[0].Protected || rows[0].Panes != 2 || rows[0].Agents != 1 {
		t.Fatalf("built-in inventory = %+v, %v", rows, err)
	}
	for _, selector := range []string{"", id} {
		doc, err := AcquireBuiltin(root, selector)
		if err != nil || !bytes.Equal(doc.bytes, wire) || doc.entry.Generation == nil ||
			*doc.entry.Generation != id || !doc.entry.Protected {
			t.Fatalf("acquire %q = %+v, %v", selector, doc.entry, err)
		}
		if selector != "" && (doc.entry.Name == nil || *doc.entry.Name != selector) {
			t.Fatalf("explicit generation selector = %+v", doc.entry)
		}
	}
	if err := os.WriteFile(path, index(2), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InventoryBuiltin(root); err == nil {
		t.Fatal("accepted generation with mismatched distinct-member count")
	}
}

// The action order follows native builtin.rs::the_preview_uses_current_durable_state_never_the_recorded_annotation.
func TestWorkspaceBuiltinPreviewUsesCurrentDurableState(t *testing.T) {
	base := t.TempDir()
	gone := filepath.Join(base, "gone")
	stale := uint64(2)
	remembered := &core.ResumeSession{Driver: "codex", Mode: "independent", ProviderSession: "session"}
	staleSession := *remembered
	staleSession.StaleAtMs = &stale
	for _, test := range []struct {
		action string
		active bool
		live   pty.MemberState
		cwd    *string
		saved  *core.ResumeSession
	}{
		{action: "identity_missing", cwd: &base},
		{action: "live", active: true, live: pty.MemberRunning, cwd: &base, saved: remembered},
		{action: "folder_missing", active: true, cwd: &gone, saved: remembered},
		{action: "stale_requires_retry", active: true, cwd: &base, saved: &staleSession},
		{action: "resumable", active: true, cwd: &base, saved: remembered},
		{action: "ended", active: true, live: pty.MemberEnded, cwd: &base, saved: remembered},
		{action: "no_remembered_session", active: true, cwd: &base},
	} {
		member := BuiltinMember{Cwd: test.cwd, Identity: SnapshotIdentity{ID: "old-id", Name: "Recorded"}}
		if got := builtinMemberAction(member, test.saved, test.live, test.active); got != test.action {
			t.Errorf("want %q, got %q", test.action, got)
		}
	}
}
