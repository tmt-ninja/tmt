package workspace

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native adapters/src/workspace/tests.rs:614
// logout_keeps_the_full_built_in_baseline_and_an_unchanged_capture_writes_nothing:
// members ending one by one, down to none, are each retained as a smaller
// capture, and none of them becomes the baseline.
func TestWorkspaceBuiltinLogoutKeepsTheFullBaselineDownToNoMembers(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	store := filepath.Join(root.Dir, "workspace", "pty")
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	members := func(at uint64, ids ...string) BuiltinSnapshot {
		snapshot := BuiltinSnapshot{CapturedAtMs: at, Members: []BuiltinMember{}}
		for _, id := range ids {
			snapshot.Members = append(snapshot.Members, BuiltinMember{Identity: SnapshotIdentity{
				ID: id, Name: id, Lifetime: "saved", Binding: "binding-" + id}})
		}
		return snapshot
	}
	publish := func(snapshot BuiltinSnapshot) bool {
		t.Helper()
		published, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) { return snapshot, nil })
		if err != nil {
			t.Fatalf("capture at %d: %v", snapshot.CapturedAtMs, err)
		}
		return published
	}
	if !publish(members(1, "a", "b", "c", "d")) {
		t.Fatal("the first capture was not published")
	}
	index := filepath.Join(store, "generations.json")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if publish(members(2, "a", "b", "c", "d")) {
		t.Fatal("an unchanged capture was published")
	}
	if after, err := os.ReadFile(index); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("an unchanged capture rewrote the index: %v", err)
	}
	for _, step := range []struct {
		at  uint64
		ids []string
	}{{3, []string{"a", "b", "c"}}, {4, []string{"a", "b"}}, {5, []string{"a"}}, {6, nil}} {
		if !publish(members(step.at, step.ids...)) {
			t.Fatalf("the capture with %d members was not retained", len(step.ids))
		}
	}
	baseline, err := AcquireBuiltin(root, "")
	full := members(1, "a", "b", "c", "d")
	full.Listed = true
	want, encodeErr := EncodeBuiltin(full)
	if err != nil || encodeErr != nil || !baseline.entry.Protected || !bytes.Equal(bytes.TrimSuffix(baseline.bytes, []byte("\n")), want) {
		t.Fatalf("the baseline after logout = %s (%+v, %v, %v), want all four members", baseline.bytes, baseline.entry, err, encodeErr)
	}
	listed, err := InventoryBuiltin(root)
	if err != nil || len(listed) == 0 || listed[0].Panes != 0 || !listed[0].Shrink {
		t.Fatalf("the newest listed capture = %+v, %v; want no members, marked as smaller", listed, err)
	}
}
