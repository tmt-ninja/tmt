package cli

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// A host with a driver saves its workspace by itself; a person can read, name
// and remove it as one of tmux.
func TestSavedWorkspacesOfADriverHost(t *testing.T) {
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMUX", "")
	run := func(status int, want string, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		app := systemApplication()
		if got := app.run(t.Context(), append([]string{"workspace"}, args...), &stdout, &stderr); got != status || !strings.Contains(stdout.String()+stderr.String(), want) {
			t.Fatalf("%v = %d %s%s, want %d %s", args, got, &stdout, &stderr, status, want)
		}
		return stdout.String() + stderr.String()
	}
	run(3, flavor.Binary+" has saved no workspace of rex here, so nothing was read or changed", "ls", "--host", "rex")

	first, second := filepath.Join(world, "first.sock"), filepath.Join(world, "second.sock")
	saveDriverWorkspace(t, root, first)
	run(0, "rex workspace snapshots exist; select one with "+flavor.Binary+" workspace ls --socket "+core.CommandWord(first), "ls")
	for _, choice := range [][]string{{"--host", "rex"}, {"--socket", first}} {
		with := func(words ...string) []string { return append(words, choice...) }
		run(0, "Workspace snapshots on "+first+":\n  g:", with("ls")...)
		run(0, `"host":"rex","socket":"`+first+`"`, with("ls", "--json")...)
		if shown := run(0, "session \"work\"\n    window 0 \"code\"\n      pane 0 in ", with("show")...); strings.Contains(shown, "layout ") {
			t.Fatalf("the preview shows a layout that only tmux uses: %s", shown)
		}
		run(0, `Saved workspace "friday"`, with("save", "friday")...)
		run(0, "friday (captured", with("ls")...)
		run(0, `Removed workspace "friday"`, with("rm", "friday")...)
	}
	run(3, "of rex, which only opens panes in tabs of their own, so nothing was restored", "restore", "--layout-only", "--socket", first)

	saveDriverWorkspace(t, root, second)
	refused := run(1, "Several servers of rex", "rm", "friday", "--host", "rex")
	if !strings.Contains(refused, "\n  "+first) || !strings.Contains(refused, "\n  "+second) {
		t.Fatalf("the refusal does not name both servers: %s", refused)
	}
	run(0, "Workspace snapshots on "+second, "ls", "--socket", second)
}

// Without a question only one tmux server opens, but no host is left out: the
// one saved last hid the members of every other host (#8731).
func TestEveryHostOpensWithoutAQuestion(t *testing.T) {
	now := uint64(wallClock{}.NowMs())
	for _, test := range []struct {
		name   string
		own    string
		newest uint64 // when tmux was saved last
	}{{"Rex saved last", "", now - 60_000}, {"tmux saved last", "", now + 60_000}, {"in a tmux server", "old.sock", now - 60_000}} {
		t.Run(test.name, func(t *testing.T) {
			world := t.TempDir()
			root := home.Root{Dir: filepath.Join(world, "state")}
			at := func(name string) string { return filepath.Join(world, name) }
			for name, saved := range map[string]uint64{"old.sock": test.newest - 1000, "new.sock": test.newest} {
				folder := filepath.Join(root.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(at(name)))))
				if err := os.MkdirAll(folder, 0700); err != nil {
					t.Fatal(err)
				}
				savedTeam(t, root, at(name), saved, "in-"+name)
			}
			saveDriverWorkspace(t, root, at("rex.sock"), "in-rex")
			own := "new.sock"
			app := application{}
			app.caller.lookup = func(name string) (string, bool) { return "", false }
			if test.own != "" {
				own = test.own
				app.caller.lookup = func(name string) (string, bool) { return at(own) + ",1,0", name == "TMUX" }
			}
			found := app.findEverybody(root, false)
			var opens []string
			for _, part := range found.parts {
				for _, member := range part.members {
					opens = append(opens, member.Name)
				}
			}
			slices.Sort(opens)
			if want := []string{"in-" + own, "in-rex"}; !slices.Equal(opens, want) || len(found.later) != 1 || found.later[0].source.Host != "tmux" {
				t.Errorf("opens %v and names %+v; want %v and the other tmux server", opens, found.later, want)
			}
		})
	}
}

func saveDriverWorkspace(t *testing.T, root home.Root, socket string, members ...string) {
	t.Helper()
	// Only a capture makes the folder of a store.
	folder := filepath.Join(root.Dir, "workspace", fmt.Sprintf("rex-%x", sha256.Sum256([]byte(socket))))
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	id := "server-1"
	snapshot := workspace.Snapshot{
		CapturedAtMs: uint64(wallClock{}.NowMs()),
		Server:       workspace.SnapshotServer{Host: "rex", Socket: socket, ID: &id, Process: core.ProcessIncarnation{PID: 70, StartIdentity: "then"}},
		Sessions:     []workspace.SnapshotSession{{ID: "$1", Name: "work", Windows: []workspace.SnapshotLink{{Window: "@1", Active: true}}}},
		Windows:      []workspace.SnapshotWindow{{ID: "@1", Name: "code", Layout: "0000,1000x1000,0,0,1", VisibleLayout: "0000,1000x1000,0,0,1", Width: 1000, Height: 1000, ActivePane: "%1"}},
		Panes:        []workspace.SnapshotPane{{ID: "%1", Native: "a", Window: "@1", Width: 1000, Height: 1000, Cwd: t.TempDir()}},
	}
	for _, name := range members {
		if name == "" { // a plain shell in a tab of its own
			snapshot.Sessions[0].Windows = append(snapshot.Sessions[0].Windows, workspace.SnapshotLink{Index: 1, Window: "@2"})
			window, pane := snapshot.Windows[0], snapshot.Panes[0]
			window.ID, window.ActivePane = "@2", "%2"
			pane.ID, pane.Native, pane.Window, pane.Identity = "%2", "b", "@2", nil
			snapshot.Windows, snapshot.Panes = append(snapshot.Windows, window), append(snapshot.Panes, pane)
			continue
		}
		snapshot.Panes[0].Identity = &workspace.SnapshotIdentity{ID: name, Name: name, Lifetime: "saved", Binding: "b-" + name}
	}
	if _, err := workspace.PublishRecorded(root, snapshot); err != nil {
		t.Fatal(err)
	}
}
