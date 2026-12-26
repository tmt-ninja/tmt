//go:build darwin || linux

package cli

import (
	"database/sql"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// answered finds the exit status, not the command line that asks for it.
var answered = regexp.MustCompile(` exit=\d`)

// No way to resume starts a second agent on a conversation whose first one
// still runs, whatever became of the member's binding (#8964).
func TestResumeNeverStartsASecondAgent(t *testing.T) {
	bin := t.TempDir()
	tmt := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	for _, name := range []string{"claude", "codex"} {
		buildPrivateFixture(t, t.Context(), filepath.Join(bin, name), "../../test/fixtures/fakeagent")
	}
	tmuxtest.TraceWrapper(t, bin)
	run := func(name string, body func(*testing.T, *restartWorld)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newRestartWorld(t, tmt, bin)
			body(t, w)
		})
	}
	// refused runs a resume in a new pane and answers what it said and its exit
	// status; a start fails the test.
	refused := func(t *testing.T, w *restartWorld, args string) string {
		t.Helper()
		starts := len(w.starts())
		pane := w.shell()
		w.say(pane, tmt+" resume "+args+"; echo exit=$?")
		var screen string
		w.until("an answer to resume "+args, func() bool {
			if got := w.starts(); len(got) != starts {
				t.Fatalf("resume %s started %+v\n%s", args, got[starts:], w.screens())
			}
			screen = strings.Join(strings.Fields(w.server.Run("capture-pane", "-p", "-J", "-t", pane)), " ")
			return answered.MatchString(screen)
		})
		w.server.Run("kill-pane", "-t", pane)
		return screen
	}
	// running waits until TMT has recorded the process of start number n.
	running := func(w *restartWorld, n int) {
		w.until("recorded", func() bool { return len(w.starts()) == n && w.recorded("worker") == "running" })
	}
	expect := func(t *testing.T, said string, words ...string) {
		t.Helper()
		for _, word := range words {
			if !strings.Contains(said, word) {
				t.Errorf("missing %q in: %s", word, said)
			}
		}
	}
	// suspend stops the agent with Ctrl-Z and unbinds its pane.
	suspend := func(w *restartWorld, pane string) {
		w.server.Run("send-keys", "-t", pane, "C-z")
		w.until("suspended", func() bool {
			return strings.Contains(w.server.Run("capture-pane", "-p", "-J", "-t", pane), "Stopped")
		})
		w.say(pane, tmt+" unbind; echo unbound=$?")
		w.until("unbound", func() bool {
			return strings.Contains(w.server.Run("capture-pane", "-p", "-J", "-t", pane), "\nunbound=0")
		})
	}
	// comes ends the first agent, which runs again, then resumes the member elsewhere.
	comes := func(t *testing.T, w *restartWorld, pane, args, session string) {
		t.Helper()
		w.say(pane, "/quit")
		w.until("ended", func() bool {
			return slices.ContainsFunc(w.records(), func(r fakeAgentRecord) bool { return r.Kind == "end" && r.Pane == pane })
		})
		starts := len(w.starts())
		w.say(w.shell(), tmt+" resume "+args)
		w.until("resumed", func() bool { return len(w.starts()) == starts+1 })
		if last := w.starts()[starts]; last.Session != session || !last.Resumed {
			t.Fatalf("resumed %+v, want %s", last, session)
		}
	}

	run("a switch to the same tool after an unbind", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		session := w.starts()[0].Session
		suspend(w, pane)
		for _, args := range []string{"--driver claude worker", "worker", "--move worker"} {
			said := refused(t, w, args)
			expect(t, said, "is suspended in process", "with: fg", "exit=5")
			if strings.Contains(said, "kill ") {
				t.Errorf("kill does nothing to a suspended agent: %s", said)
			}
		}
		w.say(pane, "fg")
		comes(t, w, pane, "--driver claude worker", session)
	})
	run("a resumed codex before its first turn", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "codex")
		session := w.starts()[0].Session
		w.say(pane, "/quit")
		w.until("ended", func() bool { return w.recorded("worker") == "ended" })
		pane = w.shell()
		w.say(pane, tmt+" resume worker")
		running(w, 2)
		suspend(w, pane)
		for _, args := range []string{"worker", "--driver codex worker", "--move worker"} {
			expect(t, refused(t, w, args), "is suspended in process", "exit=5")
		}
		// It runs on, and nothing but the detached record knows it.
		w.say(pane, "fg")
		expect(t, refused(t, w, "--driver codex worker"), "still runs in process", "resume --driver codex", "exit=5")
		comes(t, w, pane, "worker", session)
	})
	run("an agent that has not reported its session", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "codex")
		session := w.starts()[0].Session
		w.say(pane, "/quit")
		w.until("ended", func() bool { return w.recorded("worker") == "ended" })
		w.mode("codex-still", true)
		w.say(pane, tmt+" resume --new worker")
		running(w, 2)
		for _, args := range []string{"worker", "--move worker"} {
			expect(t, refused(t, w, args), "already running in tmux pane "+pane, "has not reported its session yet", "focus -- worker", "exit=5")
		}
		// Once it has ended, its open pane does not keep the member.
		w.say(pane, "/quit")
		w.until("the new codex ended", func() bool { return w.recorded("worker") == "ended" })
		w.say(w.shell(), tmt+" resume --move worker")
		w.until("moved", func() bool { return len(w.starts()) == 3 })
		if last := w.starts()[2]; last.Session != session || last.Pane == pane {
			t.Fatalf("moved %+v, want session %s outside %s", last, session, pane)
		}
	})
	run("a pane that lost its mark", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.server.Run("set-option", "-pu", "-t", pane, tmux.AgentOption)
		expect(t, refused(t, w, "--move worker"), "lost the mark", "run in it: "+flavor.Binary+" name --save worker",
			"run in it: "+flavor.Binary+" unbind", "Then run here: "+flavor.Binary+" resume -- worker", "exit=5")
	})
}

// shell opens a window with a shell and answers its pane.
// Without exec, tmux on Linux leaves `sh -c` above the shell, which a pane that
// a person opens does not have.
func (w *restartWorld) shell() string {
	return strings.TrimSpace(w.server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-c", w.dir, "-e", "PATH="+w.path, "exec /bin/sh"))
}

// recorded is the runtime state that the store has for the member's agent.
func (w *restartWorld) recorded(name string) string {
	w.t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(w.root.Database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	rows := storagetest.QueryRows(w.t, w.ctx, db, `SELECT b.runtime_state AS state FROM bindings b JOIN identities i ON i.id=b.identity_id
		WHERE i.name=? AND b.runtime_pid IS NOT NULL`, name)
	if len(rows) == 0 {
		return ""
	}
	return rows[0]["state"].(string)
}
