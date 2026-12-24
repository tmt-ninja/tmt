package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const owedSocket = "/tmp/owed.sock"

// owedCapture is a tmux save with one window for each member. A name that ends
// in "!" is a member whose agent had ended.
func owedCapture(at uint64, server string, members ...string) Snapshot {
	id := server
	snapshot := Snapshot{CapturedAtMs: at, Server: SnapshotServer{Socket: owedSocket,
		Process: core.ProcessIncarnation{PID: 10, StartIdentity: "start " + server}, ID: &id}}
	session := SnapshotSession{ID: "$1", Name: "team"}
	for index, name := range append([]string{""}, members...) {
		window, pane := fmt.Sprintf("@%d", index), fmt.Sprintf("%%%d", index)
		session.Windows = append(session.Windows, SnapshotLink{Index: uint64(index), Window: window, Active: index == 0})
		snapshot.Windows = append(snapshot.Windows, SnapshotWindow{ID: window, Name: "w", Layout: "x", VisibleLayout: "x", Width: 80, Height: 24, ActivePane: pane})
		row := SnapshotPane{ID: pane, Window: window, Width: 80, Height: 24, Cwd: "/work/" + name}
		if name != "" {
			member, ended := strings.CutSuffix(name, "!")
			row.Identity = &SnapshotIdentity{ID: member, Name: member, Lifetime: "saved", Binding: "b-" + member, Ended: ended}
		}
		snapshot.Panes = append(snapshot.Panes, row)
	}
	snapshot.Sessions = []SnapshotSession{session}
	return snapshot
}

const (
	owedServerA = "11111111-1111-4111-8111-111111111111"
	owedServerB = "22222222-2222-4222-8222-222222222222"
)

type owedWorld struct {
	t    *testing.T
	root home.Root
	at   uint64
}

func newOwedWorld(t *testing.T) *owedWorld {
	t.Helper()
	root := home.Root{Dir: t.TempDir()}
	if err := ensureWorkspaceStore(root, digestHex([]byte(owedSocket))); err != nil {
		t.Fatal(err)
	}
	return &owedWorld{t: t, root: root}
}

func (w *owedWorld) file(name string) string {
	return filepath.Join(w.root.Dir, "workspace", digestHex([]byte(owedSocket)), name)
}

func (w *owedWorld) save(server string, members ...string) {
	w.t.Helper()
	w.at++
	if _, err := PublishRecorded(w.root, owedCapture(w.at, server, members...)); err != nil {
		w.t.Fatal(err)
	}
}

// owed names who is started, and who is only named, each with its save.
func (w *owedWorld) owed() (started, doubted string) {
	w.t.Helper()
	store, err := openSocketStore(w.root, owedSocket)
	if err != nil {
		w.t.Fatal(err)
	}
	defer store.Close()
	catalogue, err := readCatalogue(store)
	if err != nil {
		w.t.Fatal(err)
	}
	list, _, _ := loadOwed(store, catalogue, tmuxOwed(owedSocket))
	var names [2][]string
	for _, piece := range list.pieces {
		kind := 0
		if piece.doubted {
			kind = 1
		}
		for _, member := range piece.saved.owedIdentities() {
			names[kind] = append(names[kind], fmt.Sprintf("%s@%d", member.ID, piece.saved.CapturedAtMs))
		}
	}
	slices.Sort(names[0])
	slices.Sort(names[1])
	return strings.Join(names[0], " "), strings.Join(names[1], " ")
}

func (w *owedWorld) expect(started, doubted string) {
	w.t.Helper()
	if gotStarted, gotDoubted := w.owed(); gotStarted != started || gotDoubted != doubted {
		w.t.Fatalf("owed %q and only named %q, want %q and %q", gotStarted, gotDoubted, started, doubted)
	}
}

func (w *owedWorld) shrink() bool {
	w.t.Helper()
	catalogue, err := ReadCatalogue(w.root, owedSocket)
	if err != nil {
		w.t.Fatal(err)
	}
	return catalogue.Entries[len(catalogue.Entries)-1].Shrink
}

