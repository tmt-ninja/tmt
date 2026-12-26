package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// savedTeam publishes one tmux workspace with these members.
func savedTeam(t *testing.T, root home.Root, socket string, at uint64, members ...string) {
	t.Helper()
	id := "11111111-1111-4111-8111-111111111111"
	saved := workspace.Snapshot{CapturedAtMs: at, Server: workspace.SnapshotServer{Socket: socket, ID: &id,
		Process: core.ProcessIncarnation{PID: 10, StartIdentity: "start"}}}
	session := workspace.SnapshotSession{ID: "$1", Name: "team"}
	for index, name := range members {
		number := string(rune('0' + index))
		session.Windows = append(session.Windows, workspace.SnapshotLink{Index: uint64(index), Window: "@" + number, Active: index == 0})
		saved.Windows = append(saved.Windows, workspace.SnapshotWindow{ID: "@" + number, Name: "w", Layout: "x", VisibleLayout: "x", Width: 80, Height: 24, ActivePane: "%" + number})
		saved.Panes = append(saved.Panes, workspace.SnapshotPane{ID: "%" + number, Window: "@" + number, Width: 80, Height: 24, Cwd: "/work",
			Identity: &workspace.SnapshotIdentity{ID: name, Name: name, Lifetime: "saved", Binding: "b-" + name}})
	}
	saved.Sessions = []workspace.SnapshotSession{session}
	// Only a capture makes the folder of a store.
	if err := os.MkdirAll(filepath.Join(root.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(socket)))), 0700); err != nil {
		t.Fatal(err)
	}
	if published, err := workspace.PublishRecorded(root, saved); err != nil || !published {
		t.Fatalf("save = %t, %v", published, err)
	}
}

func damagedWorld(t *testing.T) (root home.Root, socket, store string) {
	t.Helper()
	root = home.Root{Dir: t.TempDir()}
	socket = filepath.Join(root.Dir, "team.sock")
	store = filepath.Join(root.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(socket))))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	return root, socket, store
}

// A damaged index hid its server: "No workspace has been saved yet" (#8960).
func TestARestoreFindsTheServerBehindADamagedIndex(t *testing.T) {
	root, socket, store := damagedWorld(t)
	savedTeam(t, root, socket, 1, "a", "b")
	index := filepath.Join(store, "generations.json")
	if err := os.WriteFile(index, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	app := application{}
	found := app.findEverybody(root, false)
	if len(found.parts) != 1 || found.parts[0].failure != nil || len(found.parts[0].members) != 2 {
		t.Fatalf("found = %+v", found)
	}
	if text := found.parts[0].indexText(); !strings.Contains(text, "index") {
		t.Errorf("the restore does not say it: %q", text)
	}
	report := runWorkspaceInventory(t.Context(), root, invocation{options: map[string]string{"socket": socket}}, false, false)
	var text strings.Builder
	if err := report.Human(&text); err != nil || !strings.Contains(text.String(), index+" (unreadable)") || !strings.Contains(text.String(), "2 agents") {
		t.Errorf("ls = %s, %v", text.String(), err)
	}
	document, err := json.Marshal(report.JSON())
	if err != nil || !strings.Contains(string(document), `"damaged":[{"file":"`+index+`","problem":"unreadable"}]`) {
		t.Errorf("ls --json = %s, %v", document, err)
	}

	// Without one good file the part has failed, and nobody says that nothing was saved.
	files, err := filepath.Glob(filepath.Join(store, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	found = app.findEverybody(root, false)
	if len(found.parts) != 1 || found.parts[0].failure == nil || !strings.Contains(found.parts[0].failure.Message, store) {
		t.Fatalf("found = %+v", found)
	}
}

// Between two hosts of one restore the lock was free, so a second restore could
// open the other half (#8960).
func TestARestoreOfSeveralHostsHoldsOneLock(t *testing.T) {
	root, socket, _ := damagedWorld(t)
	savedTeam(t, root, socket, 1, "a")
	refused := bindingFailure("ANY", "This part cannot open.", 1)
	found := everybody{parts: []restorePart{
		{source: workspace.Source{Host: "tmux", Socket: socket}, failure: refused}, {source: workspace.Source{Host: "pty"}, failure: refused}}}
	release, err := workspace.LockRestore(root)
	if err != nil {
		t.Fatal(err)
	}
	failure, failed := application{}.restoreEverybody(t.Context(), root, invocation{}, found, nil, nil, io.Discard).(*output.Failure)
	release()
	if !failed || failure.Code != "WORKSPACE_RESTORE_RUNNING" {
		t.Fatalf("beside a running restore = %+v", failure)
	}
	ctx, end, failure := beginRestore(t.Context(), root)
	if failure != nil {
		t.Fatal(failure)
	}
	_, endPart, failure := beginRestore(ctx, root)
	if failure != nil {
		t.Fatalf("the restore refuses its own part: %+v", failure)
	}
	endPart()
	if _, err := workspace.LockRestore(root); err == nil {
		t.Fatal("the lock is free after the first part")
	}
	end()
	if release, err := workspace.LockRestore(root); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
}
