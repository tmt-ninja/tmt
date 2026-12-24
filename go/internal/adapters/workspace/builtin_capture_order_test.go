package workspace

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// The built-in store shares native read_previous and publish_with with the
// tmux store (workspace.rs capture_builtin_event :186-188, :477-537): before
// its capture it reads latest.json, the index and the latest generation, and
// a changed snapshot's publication checks the retained generations and reads
// the protected baseline (generations.rs :203-227). A damaged one refuses
// neither a changed capture nor an explicit stop (#8960).
func TestWorkspaceBuiltinUnchangedCaptureDoesNotCheckTheOtherRetainedGenerations(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, path string){
		"the protected generation is gone": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
		"the protected generation is other bytes": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"version":1}`), 0600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
			members := func(at uint64, ids ...string) BuiltinSnapshot {
				snapshot := BuiltinSnapshot{CapturedAtMs: at, Members: []BuiltinMember{}}
				for _, id := range ids {
					snapshot.Members = append(snapshot.Members, BuiltinMember{Identity: SnapshotIdentity{
						ID: id, Name: id, Lifetime: "saved", Binding: "binding-" + id}})
				}
				return snapshot
			}
			capture := func(snapshot BuiltinSnapshot) (published, captured bool, err error) {
				published, err = publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) {
					captured = true
					return snapshot, nil
				})
				return published, captured, err
			}
			// Four members, then one: the first stays the protected
			// baseline and is not the latest generation.
			for _, snapshot := range []BuiltinSnapshot{members(1, "a", "b", "c", "d"), members(2, "a")} {
				if published, _, err := capture(snapshot); err != nil || !published {
					t.Fatalf("setup capture = %v, %v", published, err)
				}
			}
			store := filepath.Join(root.Dir, "workspace", builtinStoreKey)
			directory, err := os.Open(store)
			if err != nil {
				t.Fatal(err)
			}
			catalogue, err := readCatalogue(directory)
			_ = directory.Close()
			if err != nil || catalogue == nil || len(catalogue.Entries) != 2 || catalogue.Protected == nil ||
				*catalogue.Protected != catalogue.Entries[0].ID {
				t.Fatalf("setup catalogue = %+v, %v; want two generations with the first protected", catalogue, err)
			}
			damage(t, filepath.Join(store, "auto-"+catalogue.Entries[0].ID[2:]+".json"))
			latest := filepath.Join(store, "latest.json")
			before, err := os.ReadFile(latest)
			if err != nil {
				t.Fatal(err)
			}
			// The latest generation is the capture merged with the
			// baseline; the same members again are no change.
			published, captured, err := capture(members(3, "a"))
			if published || !captured || err != nil {
				t.Errorf("an unchanged capture = published %v, captured %v, %v; want the capture taken and nothing published or refused", published, captured, err)
			}
			if after, err := os.ReadFile(latest); err != nil || !bytes.Equal(after, before) {
				t.Errorf("latest.json changed: %v", err)
			}
			published, captured, err = capture(members(4, "a", "e"))
			if !published || !captured || err != nil {
				t.Errorf("a changed capture = published %v, captured %v, %v; want it published", published, captured, err)
			}
			if _, err := ForgetBuiltinMember(t.Context(), root, "a", 5); err != nil {
				t.Errorf("an explicit stop on the damaged baseline = %v", err)
			}
		})
	}
}
