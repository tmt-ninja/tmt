package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func (w *owedWorld) write(name, text string) {
	w.t.Helper()
	if err := os.WriteFile(w.file(name), []byte(text), 0600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *owedWorld) catalogue() *Catalogue {
	w.t.Helper()
	catalogue, err := ReadCatalogue(w.root, owedSocket)
	if err != nil {
		w.t.Fatal(err)
	}
	return catalogue
}

// restored is whom a plain restore of the tmux store brings back.
func (w *owedWorld) restored() string {
	w.t.Helper()
	document, err := Acquire(w.root, owedSocket, "", "")
	if err != nil {
		w.t.Fatal(err)
	}
	first := Source{Host: "tmux", Socket: owedSocket, Document: document}
	var names []string
	for _, source := range append([]Source{first}, Rest(w.root, first)...) {
		for _, member := range source.Members() {
			names = append(names, member.Name)
		}
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

// damagedNames are the listed files, without the part that depends on bytes.
func damagedNames(files []DamagedFile) (names []string) {
	for _, file := range files {
		name, _, aside := strings.Cut(filepath.Base(file.File), setAsideMark)
		if aside {
			name += " aside"
		}
		if strings.HasPrefix(name, "auto-") {
			name = "auto"
		}
		names = append(names, name+" "+file.Problem)
	}
	return names
}

// One damaged file, whichever it is, stops no later save (#8960).
func TestADamagedFileStopsNoLaterSave(t *testing.T) {
	saves := func(w *owedWorld) {
		w.save(owedServerA, "a", "b", "c") // stays protected
		w.save(owedServerB, "a")
		w.save(owedServerB, "a", "b")
	}
	for name, test := range map[string]struct {
		damage        func(w *owedWorld)
		before, after []string
	}{
		"latest.json": {func(w *owedWorld) { w.write(latestFile, "{") },
			[]string{"latest.json unreadable"}, []string{"latest.json aside unreadable"}},
		"the index": {func(w *owedWorld) { w.write(indexFile, "{") },
			[]string{"generations.json unreadable"}, []string{"generations.json aside unreadable"}},
		"the protected generation": {func(w *owedWorld) { w.write(w.catalogue().Entries[0].file(), "{") },
			[]string{"auto unreadable"}, []string{"auto unreadable"}},
		"a generation that is gone": {func(w *owedWorld) {
			if err := os.Remove(w.file(w.catalogue().Entries[0].file())); err != nil {
				w.t.Fatal(err)
			}
		}, []string{"auto missing"}, []string{"auto missing"}},
		"a generation between": {func(w *owedWorld) { w.write(w.catalogue().Entries[1].file(), "{") },
			[]string{"auto unreadable"}, []string{"auto unreadable"}},
		"the newest generation": {func(w *owedWorld) { w.write(w.catalogue().Entries[2].file(), "{") },
			[]string{"auto unreadable"}, []string{"auto unreadable"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newOwedWorld(t)
			saves(w)
			readable := make(map[string]string)
			test.damage(w)
			for _, entry := range w.catalogue().Entries {
				if data, err := os.ReadFile(w.file(entry.file())); err == nil && string(data) != "{" {
					readable[entry.file()] = string(data)
				}
			}
			if got := damagedNames(DamagedFiles(w.root, "tmux", owedSocket)); !slices.Equal(got, test.before) {
				t.Errorf("damaged = %q, want %q", got, test.before)
			}
			if entries, err := Inventory(w.root, owedSocket); err != nil || len(entries) != len(readable) {
				t.Errorf("listed %d of %d readable files, %v", len(entries), len(readable), err)
			}
			if got := w.restored(); got != "a b c" {
				t.Errorf("a restore beside the damaged file brings back %q", got)
			}
			w.save(owedServerB, "a", "b", "new")
			if got := w.restored(); got != "a b c new" {
				t.Errorf("after the save a restore brings back %q", got)
			}
			for file, want := range readable {
				if data, err := os.ReadFile(w.file(file)); err != nil || string(data) != want {
					t.Errorf("a readable file is gone: %s, %v", file, err)
				}
			}
			if got := damagedNames(DamagedFiles(w.root, "tmux", owedSocket)); !slices.Equal(got, test.after) {
				t.Errorf("damaged after the save = %q, want %q", got, test.after)
			}
			catalogue := w.catalogue()
			if catalogue.Rebuilt || catalogue.Protected == nil {
				t.Fatalf("the index after the save = %+v", catalogue)
			}
			if entry, _ := catalogue.Find(*catalogue.Protected); !entry.intact(openStore(t, w)) {
				t.Error("a damaged generation is still the protected one")
			}
			for _, file := range DamagedFiles(w.root, "tmux", owedSocket) {
				if data, err := os.ReadFile(file.File); file.Problem == "unreadable" && (err != nil || string(data) != "{") {
					t.Errorf("the damaged file did not stay: %q, %v", data, err)
				}
			}
		})
	}
}

func openStore(t *testing.T, w *owedWorld) *os.File {
	t.Helper()
	store, err := openSocketStore(w.root, owedSocket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// A save replaces an index that it may not read, and forgets no saved file for
// it. The protection stays on the fullest one, wherever the entries move.
func TestASaveBesideARefusedIndexKeepsEveryReadableFile(t *testing.T) {
	for name, more := range map[string]func(w *owedWorld, protected string){
		"refused":                    func(w *owedWorld, _ string) {},
		"refused, protected damaged": func(w *owedWorld, protected string) { w.write(protected, "{") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newOwedWorld(t)
			w.save(owedServerA, "a", "b", "c")
			w.save(owedServerB, "a")
			w.save(owedServerB, "a", "b")
			before := w.catalogue()
			more(w, before.Entries[0].file())
			if err := os.Chmod(w.file(indexFile), 0644); err != nil {
				t.Fatal(err)
			}
			w.save(owedServerB, "a", "b", "new")
			w.save(owedServerB, "a") // Five in all, so the retention drops none.
			after := w.catalogue()
			for _, entry := range before.Entries {
				if _, err := os.Stat(w.file(entry.file())); err != nil {
					t.Errorf("a saved file is gone: %v", err)
				}
			}
			protected, found := after.Find(*after.Protected)
			if !found || !protected.intact(openStore(t, w)) {
				t.Errorf("protected = %+v", protected)
			}
			if got := w.restored(); got != "a b c new" {
				t.Errorf("a restore brings back %q", got)
			}
		})
	}
}

func TestTheProtectionMovesToAReadableGenerationAndStaysThere(t *testing.T) {
	w := newOwedWorld(t)
	for _, members := range [][]string{{"a"}, {"a", "b"}, {"a", "b", "c"}} {
		w.save(owedServerA, members...)
	}
	catalogue := w.catalogue()
	want := catalogue.Entries[1].ID
	catalogue.Entries[1].Shrink, catalogue.Entries[0].Shrink = false, true
	w.write(catalogue.Entries[2].file(), "{")
	store, err := openPublicationStore(w.root, owedSocket)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	if store.checkRetained(catalogue) {
		t.Fatal("a damaged protected generation counts as read")
	}
	catalogue.Entries = slices.Delete(catalogue.Entries, 0, 1)
	if *catalogue.Protected != want {
		t.Fatalf("protected = %s, want %s", *catalogue.Protected, want)
	}
}

// The save that repairs is due although the workspace did not change.
func TestAnUnchangedSaveRepairsADamagedIndex(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b")
	w.write(indexFile, "{")
	w.save(owedServerA, "a", "b")
	if catalogue := w.catalogue(); catalogue.Rebuilt || len(catalogue.Entries) != 2 {
		t.Fatalf("index = %+v", catalogue)
	}
	w.save(owedServerA, "a", "b")
	if catalogue := w.catalogue(); len(catalogue.Entries) != 2 {
		t.Fatalf("a repaired store saves without a change: %+v", catalogue)
	}
}

// Without its index the store still knows who was taken out, also when the
// newest saved file is damaged too.
func TestARebuiltIndexBringsNobodyBackWhoWasTakenOut(t *testing.T) {
	for name, more := range map[string]func(w *owedWorld){
		"the index alone":      func(*owedWorld) {},
		"the newest file also": func(w *owedWorld) { w.write(w.catalogue().Entries[1].file(), "{") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newOwedWorld(t)
			w.save(owedServerA, "a", "out")
			if err := ForgetMember(t.Context(), w.root, "out", 2); err != nil {
				t.Fatal(err)
			}
			w.at++
			w.save(owedServerA, "a", "b")
			more(w)
			w.write(indexFile, "{")
			if got := w.restored(); got != "a b" {
				t.Errorf("before a save: %q", got)
			}
			w.save(owedServerA, "a", "b", "c")
			if got := w.restored(); got != "a b c" {
				t.Errorf("after a save: %q", got)
			}
		})
	}
}

// The newest save saw a member that was taken out after it. That file and the
// index are damaged then, so only older saves are left, which have the member too.
func TestADamagedNewestSaveBringsNobodyBackWhoWasTakenOutAfterIt(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "out")
	w.save(owedServerA, "a", "b", "out")
	if err := ForgetMember(t.Context(), w.root, "out", 3); err != nil {
		t.Fatal(err)
	}
	w.write(w.catalogue().Entries[1].file(), "{")
	w.write(indexFile, "{")
	if got := w.restored(); got != "a b" {
		t.Errorf("before a save: %q", got)
	}
	w.at++
	w.save(owedServerA, "a", "b", "c")
	if got := w.restored(); got != "a b c" {
		t.Errorf("after a save: %q", got)
	}
}

// The index and the list are gone together: the rebuilt index has a protected
// generation, so the fullest save still comes back whole.
func TestWithoutIndexAndListTheFullestSaveComesBack(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b", "c")
	w.save(owedServerB, "a") // The others did not come back yet.
	w.write(indexFile, "{")
	w.write(owedFile, "{")
	if got := w.restored(); got != "a b c" {
		t.Errorf("before a save: %q", got)
	}
	w.save(owedServerB, "a", "new")
	if got := w.restored(); got != "a b c new" {
		t.Errorf("after a save: %q", got)
	}
}

// Damaged files stay in the index for a week, and never take the place of a
// good one: at most ten, beside the 25 that the readable ones may have.
func TestDamagedGenerationsTakeNoPlaceFromReadableOnes(t *testing.T) {
	var catalogue Catalogue
	for number := range uint64(40) {
		entry := generationEntry(number, 9, 9)
		entry.unreadable = number%2 == 0
		catalogue.Entries = append(catalogue.Entries, entry)
	}
	readable := Catalogue{Entries: slices.DeleteFunc(slices.Clone(catalogue.Entries), func(entry Generation) bool { return entry.unreadable })}
	catalogue.retain()
	readable.retain()
	damaged := 0
	for _, entry := range catalogue.Entries {
		if entry.unreadable {
			damaged++
		} else if _, kept := readable.Find(entry.ID); !kept {
			t.Errorf("kept %s only because of the damaged ones", entry.ID)
		}
	}
	if len(catalogue.Entries)-damaged != len(readable.Entries) || damaged != damagedGenerations {
		t.Fatalf("kept %d readable of %d and %d damaged", len(catalogue.Entries)-damaged, len(readable.Entries), damaged)
	}
}

// A damaged file of any kind does not hide its server, and a server without one
// readable file is named by its folder.
func TestADamagedFileHidesNoServer(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a")
	w.save(owedServerA, "a", "b")
	w.write(indexFile, "{")
	if got := RecordedSockets(w.root); !slices.Equal(got, []string{owedSocket}) {
		t.Errorf("behind a damaged index: %q", got)
	}
	w.write(latestFile, "{")
	if err := os.Chmod(w.file(indexFile), 0644); err != nil { // Refused, not made again.
		t.Fatal(err)
	}
	if got := RecordedSockets(w.root); !slices.Equal(got, []string{owedSocket}) || len(UnnamedStores(w.root)) != 0 {
		t.Errorf("behind a refused index: %q", got)
	}
	names, err := storeNames(openStore(t, w))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasPrefix(name, "auto-") {
			w.write(name, "{")
		}
	}
	if got := RecordedSockets(w.root); len(got) != 0 {
		t.Errorf("a server without a readable file has the name %q", got)
	}
	if got := UnnamedStores(w.root); !slices.Equal(got, []string{filepath.Dir(w.file(indexFile))}) {
		t.Errorf("unnamed stores = %q", got)
	}
}

func TestADamagedFileStopsNoLaterSaveOfTheBuiltInHost(t *testing.T) {
	for name, damage := range map[string]func(file func(string) string, catalogue *Catalogue) string{
		"latest.json":              func(file func(string) string, _ *Catalogue) string { return file(latestFile) },
		"the index":                func(file func(string) string, _ *Catalogue) string { return file(indexFile) },
		"the protected generation": func(file func(string) string, c *Catalogue) string { return file(c.Entries[0].file()) },
		"the newest generation":    func(file func(string) string, c *Catalogue) string { return file(c.Entries[1].file()) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newOwedWorld(t)
			w.saveBuiltin(1, "a", "b", "out")
			w.saveBuiltin(2, "a")
			store, err := openStoreKey(w.root, builtinStoreKey)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			catalogue, err := readCatalogue(store)
			if err != nil {
				t.Fatal(err)
			}
			path := damage(func(name string) string { return filepath.Join(w.root.Dir, "workspace", builtinStoreKey, name) }, catalogue)
			if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := ForgetMember(t.Context(), w.root, "out", 3); err != nil {
				t.Errorf("a removal beside the damaged file: %v", err)
			}
			w.saveBuiltin(4, "a", "new")
			source, err := AcquireBuiltinSource(w.root, "", "")
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, part := range append([]Source{source}, Rest(w.root, source)...) {
				for _, member := range part.Members() {
					names = append(names, member.Name)
				}
			}
			slices.Sort(names)
			if got := strings.Join(names, " "); got != "a b new" {
				t.Errorf("a restore brings back %q", got)
			}
			if got := DamagedFiles(w.root, "pty", ""); len(got) != 1 {
				t.Errorf("damaged = %+v", got)
			}
		})
	}
}

