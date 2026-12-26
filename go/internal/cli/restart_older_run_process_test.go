//go:build darwin || linux

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// changedTmt builds this tmt with some files changed: name to the regular
// expression that finds the text and what comes in its place, or to a whole new
// file when the expression is empty.
func changedTmt(t *testing.T, changes map[string][2]string) string {
	t.Helper()
	dir, replaced := t.TempDir(), map[string]string{}
	for name, change := range changes {
		source, err := filepath.Abs(name)
		if err != nil {
			t.Fatal(err)
		}
		changed := change[1]
		if change[0] != "" {
			text, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			if changed = regexp.MustCompile(change[0]).ReplaceAllString(string(text), change[1]); changed == string(text) {
				t.Fatalf("%s has no %s", name, change[0])
			}
		}
		replaced[source] = filepath.Join(dir, strconv.Itoa(len(replaced))+filepath.Ext(name))
		if err := os.WriteFile(replaced[source], []byte(changed), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	overlay, err := json.Marshal(map[string]any{"Replace": replaced})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(path, overlay, 0o600); err != nil {
		t.Fatal(err)
	}
	built := filepath.Join(dir, flavor.Binary)
	if out, err := clitest.FixtureBuild(t.Context(), append(fixtureBuildFlags(), "-overlay", path, "-o", built, "../../cmd/tmt")...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return built
}

// A launcher runs for as long as its agent, and meanwhile an update can change
// the store so that the launcher cannot read it any more.
func TestRestartKeepsThePlaceOfAMemberFromBeforeAnUpdate(t *testing.T) {
	agents := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		buildPrivateFixture(t, t.Context(), filepath.Join(agents, name), "../../test/fixtures/fakeagent")
	}
	// The next tmt changes the store once more.
	next := changedTmt(t, map[string][2]string{
		"../adapters/storage/migration_names.go":                                    {`(?m)^}`, "\t\"a change that comes with an update\",\n}"},
		fmt.Sprintf("../adapters/storage/schema/%03d.sql", storage.SchemaVersion+1): {"", "CREATE TABLE later_update (id INTEGER PRIMARY KEY) STRICT;\n"},
	})
	running := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, t.Context(), running, "../../cmd/tmt")
	deaf := changedTmt(t, map[string][2]string{"member_operation.go": {`arguments = askCurrentToTakeOver\(.*\)`, "_ = askCurrentToTakeOver"}})
	for _, launcher := range []struct {
		name, path string
		asks       bool
	}{{"it asks the installed tmt", running, true}, {"it is from before it could ask", deaf, false}} {
		t.Run(launcher.name, func(t *testing.T) {
			t.Parallel()
			// The update puts another file in the place of the running one.
			update := func(t *testing.T, w *restartWorld) {
				t.Helper()
				// A process's start is known to the second.
				time.Sleep(2 * time.Second)
				file := w.tmt + "-update"
				if err := os.Link(next, file); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(file, w.tmt); err != nil {
					t.Fatal(err)
				}
				w.run(0, "ls")
				var version int
				if err := w.database().QueryRow("SELECT max(version) FROM _migrations").Scan(&version); err != nil || version != storage.SchemaVersion+1 {
					t.Fatalf("store version %d (%v), want %d", version, err, storage.SchemaVersion+1)
				}
			}
			older := func(t *testing.T) (*restartWorld, string) {
				bin := t.TempDir()
				tmt := filepath.Join(bin, flavor.Binary)
				for name, from := range map[string]string{flavor.Binary: launcher.path, "claude": filepath.Join(agents, "claude"), "codex": filepath.Join(agents, "codex")} {
					if err := os.Link(from, filepath.Join(bin, name)); err != nil {
						t.Fatal(err)
					}
				}
				tmuxtest.TraceWrapper(t, bin)
				w := newRestartWorld(t, tmt, bin)
				pane := w.start("worker", "claude")
				update(t, w)
				return w, pane
			}
			panes := func(w *restartWorld) int {
				return len(strings.Fields(w.server.Run("list-panes", "-a", "-F", "#{pane_id}")))
			}
			t.Run("in its shell", func(t *testing.T) {
				t.Parallel()
				w, pane := older(t)
				session := w.starts()[0].Session
				if out := w.run(0, "restart", "--effort", "high", "--", "worker"); strings.Contains(out, "new tmux pane") {
					t.Fatalf("a place that is kept: %s", out)
				}
				for _, want := range []struct{ tool, session string }{{"claude", session}, {"codex", ""}, {"claude", session}} {
					member := w.settled("worker", "done", "failed")
					starts := w.starts()
					last := starts[len(starts)-1]
					if member.Operation.State != "done" || member.Operation.Reason != "" || member.Pane != pane || last.Pane != pane ||
						member.RunningDriver != want.tool || want.session != "" && last.Session != want.session || panes(w) != 2 {
						t.Fatalf("member %+v operation %+v\nstart %+v\n%s", member, member.Operation, last, w.screens())
					}
					if len(starts) == 3 {
						return
					}
					next := map[string]string{"claude": "codex", "codex": "claude"}[want.tool]
					w.run(0, "restart", "--driver", next, "--", "worker")
				}
			})
			t.Run("in the built-in terminal", func(t *testing.T) {
				t.Parallel()
				w := newBuiltInWorldOf(t, "worker", launcher.path)
				w.until("idle", func() bool { return w.member("worker").Session.Activity.State == "idle" })
				before := w.member("worker")
				viewer := w.terminal()
				w.say(viewer, launcher.path+" attach worker")
				w.answers(viewer, "before")
				update(t, w)
				// The first restart also brings a launcher that is as new as the store.
				for _, effort := range []string{"high", "low"} {
					if out := w.run(0, "restart", "--effort", effort, "--", "worker"); strings.Contains(out, "Show it there again with: "+flavor.Binary+" attach -- worker") != (effort == "high") {
						t.Fatalf("the restart does not say what a terminal that shows it may do: %s", out)
					}
					member := w.settled("worker", "done", "failed")
					starts := w.starts()
					last := starts[len(starts)-1]
					if member.Operation.State != "done" || member.Operation.Reason != "" || member.Pane != before.Pane ||
						last.Session != starts[0].Session || last.Effort != effort {
						t.Fatalf("member %+v operation %+v, before %+v\nstart %+v", member, member.Operation, before, last)
					}
					if !launcher.asks && effort == "high" {
						// The stand-in prints nothing that would end the question by itself.
						w.shows(viewer, "press Enter to leave")
						w.server.Run("send-keys", "-t", viewer, "Enter")
						w.shows(viewer, "resume with") // It cannot read where the member is.
						w.say(viewer, w.tmt+" attach worker")
					}
					w.answers(viewer, "after "+effort)
				}
			})
			t.Run("beside a program of its shell", func(t *testing.T) {
				t.Parallel()
				w, pane := older(t)
				w.say(w.shell(), "true") // Another pane is nobody's business.
				w.server.Run("send-keys", "-t", pane, "C-z")
				w.until("suspended", func() bool {
					return strings.Contains(w.server.Run("capture-pane", "-p", "-t", pane), "uspended") || strings.Contains(w.server.Run("capture-pane", "-p", "-t", pane), "topped")
				})
				w.say(pane, "sleep 987 & fg %1")
				w.until("running again", func() bool { return w.member("worker").Session.Activity.State == "idle" })
				before := panes(w)
				out := w.run(0, "restart", "--", "worker")
				member := w.settled("worker", "done", "failed")
				kept := member.Pane == pane && member.Operation.Reason == "" && panes(w) == before
				moved := member.Pane != pane && strings.Contains(member.Operation.Reason, "tmux pane "+pane+" is left") && panes(w) == before+1 &&
					strings.Contains(w.run(0, "ls", "--", "worker"), "is left without one") &&
					strings.Contains(w.server.Run("list-panes", "-a", "-F", "#{pane_id}"), pane)
				if member.Operation.State != "done" || !strings.Contains(out, "it may come back in a new tmux pane") || kept == moved || kept != launcher.asks {
					t.Fatalf("%s\nmember %+v operation %+v\n%s", out, member, member.Operation, w.screens())
				}
			})
		})
	}
}