func TestOwedMembersDecideWhatIsAShrink(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b", "c")
	w.save(owedServerB, "a", "b")
	w.expect("a@2 b@2 c@1", "")
	if !w.shrink() {
		t.Error("a save without an owed member is not a shrink")
	}
	w.save(owedServerB, "d", "e", "f", "g")
	w.expect("a@2 b@2 c@1 d@3 e@3 f@3 g@3", "")
	if !w.shrink() {
		t.Error("new members hid the old ones")
	}
	if err := ForgetMember(t.Context(), w.root, "c", 9); err != nil {
		t.Fatal(err)
	}
	w.expect("a@2 b@2 d@3 e@3 f@3 g@3", "")
	w.save(owedServerB, "a", "b", "d", "e", "f", "g")
	if w.shrink() {
		t.Error("a member that was taken out still counts")
	}
}

func TestOwedMembersOutliveEveryPrunedGeneration(t *testing.T) {
	w := newOwedWorld(t)
	team := []string{"m00", "m01", "m02", "m03", "m04", "m05", "m06", "m07", "m08", "m09", "m10", "m11"}
	w.save(owedServerA, team...)
	for len(team) > 0 {
		team = team[1:] // One agent ends and its pane is closed.
		w.save(owedServerA, team...)
	}
	for number := range 40 {
		w.save(owedServerA, fmt.Sprintf("new%02d", number))
	}
	started, _ := w.owed()
	if got := len(strings.Fields(started)); got != 52 {
		t.Fatalf("%d of 52 members are owed: %s", got, started)
	}
}

func TestAStoppedMemberDoesNotComeBackWithTheNextSave(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b")
	if err := ForgetMember(t.Context(), w.root, "b", 9); err != nil {
		t.Fatal(err)
	}
	w.save(owedServerA, "a!", "b!") // Both panes are still open.
	w.expect("a@2", "")
	w.save(owedServerA, "a!", "b")
	w.expect("a@3 b@3", "")
}

func TestADamagedListStopsNoSaveAndLosesNobody(t *testing.T) {
	for name, damage := range map[string]func(*owedWorld) error{
		"missing": func(w *owedWorld) error { return os.Remove(w.file(owedFile)) },
		"damaged": func(w *owedWorld) error { return os.WriteFile(w.file(owedFile), []byte("{"), 0600) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newOwedWorld(t)
			w.save(owedServerA, "a", "b", "c!")
			w.save(owedServerB, "a")
			if err := damage(w); err != nil {
				t.Fatal(err)
			}
			w.expect("a@2 b@1 c@1", "")
			w.save(owedServerB, "a", "d")
			w.expect("a@3 b@1 c@1 d@3", "")
			if _, err := os.Stat(w.file(owedFile)); err != nil {
				t.Error(err)
			}
		})
	}
}

// A crash between the generation and its list leaves the older list.
func TestASaveWithoutItsListIsTakenInLater(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b")
	list, err := os.ReadFile(w.file(owedFile))
	if err != nil {
		t.Fatal(err)
	}
	w.save(owedServerA, "a", "c")
	if err := os.WriteFile(w.file(owedFile), list, 0600); err != nil {
		t.Fatal(err)
	}
	w.expect("a@2 b@1 c@2", "")
	w.at++
	if published, err := PublishRecorded(w.root, owedCapture(w.at, owedServerA, "a", "c")); published || err != nil {
		t.Fatalf("published = %v, %v", published, err)
	}
	if after, err := os.ReadFile(w.file(owedFile)); err != nil || string(after) == string(list) {
		t.Errorf("an unchanged save did not complete the list: %v", err)
	}
}

// An older release writes generations and does not know the list.
func TestAMemberThatAnOlderReleaseMayHaveTakenOutIsOnlyNamed(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b", "c")
	list, err := os.ReadFile(w.file(owedFile))
	if err != nil {
		t.Fatal(err)
	}
	w.saveAsOlder("a", "d")
	if after, _ := os.ReadFile(w.file(owedFile)); string(after) != string(list) {
		t.Fatal("the older release wrote the list")
	}
	w.expect("a@2 d@2", "b@1 c@1")
	w.save(owedServerA, "a", "b", "d")
	w.expect("a@3 b@3 d@3", "c@1")
}

// saveAsOlder publishes as a release without the list does.
func (w *owedWorld) saveAsOlder(members ...string) {
	w.t.Helper()
	w.at++
	store, err := openPublicationStore(w.root, owedSocket)
	if err != nil {
		w.t.Fatal(err)
	}
	defer store.close()
	_, catalogue, err := store.previous(owedSocket)
	if err != nil {
		w.t.Fatal(err)
	}
	if catalogue == nil {
		catalogue = &Catalogue{}
	}
	snapshot := owedCapture(w.at, owedServerA, members...)
	body, err := EncodeSnapshot(snapshot)
	if err != nil {
		w.t.Fatal(err)
	}
	entry, err := store.retain(body, w.at, len(snapshot.Panes), snapshot.agentCount())
	if err != nil {
		w.t.Fatal(err)
	}
	catalogue.appendJudged(entry, false)
	if err := errors.Join(store.commitCatalogue(catalogue), store.publishFile("latest.json", body, publishReplace)); err != nil {
		w.t.Fatal(err)
	}
}

