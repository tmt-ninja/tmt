package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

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
	var saveErr, removeErr error
	// Both wait for the lock; the bubble's clock lets that time pass at once.
	synctest.Test(t, func(*testing.T) {
		_, saveErr = SaveNamed(root, socket, "work")
		removeErr = RemoveNamed(root, socket, "work")
	})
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

// Native adapters/src/workspace/tests.rs:724
// socket_stores_name_each_tmux_store_by_its_recorded_socket_and_never_the_built_in_one:
// the recovery hint's list is empty without a store and with only the
// built-in one, names each tmux store by the socket its document records, in
// order, and leaves out a digest-named directory that holds no document.
func TestWorkspaceRecordedSocketsNameEachTmuxStoreAndNeverTheBuiltInOne(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	if got := RecordedSockets(root); len(got) != 0 {
		t.Fatalf("sockets without a workspace directory = %q", got)
	}
	builtinStoreSteps{t: t, root: root}.publish(1, true, "a")
	if got := RecordedSockets(root); len(got) != 0 {
		t.Fatalf("the built-in store was listed as a socket: %q", got)
	}
	for _, socket := range []string{"/tmp/b.sock", "/tmp/a.sock"} {
		store := filepath.Join(dir, "workspace", digestHex([]byte(socket)))
		if err := os.MkdirAll(store, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(store, "latest.json"), append(snapshotFixture(t, socket, 1, 1), '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A foreign directory with a digest name but no readable document.
	if err := os.Mkdir(filepath.Join(dir, "workspace", digestHex([]byte("/tmp/foreign.sock"))), 0700); err != nil {
		t.Fatal(err)
	}
	if got := RecordedSockets(root); !slices.Equal(got, []string{"/tmp/a.sock", "/tmp/b.sock"}) {
		t.Fatalf("recorded sockets = %q", got)
	}
}

// #9487: a provider hook captures the workspace under the same lock, so a save
// or a removal that a person asks for waits for it.
func TestNamedSnapshotsWaitForACapture(t *testing.T) {
	root, socket, store := namedFixture(t)
	if err := os.WriteFile(filepath.Join(store, "latest.json"), snapshotFixture(t, socket, 2, 1), 0600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name   string
		change func() error
	}{
		{"save", func() error { _, err := SaveNamed(root, socket, "work"); return err }},
		{"remove", func() error { return RemoveNamed(root, socket, "work") }},
	} {
		capture, err := openPublicationKey(root, digestHex([]byte(socket)))
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- step.change() }()
		select {
		case err := <-done:
			t.Errorf("%s did not wait: %v", step.name, err)
			capture.close()
			continue
		case <-time.After(200 * time.Millisecond):
		}
		capture.close()
		if err := <-done; err != nil {
			t.Errorf("%s after the capture: %v", step.name, err)
		}
	}
}
