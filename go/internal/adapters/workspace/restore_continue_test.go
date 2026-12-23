package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestWorkspaceRestoreGoesOnWithTheNextSessionAfterOneFails(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	document := restoreFenceDocument(server.Socket, "breaks", cwd, 1)
	other := restoreFenceDocument(server.Socket, "works", cwd, 1).Snapshot
	other.Sessions[0].ID, other.Sessions[0].Windows[0].Window = "$2", "@2"
	other.Windows[0].ID, other.Windows[0].ActivePane = "@2", "%3"
	other.Panes[0].ID, other.Panes[0].Window = "%3", "@2"
	other.Panes[1].ID, other.Panes[1].Window = "%4", "@2"
	other.Windows[0].Layout = layoutWithChecksum("80x24,0,0{20x24,0,0,3,59x24,21,0,4}")
	other.Windows[0].VisibleLayout = other.Windows[0].Layout
	saved := &document.Snapshot
	saved.Sessions = append(saved.Sessions, other.Sessions...)
	saved.Windows = append(saved.Windows, other.Windows...)
	saved.Panes = append(saved.Panes, other.Panes...)
	prepared, err := PrepareLayout(document)
	if err != nil {
		t.Fatal(err)
	}
	runner := &restoreFenceRunner{path: path, match: restoreFenceWord("#{window_layout}"),
		before: func() { server.Run("kill-session", "-t", "=breaks") }}
	result, err := prepared.Restore(t.Context(), tmux.Client{Path: path, Process: runner}, home.Root{}, false, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Failures) != 1 || len(result.Sessions) != 2 || result.Sessions[0].Action != "partial" ||
		result.Sessions[1].Action != "created" {
		t.Fatalf("restore with one broken session = %+v", result)
	}
	server.Run("has-session", "-t", "=works")
}

func TestWorkspaceRestoreOfUnknownMembersOpensNothing(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := tmuxtest.Start(t)
	document := restoreFenceDocument(server.Socket, "elsewhere", cwd, 1)
	document.Snapshot.Panes[0].Identity = &SnapshotIdentity{ID: "00000000-0000-4000-8000-000000000009", Name: "Stranger",
		Lifetime: "saved", Binding: "active"}
	prepared, err := PrepareLayout(document)
	if err != nil {
		t.Fatal(err)
	}
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	runner := &restoreFenceRunner{path: path}
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	_, err = prepared.Restore(t.Context(), tmux.Client{Path: path, Process: runner}, root, false, "/usr/bin/true", nil)
	if !errors.Is(err, ErrRestoreMembersUnknown) || len(runner.calls) != 0 {
		t.Fatalf("restore of unknown members = %v after %q", err, runner.calls)
	}
}

// Members write their own start while the others are being opened, and a read
// that meets such a write fails. It must not turn a member into "needs you".
func TestWorkspaceRestoreReadsTheNamesAgainWhenTheStoreWasBusy(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	database, err := filepath.Glob(filepath.Join(root.Dir, "*.db"))
	if err != nil || len(database) != 1 {
		t.Fatalf("store files = %q, %v", database, err)
	}
	// A log that cannot be read yet stands for the write under way.
	busy := database[0] + "-wal"
	if err := os.Mkdir(busy, 0700); err != nil {
		t.Fatal(err)
	}
	restore := restoreApplication{snapshot: Snapshot{Panes: []SnapshotPane{{ID: "%1",
		Identity: &SnapshotIdentity{ID: "00000000-0000-4000-8000-000000000009", Name: "Worker"}}}}}
	if _, err := ReadPreviewRecords(t.Context(), root, restore.snapshot); err == nil {
		t.Fatal("the store can be read: this test proves nothing")
	}
	settled := time.AfterFunc(startConfirmPoll/2, func() { _ = os.Remove(busy) })
	defer settled.Stop()
	if _, err := restore.currentNames(t.Context(), root); err != nil {
		t.Fatalf("names after the write = %v", err)
	}
}