// The generation that the list names is gone: an older release pruned it, or its
// file and the index were damaged. The older ones say nothing new, and their
// members that were taken out since stay out.
func TestAListWhoseGenerationIsGoneTakesInOnlyNewerOnes(t *testing.T) {
	w := newOwedWorld(t)
	w.saveAsOlder("a", "b") // Before the upgrade, kept as the daily one.
	w.save(owedServerA, "a", "b", "c")
	if err := ForgetMember(t.Context(), w.root, "b", 9); err != nil {
		t.Fatal(err)
	}
	w.save(owedServerA, "a", "c")
	w.expect("a@3 c@3", "")
	w.saveAsOlder("a") // An older release runs again and takes c out.
	w.expect("a@4", "c@3")

	store, err := openPublicationStore(w.root, owedSocket)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	list, err := readOwed(store.directory, tmuxOwed(owedSocket))
	if err != nil {
		t.Fatal(err)
	}
	_, catalogue, err := store.previous(owedSocket)
	if err != nil {
		t.Fatal(err)
	}
	catalogue.Entries = slices.DeleteFunc(catalogue.Entries, func(entry Generation) bool { return entry.ID == list.generation })
	if err := store.commitCatalogue(catalogue); err != nil {
		t.Fatal(err)
	}
	w.expect("a@4", "c@3")
}

func TestTheFirstListStartsFromTheProtectedWorkspace(t *testing.T) {
	w := newOwedWorld(t)
	w.saveAsOlder("a", "gone")
	w.saveAsOlder("a", "b")
	w.expect("a@2 b@2", "gone@1")
}

func TestACutKeepsTheWindowAndNobodyElse(t *testing.T) {
	saved := owedCapture(1, owedServerA, "a", "b")
	saved.Panes[2].Window, saved.Windows = saved.Panes[1].Window, saved.Windows[:2] // One window, two panes.
	saved.Sessions[0].Windows = saved.Sessions[0].Windows[:2]
	cut, some := saved.only(func(id string) bool { return id == "b" })
	if !some || !cut.consistent() || len(cut.Windows) != 1 || len(cut.Panes) != 2 || cut.Panes[0].Identity != nil || cut.Panes[1].Identity == nil {
		t.Fatalf("cut = %+v", cut)
	}
	if saved.Panes[1].Identity == nil || saved.Sessions[0].Windows[1].Active {
		t.Error("the cut changed the saved workspace")
	}
	if _, some := saved.only(func(string) bool { return false }); some {
		t.Error("a cut without members is not empty")
	}
}

// saveBuiltin publishes what the built-in host shows at this time.
func (w *owedWorld) saveBuiltin(at uint64, members ...string) {
	w.t.Helper()
	if err := ensureWorkspaceStore(w.root, builtinStoreKey); err != nil {
		w.t.Fatal(err)
	}
	store, err := openPublicationKey(w.root, builtinStoreKey)
	if err != nil {
		w.t.Fatal(err)
	}
	defer store.close()
	latest, catalogue, err := store.builtinPrevious()
	if err != nil {
		w.t.Fatal(err)
	}
	snapshot := BuiltinSnapshot{CapturedAtMs: at}
	for _, name := range members {
		snapshot.Members = append(snapshot.Members, BuiltinMember{Identity: SnapshotIdentity{ID: name, Name: name, Lifetime: "saved", Binding: "p-" + name}})
	}
	if _, err := store.commitBuiltin(snapshot, latest, catalogue); err != nil {
		w.t.Fatal(err)
	}
}

