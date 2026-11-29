package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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

func TestWorkspaceBuiltinPublicationProtectsMissingMembersAndAddsNewOnes(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	storePath := filepath.Join(root.Dir, "workspace", "pty")
	if err := os.MkdirAll(storePath, 0700); err != nil {
		t.Fatal(err)
	}
	build := func(at uint64, ids ...string) BuiltinSnapshot {
		var snapshot BuiltinSnapshot
		snapshot.CapturedAtMs = at
		for _, id := range ids {
			snapshot.Members = append(snapshot.Members, BuiltinMember{Identity: SnapshotIdentity{
				ID: id, Name: id, Lifetime: "saved", Binding: "binding-" + id,
			}})
		}
		return snapshot
	}
	legacy, err := EncodeBuiltin(build(1, "a", "b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	legacy = append(legacy, '\n')
	if err := os.WriteFile(filepath.Join(storePath, "latest.json"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	publish := func(snapshot BuiltinSnapshot, want bool) {
		t.Helper()
		got, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) {
			return snapshot, nil
		})
		if got != want || err != nil {
			t.Fatalf("published = %v, want %v, error = %v", got, want, err)
		}
	}
	// Main Rust builtin.rs::a_member_started_after_an_unexplained_end_joins_the_baseline.
	publish(build(2, "a", "b"), true)
	id := "g:" + digestHex(legacy)
	first, err := AcquireBuiltin(root, "")
	if err != nil || first.entry.Generation == nil || *first.entry.Generation != id ||
		!first.entry.Protected || !bytes.Equal(first.bytes, legacy) {
		t.Fatalf("one unexplained exit changed baseline: %+v, %v", first.entry, err)
	}
	publish(build(3, "a", "b"), false)
	publish(build(4, "a", "b", "d"), true)
	next, err := AcquireBuiltin(root, "")
	want, encodeErr := EncodeBuiltin(build(4, "a", "b", "c", "d"))
	if err != nil || encodeErr != nil || !next.entry.Protected || next.entry.Shrink || !bytes.Equal(next.bytes, want) {
		t.Fatalf("new member did not join protected baseline: %s, %v, %v", next.bytes, err, encodeErr)
	}
}

func TestWorkspaceBuiltinEventChecksPolicyAndPrivateStoreBeforeCapture(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	captureCalls := 0
	capture := func(ctx context.Context) (BuiltinSnapshot, error) {
		captureCalls++
		return BuiltinSnapshot{CapturedAtMs: 1}, ctx.Err()
	}
	if err := os.WriteFile(root.Config, []byte(`{"workspace":{"snapshotEnabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if published, err := publishBuiltinEvent(t.Context(), root, capture); published || err != nil || captureCalls != 0 {
		t.Fatalf("disabled built-in event = %v, %v; calls %d", published, err, captureCalls)
	}
	workspace := filepath.Join(dir, "workspace")
	if _, err := os.Lstat(workspace); !os.IsNotExist(err) {
		t.Fatalf("disabled capture created store: %v", err)
	}
	if err := os.Remove(root.Config); err != nil {
		t.Fatal(err)
	}
	foreign := t.TempDir()
	if err := os.Symlink(foreign, workspace); err != nil {
		t.Fatal(err)
	}
	if published, err := publishBuiltinEvent(t.Context(), root, capture); published || err == nil || captureCalls != 0 {
		t.Fatalf("symlinked store admitted event = %v, %v; calls %d", published, err, captureCalls)
	}
	if _, err := os.Lstat(filepath.Join(foreign, "pty")); !os.IsNotExist(err) {
		t.Fatalf("creation followed the symlink: %v", err)
	}
	if err := os.Remove(workspace); err != nil {
		t.Fatal(err)
	}
	if published, err := publishBuiltinEvent(t.Context(), root, capture); !published || err != nil || captureCalls != 1 {
		t.Fatalf("built-in event bootstrap = %v, %v; calls %d", published, err, captureCalls)
	}
	locked, err := openPublicationKey(root, builtinStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.close()
	if published, err := publishBuiltinEvent(t.Context(), root, capture); published || err != nil || captureCalls != 1 {
		t.Fatalf("contended event = %v, %v; calls %d", published, err, captureCalls)
	}
}

func TestWorkspaceBuiltinEventDiscardsAnObservationThatSpentItsBudget(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	initial := BuiltinSnapshot{CapturedAtMs: 5}
	if got, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) {
		return initial, nil
	}); !got || err != nil {
		t.Fatalf("initial capture = %v, %v", got, err)
	}
	indexPath := filepath.Join(dir, "workspace", "pty", "generations.json")
	index, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got, err := publishBuiltinEvent(ctx, root, func(context.Context) (BuiltinSnapshot, error) {
		cancel()
		return BuiltinSnapshot{CapturedAtMs: 6, Members: []BuiltinMember{
			{Identity: SnapshotIdentity{ID: "new", Name: "New", Lifetime: "saved", Binding: "new-binding"}},
		}}, nil
	})
	if got || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled capture = %v, %v", got, err)
	}
	if after, err := os.ReadFile(indexPath); err != nil || !bytes.Equal(after, index) {
		t.Fatalf("cancelled capture changed generations: %s, %v", after, err)
	}
	latest, err := AcquireBuiltin(root, "")
	if err != nil || latest.snapshot.CapturedAtMs != initial.CapturedAtMs || len(latest.snapshot.Members) != 0 {
		t.Fatalf("cancelled capture changed the preferred snapshot: %+v, %v", latest.snapshot, err)
	}
}

func TestWorkspaceBuiltinCaptureEventLeavesAnAbsentDatabaseAbsent(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json"),
		Database: filepath.Join(dir, flavor.DatabaseName)}
	if published, err := CaptureBuiltinEvent(t.Context(), root); !published || err != nil {
		t.Fatalf("first event = %v, %v", published, err)
	}
	document, err := AcquireBuiltin(root, "")
	if err != nil || !document.entry.Protected || document.entry.Generation == nil ||
		len(document.snapshot.Members) != 0 {
		t.Fatalf("empty built-in capture = %+v, %v", document.entry, err)
	}
	if published, err := CaptureBuiltinEvent(t.Context(), root); published || err != nil {
		t.Fatalf("repeated empty event = %v, %v", published, err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Lstat(root.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("optional capture created storage %q: %v", suffix, err)
		}
	}
}
