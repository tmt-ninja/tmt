package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native adapters/src/workspace/tests.rs:691
// built_in_named_saves_list_and_remove_beside_the_generations: a named save
// of the built-in store is listed after its generation, a second save under
// the name is refused, a tmux reader never admits the built-in store's
// bytes, and removing the name leaves the generation.
func TestWorkspaceBuiltinNamedSavesListAndRemoveBesideTheGenerations(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	if listed, err := InventoryBuiltin(root); err != nil || len(listed) != 0 {
		t.Fatalf("an absent store lists %+v, %v", listed, err)
	}
	one := BuiltinSnapshot{CapturedAtMs: 1, Members: []BuiltinMember{{Identity: SnapshotIdentity{
		ID: "a", Name: "a", Lifetime: "saved", Binding: "binding-a"}}}}
	if published, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) { return one, nil }); err != nil || !published {
		t.Fatalf("the capture = %v, %v", published, err)
	}
	const name = "before-reboot"
	entry, err := SaveBuiltinNamed(root, name)
	if err != nil || entry.Panes != 1 || entry.Agents != 1 {
		t.Fatalf("the save = %+v, %v; want one member, one agent", entry, err)
	}
	if _, err := SaveBuiltinNamed(root, name); !errors.Is(err, ErrSnapshotExists) {
		t.Fatalf("a second save under the name = %v, want it refused as existing", err)
	}
	listed, err := InventoryBuiltin(root)
	if err != nil || len(listed) != 2 || listed[1].Name == nil || *listed[1].Name != name || listed[0].Name != nil {
		t.Fatalf("the list = %+v, %v; want the generation, then the name", listed, err)
	}
	store, err := openStoreKey(root, builtinStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := readBuiltinDocument(store, "saved-"+name+".json"); err != nil {
		t.Fatalf("the built-in reader on its own save: %v", err)
	}
	if document, err := acquireSnapshot(store, "/tmp/example/socket", "saved-"+name+".json"); err == nil {
		t.Fatalf("a tmux reader admitted the built-in store's bytes: %s", document.Bytes)
	}
	if err := RemoveBuiltinNamed(root, name); err != nil {
		t.Fatal(err)
	}
	if listed, err := InventoryBuiltin(root); err != nil || len(listed) != 1 || listed[0].Name != nil {
		t.Fatalf("the list after the removal = %+v, %v; want the generation alone", listed, err)
	}
}
