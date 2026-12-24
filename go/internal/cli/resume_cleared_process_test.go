package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Any command that finds a lost pane clears its record, `tmt ls` for example.
// Wherever that meets a resume of the same member, the resume starts it (#8844).
func TestResumeStartsAMemberWhoseLostRecordIsClearedMeanwhile(t *testing.T) {
	bin := t.TempDir()
	tmt := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	buildPrivateFixture(t, t.Context(), filepath.Join(bin, "claude"), "../../test/fixtures/fakeagent")
	// The tmux of the resume runs `tmt ls` before its call number <clear>.
	tmuxtest.TraceWrapper(t, bin)
	traced := filepath.Join(bin, "tmux.traced")
	if err := os.Rename(filepath.Join(bin, "tmux"), traced); err != nil {
		t.Fatal(err)
	}
	clear := filepath.Join(bin, "clear")
	script := fmt.Sprintf(`#!/bin/sh
if [ -n "$RESUMING" ] && [ -f '%[1]s' ]; then
	left=$(($(cat '%[1]s') - 1))
	if [ $left -gt 0 ]; then echo $left > '%[1]s'; else rm '%[1]s'; RESUMING= '%[2]s' ls > /dev/null 2>&1; fi
fi
exec '%[3]s' "$@"
`, clear, tmt, traced)
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	w := newRestartWorld(t, tmt, bin)
	pane := w.start("worker", "claude")
	session := w.starts()[0].Session
	// The record of the lost pane is read and replaced within the first calls;
	// the later ones find the member bound to its new pane.
	for call := 1; call <= 15; call++ {
		// Whoever looks at the member here would clear the record too early.
		w.server.Run("kill-pane", "-t", pane)
		if err := os.WriteFile(clear, []byte(strconv.Itoa(call)), 0o600); err != nil {
			t.Fatal(err)
		}
		before := len(w.starts())
		pane = strings.TrimSpace(w.server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-c", w.dir, "-e", "PATH="+w.path, "/bin/sh"))
		w.say(pane, "RESUMING=1 "+tmt+" resume worker; echo resume ended")
		w.until(fmt.Sprintf("started, its record cleared at tmux call %d", call), func() bool {
			if strings.Contains(w.server.Run("capture-pane", "-p", "-J", "-t", pane), "\nresume ended") {
				t.Fatalf("not started, its record cleared at tmux call %d\n%s", call, w.screens())
			}
			return len(w.starts()) > before
		})
		if starts := w.starts(); len(starts) != before+1 || starts[before].Session != session || starts[before].Pane != pane {
			t.Fatalf("call %d: started %+v", call, starts[before:])
		}
		w.until("idle", func() bool { return w.member("worker").Session.Activity.State == "idle" })
		if _, err := os.Stat(clear); err == nil {
			t.Fatalf("a resume made fewer than %d tmux calls", call)
		}
	}
}
