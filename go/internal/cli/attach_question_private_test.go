//go:build darwin || linux

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// A person types "y" and Enter before `tmt attach` asks whether the member's
// pane may become the active one for everybody, and then answers no.
func TestTypingBeforeAttachAsksChangesNoPane(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	w := newFocusWorld(t)
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	if err := os.Symlink(w.tmux, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	member := w.newSession("crew")
	other := w.tmuxText("split-window", "-t", member, "-P", "-F", "#{pane_id}", "cat")
	gate := filepath.Join(w.world, "gate")
	nativeRoot, goRoot := filepath.Join(w.world, "unused-native"), w.state
	if flavor.NativeCompatible {
		nativeRoot, goRoot = w.state, filepath.Join(w.world, "unused-go")
	}
	env := "env -i HOME='" + w.world + "' XDG_CONFIG_HOME='" + w.world + "/config' TMT_HOME='" + nativeRoot + "' TMT_GO_HOME='" + goRoot +
		"' TERM=xterm-256color PATH='" + bin + ":" + clitest.ToolPath + "' "
	identity := "TMUX='" + w.server.Socket + "," + w.tmuxText("display-message", "-p", "-t", member, "#{pid}") + ",0' TMUX_PANE='" + member + "' "
	person := w.tmuxText("new-session", "-d", "-s", "person", "-x", "200", "-y", "50", "-P", "-F", "#{pane_id}",
		env+identity+launcher+" add "+member+" member; echo waiting; until test -e '"+gate+"'; do sleep 0.02; done; "+
			env+launcher+" attach -- member; echo left; exec cat")
	shows := func(text string) {
		t.Helper()
		for !strings.Contains(w.tmuxText("capture-pane", "-p", "-t", person), text) {
			if ctx.Err() != nil {
				t.Fatalf("%q never shown in\n%s", text, w.tmuxText("capture-pane", "-p", "-t", person))
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	shows("waiting")
	w.tmuxText("send-keys", "-t", person, "y", "Enter")
	shows("waiting\ny")
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	shows("Show it? [y/N]")
	w.tmuxText("send-keys", "-t", person, "n", "Enter")
	shows("Nothing changed.")
	shows("left")
	if active := w.tmuxText("display-message", "-p", "-t", "=crew:", "#{pane_id}"); active != other {
		t.Fatalf("the active pane is %s, want %s", active, other)
	}
}