// Everybody was stopped. An older saved file must not bring one of them back,
// before or after the save that makes the index new.
func TestADamagedIndexOfTheBuiltInHostBringsBackNobodyWhoWasStopped(t *testing.T) {
	w := newOwedWorld(t)
	index := filepath.Join(w.root.Dir, "workspace", builtinStoreKey, indexFile)
	members := func() (names []string) {
		t.Helper()
		source, err := AcquireBuiltinSource(w.root, "", "")
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range append([]Source{source}, Rest(w.root, source)...) {
			for _, member := range part.Members() {
				names = append(names, member.Name)
			}
		}
		return names
	}
	w.saveBuiltin(1, "a", "b")
	if err := ForgetMember(t.Context(), w.root, "a", 2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ForgetMember(t.Context(), w.root, "b", 3); err != nil {
		t.Fatal(err)
	}
	if got := members(); len(got) != 0 {
		t.Errorf("before a save: %q", got)
	}
	w.saveBuiltin(4)
	if got := members(); len(got) != 0 {
		t.Errorf("after an empty save: %q", got)
	}
	w.saveBuiltin(5, "c")
	if got := members(); !slices.Equal(got, []string{"c"}) {
		t.Errorf("after a save: %q", got)
	}
}

// A file that may not be read has no digest for its name, so each one takes a
// free name and none replaces another.
func TestEveryUnreadableFileThatIsSetAsideStays(t *testing.T) {
	w := newOwedWorld(t)
	want := []string{"first", "second", "third"}
	for _, text := range want {
		w.save(owedServerA, "a", text)
		w.write(latestFile, text)
		if err := os.Chmod(w.file(latestFile), 0644); err != nil {
			t.Fatal(err)
		}
	}
	w.save(owedServerA, "a")
	kept, err := filepath.Glob(w.file(latestFile + setAsideMark + "*"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, file := range kept {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, string(data))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("kept %q, want %q", got, want)
	}
}

// Files of another version are not damaged: nothing is written beside them.
func TestFilesOfAnotherVersionAreLeftAlone(t *testing.T) {
	for _, name := range []string{indexFile, latestFile} {
		w := newOwedWorld(t)
		w.save(owedServerA, "a")
		const newer = `{"version":2,"more":true}`
		w.write(name, newer)
		if published, err := PublishRecorded(w.root, owedCapture(9, owedServerA, "a", "b")); published || !errors.Is(err, ErrOtherVersion) {
			t.Errorf("%s: published %t, %v", name, published, err)
		}
		if data, err := os.ReadFile(w.file(name)); err != nil || string(data) != newer {
			t.Errorf("%s changed: %q, %v", name, data, err)
		}
	}
}

// Only no binding and "ended" say that a member does not run. A live member is
// "unknown" between two conversations.
func TestALiveMemberWithAnUnknownStateIsAlreadyRunning(t *testing.T) {
	for state, want := range map[string]string{"running": "skipped", "unknown": "skipped", "ended": "started", "": "started"} {
		record := PreviewRecord{Identity: core.Identity{ID: "a", Name: "a"}}
		if state != "" {
			record.Binding = &core.Binding{Session: core.BindingSessionState{RuntimeState: state}}
		}
		rows := []preparedRevival{{saved: SnapshotPane{Identity: &SnapshotIdentity{ID: "a"}}, argv: []string{"tmt"}}}
		rows[0].Status = "started"
		skipRunningMembers(t.Context(), rows, []PreviewRecord{record}, func(context.Context, core.Identity, core.Binding) (bool, error) { return true, nil })
		if rows[0].Status != want || (rows[0].argv == nil) != (want == "skipped") {
			t.Errorf("state %q is %s, want %s", state, rows[0].Status, want)
		}
	}
	rows := []preparedRevival{{saved: SnapshotPane{Identity: &SnapshotIdentity{ID: "a"}}, argv: []string{"tmt"}}}
	record := PreviewRecord{Identity: core.Identity{ID: "a"}, Binding: &core.Binding{Session: core.BindingSessionState{RuntimeState: "unknown"}}}
	skipRunningMembers(t.Context(), rows, []PreviewRecord{record}, func(context.Context, core.Identity, core.Binding) (bool, error) { return false, errors.New("gone") })
	if rows[0].argv == nil {
		t.Error("a member whose pane is gone is not started")
	}
}