// A member that moves is on the old list until the new place has saved them.
func TestAMoveIsFinishedByTheSaveOfTheNewPlace(t *testing.T) {
	w := newOwedWorld(t)
	tmux := digestHex([]byte(owedSocket))
	w.save(owedServerA, "a", "b")
	w.save(owedServerA, "a") // b is bound on the built-in host, and nothing is saved there yet.
	finishMoves(t.Context(), w.root, tmux)
	w.expect("a@2 b@1", "")

	w.saveBuiltin(3, "b")
	w.expect("a@2 b@1", "") // A crash here leaves b on both lists.
	finishMoves(t.Context(), w.root, builtinStoreKey)
	w.expect("a@2", "")

	// b moves back while the visit of the built-in host's save is still to come.
	w.at = 3
	w.save(owedServerA, "a", "b")
	finishMoves(t.Context(), w.root, builtinStoreKey)
	w.expect("a@4 b@4", "")
	finishMoves(t.Context(), w.root, tmux)
	if left := owedSince(w.root, builtinStoreKey).all; len(left) != 0 {
		t.Errorf("the built-in host still owes %q", left)
	}
	w.expect("a@4 b@4", "")
}

// A person takes a member out while a capture that saw them is not written yet.
func TestTakingOutWaitsForTheCaptureUnderWay(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b")
	store, err := openPublicationStore(w.root, owedSocket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ForgetMember(t.Context(), w.root, "b", 9) }()
	previous, catalogue, err := store.previous(owedSocket)
	if err == nil {
		_, err = store.commitCapture(owedCapture(5, owedServerA, "a", "b", "c"), previous, catalogue)
	}
	early := len(done)
	store.close()
	if forgot := <-done; err != nil || forgot != nil || early != 0 {
		t.Fatalf("capture %v, removal %v, removals beside the capture %d", err, forgot, early)
	}
	w.expect("a@5 c@5", "")
}

func TestARemovalThatIsNotWrittenIsReported(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b")
	if err := os.Chmod(w.file("generations.json"), 0644); err != nil {
		t.Fatal(err)
	}
	var kept *TakenOutError
	if err := ForgetMember(t.Context(), w.root, "b", 9); !errors.As(err, &kept) || !slices.Equal(kept.Files, []string{w.file(owedFile)}) {
		t.Fatalf("the removal = %v", err)
	}
}

func TestTheListSaysWhoHadEndedBeforeTheLastSave(t *testing.T) {
	w := newOwedWorld(t)
	w.save(owedServerA, "a", "b", "c")
	w.save(owedServerA, "a", "b")
	w.save(owedServerB, "a") // b only did not come back yet.
	document, err := Acquire(w.root, owedSocket, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	source := Source{Host: "tmux", Socket: owedSocket, Document: document}
	for _, part := range append([]Source{source}, Rest(w.root, source)...) {
		for _, member := range part.Members() {
			said = append(said, fmt.Sprintf("%s %t", member.ID, member.Ended))
		}
	}
	slices.Sort(said)
	if want := []string{"a false", "b false", "c true"}; !slices.Equal(said, want) {
		t.Fatalf("ended = %q, want %q", said, want)
	}
}

func TestPlainWindowsAreThoseThatNothingBringsBack(t *testing.T) {
	older := owedCapture(1, owedServerA, "a", "b")
	newest := owedCapture(2, owedServerB, "a", "", "c", "")
	// Window 0 was opened for a pane of the older save; a has a new window.
	newest.Panes[0].StandsFor = restoredFrom(older.Server, "%0")
	piece, _ := newest.only(func(id string) bool { return id == "c" })
	left, mixed := plainWindows(newest, []Snapshot{older, piece})
	if mixed != 0 || !left.consistent() || len(left.Panes) != 2 || left.Panes[0].ID != "%2" || left.Panes[1].ID != "%4" {
		t.Fatalf("the windows left = %d %+v", mixed, left.Panes)
	}
	if left, mixed := plainWindows(newest, []Snapshot{older, newest}); mixed != 0 || len(left.Panes) != 0 {
		t.Fatalf("nothing is left, but got %d %+v", mixed, left.Panes)
	}

	// The next restore finds the one that an interrupted one opened already.
	opened := func(mark string) bool { return mark == restoredFrom(newest.Server, "%2") }
	if again := left.notOpenYet(false, opened); len(again.Panes) != 1 || again.Panes[0].ID != "%4" {
		t.Fatalf("the windows not open yet = %+v", again.Panes)
	}
	if again := left.notOpenYet(true, opened); len(again.Panes) != 0 {
		t.Fatalf("the server that has them still runs, but these open again: %+v", again.Panes)
	}

	// A plain pane in the window of a member who opens elsewhere stays closed.
	newest.Panes[2].Window = newest.Panes[1].Window
	if left, mixed := plainWindows(newest, []Snapshot{older, piece}); mixed != 1 || len(left.Panes) != 1 {
		t.Fatalf("the windows left = %d %+v", mixed, left.Panes)
	}
}
