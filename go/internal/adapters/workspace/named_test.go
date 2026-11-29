package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func namedFixture(t *testing.T) (home.Root, string, string) {
	t.Helper()
	root := home.Root{Dir: t.TempDir()}
	socket := filepath.Join(root.Dir, "fixture.sock")
	store := filepath.Join(root.Dir, "workspace", digestHex([]byte(socket)))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	return root, socket, store
}

func TestWorkspaceNamedCopyIsExactPrivateAndIndependentOfLatest(t *testing.T) {
	root, socket, store := namedFixture(t)
	data := append(snapshotFixture(t, socket, 3, 1), '\n')
	latest := filepath.Join(store, "latest.json")
	if err := os.WriteFile(latest, data, 0600); err != nil {
		t.Fatal(err)
	}
	// Save follows the latest projection even when an index is present.
	index := []byte("independent generation index")
	if err := os.WriteFile(filepath.Join(store, "generations.json"), index, 0600); err != nil {
		t.Fatal(err)
	}
	entry, err := SaveNamed(root, socket, "work")
	if err != nil || entry.Name == nil || *entry.Name != "work" ||
		entry.Digest != digestHex(data) || entry.CapturedAtMs != 3 || entry.Panes != 1 || entry.Agents != 1 {
		t.Fatalf("save = %+v, %v", entry, err)
	}
	saved := filepath.Join(store, "saved-work.json")
	info, err := os.Stat(saved)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("copy is not private: %v, %v", info, err)
	}
	next := snapshotFixture(t, socket, 4, 1)
	if err := os.WriteFile(latest, next, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveNamed(root, socket, "work"); !errors.Is(err, ErrSnapshotExists) {
		t.Fatalf("overwrote immutable copy: %v", err)
	}
	if _, err := SaveNamed(root, socket, "neighbor"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(saved); err != nil || !bytes.Equal(data, got) {
		t.Fatalf("copy was changed: %v", err)
	}
	if err := RemoveNamed(root, socket, "work"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveNamed(root, socket, "work"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted snapshot still exists: %v", err)
	}
	for file, want := range map[string][]byte{
		"latest.json": next, "saved-neighbor.json": next, "generations.json": index,
	} {
		got, err := os.ReadFile(filepath.Join(store, file))
		if err != nil || !bytes.Equal(want, got) {
			t.Errorf("rm changed %s: %v", file, err)
		}
	}
}

func TestWorkspaceNamedMutationRefusesConflictsAndUnownedDocuments(t *testing.T) {
	root, socket, store := namedFixture(t)
	latest := filepath.Join(store, "latest.json")
	if err := os.WriteFile(latest, snapshotFixture(t, socket, 2, 1), 0600); err != nil {
		t.Fatal(err)
	}
	dir, err := openSocketStore(root, socket)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	lock, err := sys.OpenEntryNoFollow(dir, "publication.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if locked, err := sys.TryLockExclusive(lock); err != nil || !locked {
		lock.Close()
		t.Fatalf("fixture lock: %t, %v", locked, err)
	}
	_, saveErr := SaveNamed(root, socket, "work")
	removeErr := RemoveNamed(root, socket, "work")
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(saveErr, ErrSnapshotBusy) || !errors.Is(removeErr, ErrSnapshotBusy) {
		t.Fatalf("save and rm did not serialize: %v, %v", saveErr, removeErr)
	}
	if err := os.Symlink(latest, filepath.Join(store, "saved-link.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveNamed(root, socket, "link"); !errors.Is(err, ErrSnapshotExists) {
		t.Fatalf("save did not refuse an occupied symlink: %v", err)
	}
	for name, body := range map[string][]byte{
		"foreign": snapshotFixture(t, socket+"-other", 2, 1),
		"invalid": []byte("{"),
	} {
		if err := os.WriteFile(filepath.Join(store, "saved-"+name+".json"), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"link", "foreign", "invalid"} {
		if err := RemoveNamed(root, socket, name); err == nil {
			t.Errorf("deleted unowned document %q", name)
		}
		if _, err := os.Lstat(filepath.Join(store, "saved-"+name+".json")); err != nil {
			t.Errorf("unowned document %q was changed: %v", name, err)
		}
	}
	for i := 0; i < maxNamedSnapshots-3; i++ {
		if _, err := SaveNamed(root, socket, fmt.Sprintf("copy-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := SaveNamed(root, socket, "overflow"); !errors.Is(err, ErrSnapshotLimit) {
		t.Fatalf("named snapshot cap: %v", err)
	}
	entries, err := os.ReadDir(store)
	if err != nil || len(entries) != maxNamedSnapshots+2 {
		t.Fatalf("refusals left partial files: %v, %v", entries, err)
	}
}
