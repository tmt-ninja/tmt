package workspace

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

const driverSocket = "/tmp/driver.sock"

func driverLayout(sessions ...driverprotocol.LayoutSession) host.ExternalLayout {
	id := "server-1"
	found := host.ExternalLayout{ID: &id, Sessions: sessions, Panes: make(map[string]host.ExternalLayoutPane),
		Server: core.ServerEvidence{Host: "rex", Socket: driverSocket, PID: 70, StartTime: "server start"}}
	for index, pane := range paneNumbers(sessions).sorted() {
		start, cwd := "start "+pane, "/work/"+pane
		found.Panes[pane] = host.ExternalLayoutPane{PaneObservation: core.PaneObservation{ID: pane, PID: uint64(100 + index), Incarnation: &start}, Cwd: &cwd}
	}
	return found
}

func (n numberedPanes) sorted() (ids []string) {
	for id := range n.of {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func cell(pane string) *driverprotocol.LayoutCell { return &driverprotocol.LayoutCell{Pane: pane} }

func driverRow(found host.ExternalLayout, name, pane string) storage.WorkspaceIdentity {
	observed := found.Panes[pane]
	binding := &core.Binding{ID: core.BindingID("b-" + name), IdentityID: core.IdentityID(name), Server: found.Server,
		PaneID: pane, PanePID: observed.PID, PaneIncarnation: observed.Incarnation}
	binding.Server.ID = "its own number of this server"
	return storage.WorkspaceIdentity{Identity: core.Identity{ID: core.IdentityID(name), Name: core.Name(name), CanonicalName: name, Lifetime: "saved"}, Binding: binding}
}

func workSession() driverprotocol.LayoutSession {
	focused := "c"
	return driverprotocol.LayoutSession{ID: "s1", Name: "work", Windows: []driverprotocol.LayoutWindow{
		{ID: "w1", Name: "code", Active: true, Zoomed: true, Focused: &focused, Floating: []string{"f"}, Root: &driverprotocol.LayoutCell{
			Split: driverprotocol.LayoutColumns, Ratio: .5, First: cell("a"),
			Second: &driverprotocol.LayoutCell{Split: driverprotocol.LayoutRows, Ratio: .25, First: cell("b"), Second: cell("c")}}},
		{ID: "w2", Name: "logs", Root: cell("d")},
	}, Detached: []string{"z"}}
}

func TestAHostWithADriverIsSavedInTheOneFormat(t *testing.T) {
	found := driverLayout(workSession())
	saved := driverSnapshot(found, []storage.WorkspaceIdentity{driverRow(found, "ann", "a"), driverRow(found, "fay", "f")})
	data, err := EncodeSnapshot(saved)
	if err != nil {
		t.Fatal(err)
	}
	again, err := DecodeSnapshot(data)
	if err != nil {
		t.Fatalf("the saved workspace cannot be read: %v", err)
	}
	if again.Server.Host != "rex" || *again.Server.ID != "server-1" || len(again.Sessions) != 1 {
		t.Fatalf("server %+v, sessions %+v", again.Server, again.Sessions)
	}
	var windows []string
	for _, window := range again.Windows {
		var panes []string
		for _, pane := range again.Panes {
			if pane.Window == window.ID {
				text := pane.Native
				if pane.Identity != nil {
					text += "=" + pane.Identity.Name
				}
				if window.ActivePane == pane.ID {
					text += "*"
				}
				panes = append(panes, text)
			}
		}
		windows = append(windows, window.Name+": "+strings.Join(panes, " "))
	}
	// The floating pane and the one without a window have windows of their own.
	if got := strings.Join(windows, ", "); got != "code: a=ann b c*, code: f=fay*, logs: d*, : z*" {
		t.Fatal(got)
	}
	if code := again.Windows[0]; code.Layout == code.VisibleLayout {
		t.Fatal("the zoom is lost")
	}
	for i, pane := range driverSnapshot(found, nil).Panes {
		if pane.ID != again.Panes[i].ID {
			t.Fatal("a pane has another number in the next save")
		}
	}
}

func TestOnlyTheRecordedPaneOfThisRunHasItsMember(t *testing.T) {
	found := driverLayout(workSession())
	marked := func(pane string, marker core.BindingMarker) {
		row := found.Panes[pane]
		row.Marker = &marker
		found.Panes[pane] = row
	}
	ann, bob, cid, dan, fay := driverRow(found, "ann", "a"), driverRow(found, "bob", "b"), driverRow(found, "cid", "c"), driverRow(found, "dan", "d"), driverRow(found, "fay", "f")
	proof := ann.Binding.Marker(ann.Identity)
	marked("a", proof)
	bob.Binding.Server.PID++ // The server was started again.
	other := "another process"
	cid.Binding.PaneIncarnation = &other
	marked("d", proof) // It says that this is the pane of ann.
	members := driverMembers(found, []storage.WorkspaceIdentity{ann, bob, cid, dan, fay})
	if members["a"] == nil || members["a"].Unverified != nil {
		t.Fatalf("a proved member: %+v", members["a"])
	}
	if members["f"] == nil || members["f"].Unverified == nil {
		t.Fatalf("a member whose pane has no mark: %+v", members["f"])
	}
	if len(members) != 2 {
		t.Fatalf("members %+v", members)
	}
}

// An empty answer, or one without the members, never replaces a save that
// holds members: the capture skips a server without panes, and the list of owed
// members keeps everybody whom a later run of the server does not have.
func TestAnEmptyOrNewServerLosesNoSavedMember(t *testing.T) {
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	found := driverLayout(workSession())
	address := ServerAddress("rex", driverSocket)
	if err := ensureWorkspaceStore(root, storeKey(address)); err != nil {
		t.Fatal(err)
	}
	saved := driverSnapshot(found, []storage.WorkspaceIdentity{driverRow(found, "ann", "a")})
	saved.CapturedAtMs = 1
	if _, err := PublishRecorded(root, saved); err != nil {
		t.Fatal(err)
	}
	latest := func() string {
		data, err := os.ReadFile(filepath.Join(root.Dir, "workspace", storeKey(address), latestFile))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := latest()
	capture := func(answer host.ExternalLayout) bool {
		t.Helper()
		published, err := captureDriver(t.Context(), root, "rex", driverSocket, nil, func(context.Context, string) (*host.ExternalLayout, error) { return &answer, nil })
		if err != nil {
			t.Fatal(err)
		}
		return published
	}
	expectAnn := func(when string) {
		t.Helper()
		if note := SavedStore(root, "rex", driverSocket); note.Seen["ann"] != 1 || len(note.Doubted) != 0 {
			t.Fatalf("%s: %+v", when, note)
		}
		if list, _ := owedOf(root, storeKey(address), tmuxOwed(address)); func() bool { ended, _ := list.ended("ann"); return ended }() {
			t.Fatalf("%s: the member counts as ended", when)
		}
	}

	empty := driverLayout()
	empty.Server.PID = 71
	if capture(empty) || latest() != before {
		t.Fatal("an empty answer replaced the saved workspace")
	}
	expectAnn("after an empty answer")

	// The same panes after a restart, before anybody runs there again.
	restarted := driverLayout(workSession())
	restarted.Server.PID, restarted.Server.StartTime = 72, "later"
	if !capture(restarted) {
		t.Fatal("the restarted server was not saved")
	}
	expectAnn("after a restart")

	// Another server took the socket.
	another, id := driverLayout(workSession()), "server-2"
	another.ID = &id
	another.Server.PID, another.Server.StartTime = 73, "even later"
	if !capture(another) {
		t.Fatal("the other server was not saved")
	}
	expectAnn("after another server took the socket")

	source := Source{Host: "rex", Socket: driverSocket}
	if rest := Rest(root, source); len(rest) != 1 || *rest[0].Document.Snapshot.Server.ID != "server-1" || rest[0].Document.Snapshot.Panes[0].Native != "a" {
		t.Fatalf("what a restore opens: %+v", rest)
	}
	if err := ForgetMember(t.Context(), root, "ann", 9); err != nil {
		t.Fatal(err)
	}
	if note := SavedStore(root, "rex", driverSocket); len(note.Seen) != 0 {
		t.Fatal("a member that was taken out is still owed")
	}
}

func TestStoresOfTwoHostsDoNotMeet(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	keys := map[string]bool{}
	for _, address := range []string{driverSocket, ServerAddress("rex", driverSocket), ServerAddress("herdr", driverSocket)} {
		key := storeKey(address)
		if keys[key] || !validStoreKey(key) {
			t.Fatalf("store key %q of %q", key, address)
		}
		keys[key] = true
		hostName, socket := splitAddress(address)
		saved := driverSnapshot(driverLayout(workSession()), nil)
		saved.Server.Host = hostName
		if hostName == "tmux" {
			saved = owedCapture(1, owedServerA, "ann")
			saved.Server.Socket = socket
		}
		if err := ensureWorkspaceStore(root, key); err != nil {
			t.Fatal(err)
		}
		if _, err := PublishRecorded(root, saved); err != nil {
			t.Fatal(err)
		}
	}
	if got := RecordedServers(root); !slices.Equal(got, []RecordedServer{{"herdr", driverSocket}, {"rex", driverSocket}}) {
		t.Fatalf("servers %v", got)
	}
	if got := RecordedSockets(root); !slices.Equal(got, []string{driverSocket}) {
		t.Fatalf("an older reader of tmux servers sees %v", got)
	}
	for _, key := range []string{"pty", "-" + strings.Repeat("a", 64), "Rex-" + strings.Repeat("a", 64), "rex-abc", ".."} {
		if validStoreKey(key) != (key == "pty") {
			t.Fatalf("store key %q", key)
		}
	}
}
