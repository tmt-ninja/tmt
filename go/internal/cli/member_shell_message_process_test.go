//go:build darwin || linux

package cli

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// A shell that a person opened in a member's terminal gets no message, also
// after `tmt this` bound it again. An agent that they start there gets it
// (#9248).
func TestAMembersShellGetsNoMessage(t *testing.T) {
	w := newBuiltInWorld(t, "worker")
	id := map[string]any{"identityId": w.member("worker").ID}
	view := w.person().pane
	screen := func() string { return w.server.Run("capture-pane", "-p", "-S", "-", "-t", view) }
	shows := func(text string) {
		t.Helper()
		w.until("showing "+text, func() bool { return strings.Contains(screen(), text) })
	}
	refused := func(code string) {
		t.Helper()
		got := w.run(1, "talk", "worker", "echo typed", "--detach", "--json")
		if answer := jsonObject(t, got); field(answer, "error.code") != code {
			t.Fatalf("talk: want %s, got %s", code, got)
		}
		w.say(view, "echo after-$((40+2))")
		shows("after-42")
		if text := screen(); strings.Contains(text, "echo typed") || strings.Contains(text, "tmt-reply") {
			t.Fatalf("the shell got the message:\n%s", text)
		}
		w.say(view, "clear")
	}

	w.say(view, w.tmt+" attach worker")
	w.say(view, "/quit")
	shows("press Enter to leave")
	w.server.Run("send-keys", "-t", view, "Enter")
	id["kind"] = "shell"
	if answer := w.api("terminal.relaunch", id); answer.Error.Code != "" {
		t.Fatalf("no shell: %+v", answer.Error)
	}
	w.say(view, w.tmt+" attach worker")
	w.say(view, "echo in:$TMT_PTY_PANE.")
	shows("in:" + w.member("worker").Pane + ".")
	refused("MEMBER_ENDED")

	w.say(view, flavor.Binary+" this worker; echo bound:$?.")
	shows("bound:0.")
	refused("RECIPIENT_NOT_AGENT")

	w.say(view, "cat")
	w.until("cat in front", func() bool {
		delete(id, "kind")
		return w.api("terminal.stream", id).Foreground != "shell"
	})
	w.run(0, "talk", "worker", "for the program", "--detach", "--json")
	shows("for the program")
}
