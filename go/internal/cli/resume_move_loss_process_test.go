//go:build darwin || linux

package cli

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

const (
	endsTurn  = "its running turn ends and does not go on"
	losesText = `the unsent text in its input line is lost ("half a thought")`
)

// stays checks that no move stopped the agent.
func (w *restartWorld) stays(name, pane string) {
	w.t.Helper()
	if member := w.member(name); member.Pane != pane || len(w.starts()) != 1 || len(w.ended()) != 0 {
		w.t.Fatalf("%s is in %s after %d starts and %d ends, want it untouched in %s", name, member.Pane, len(w.starts()), len(w.ended()), pane)
	}
}

// busyWithDraft leaves the member in a turn, with a text that was not sent.
func (w *restartWorld) busyWithDraft(name, pane string) {
	w.t.Helper()
	w.mode("claude-work", true)
	w.say(pane, "work")
	w.until(name+" at work", func() bool { return w.member(name).Session.Activity.State == "working" })
	w.server.Run("send-keys", "-t", pane, "-l", "❯ half a thought")
	w.shows(pane, "half a thought")
}

// letsGo has the fake agent see the stop, which it does not during its work.
func (w *restartWorld) letsGo() {
	w.t.Helper()
	w.mode("claude-work", false)
}

func movesAskFirst(t *testing.T, w *restartWorld) {
	first := w.start("worker", "claude")
	w.busyWithDraft("worker", first)

	// Without a person's terminal it refuses, and says what is lost and how to go on.
	status, text := w.detached("resume", "worker", "--move", "--host", "pty")
	for _, part := range []string{endsTurn, losesText, "Nothing was stopped.", flavor.Binary + " resume --now --host pty --move -- worker"} {
		if status != 5 || !strings.Contains(text, part) {
			t.Fatalf("exit %d without %q:\n%s", status, part, text)
		}
	}
	w.stays("worker", first)

	// The default is no.
	p := w.person()
	p.answers("resume --move worker", losesText, "")
	p.shows("worker stays where it is.")
	w.stays("worker", first)

	p.answers("resume --move worker", endsTurn, "y")
	w.letsGo()
	w.until("worker moved", func() bool { return len(w.starts()) == 2 && w.member("worker").Pane == p.pane })
	w.idle("worker", "claude", p.pane)

	// An idle member with an empty input line moves without a question.
	second := w.terminal()
	w.say(second, w.tmt+" resume --move worker")
	w.idle("worker", "claude", second)

	// The option says yes at once.
	w.busyWithDraft("worker", second)
	third := w.terminal()
	w.say(third, w.tmt+" resume --move --now worker")
	w.letsGo()
	w.until("worker moved at once", func() bool { return len(w.starts()) == 4 && w.member("worker").Pane == third })
}

func movesAskFirstIntoTheBuiltInHost(t *testing.T, w *restartWorld) {
	first := w.start("worker", "claude")
	w.busyWithDraft("worker", first)
	w.endBuiltInLater()
	p := w.person()
	p.answers("resume --host pty --move worker", losesText, "n")
	p.shows("worker stays where it is.")
	w.stays("worker", first)
	p.answers("resume --host pty --move worker", endsTurn, "y")
	w.letsGo()
	w.until("worker in a built-in terminal", func() bool {
		return len(w.starts()) == 2 && strings.HasPrefix(w.member("worker").Pane, "pty_")
	})
	if listed := w.run(0, "ls"); !strings.Contains(listed, "pty") {
		t.Fatalf("the list does not name the host:\n%s", listed)
	}
}
