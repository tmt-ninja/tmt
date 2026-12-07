package workspace

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// restoreFenceRunner records every tmux call of a restore and runs before
// once, ahead of the first call whose arguments contain match.
type restoreFenceRunner struct {
	process.Runner
	path   string
	match  string
	before func()
	calls  []string
}

func (r *restoreFenceRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if spec.Path == r.path {
		call := strings.Join(spec.Args, " ")
		r.calls = append(r.calls, call)
		if r.before != nil && strings.Contains(call, r.match) {
			before := r.before
			r.before = nil
			before()
		}
	}
	return r.Runner.Run(ctx, spec)
}

// restoreFenceWord is one word of a guarded restore command as it reaches
// tmux: double-quoted octal bytes (tmux restoreCommand).
func restoreFenceWord(value string) string {
	var word strings.Builder
	word.WriteByte('"')
	for _, b := range []byte(value) {
		fmt.Fprintf(&word, "\\%03o", b)
	}
	word.WriteByte('"')
	return word.String()
}

// restoreFenceDocument saves one session with one 80x24 window split 20|59,
// which a plain half split never produces. The capture time is part of the
// restored-session marker, so each case on one server needs its own.
func restoreFenceDocument(socket, session, cwd string, capturedAtMs uint64) Document {
	layout := layoutWithChecksum("80x24,0,0{20x24,0,0,1,59x24,21,0,2}")
	return Document{Snapshot: Snapshot{
		CapturedAtMs: capturedAtMs,
		Server:       SnapshotServer{Socket: socket},
		Sessions:     []SnapshotSession{{ID: "$1", Name: session, Windows: []SnapshotLink{{Index: 0, Window: "@1", Active: true}}}},
		Windows: []SnapshotWindow{{ID: "@1", Name: "fenced", Layout: layout, VisibleLayout: layout,
			Width: 80, Height: 24, ActivePane: "%1"}},
		Panes: []SnapshotPane{
			{ID: "%1", Window: "@1", Index: 0, Left: 0, Top: 0, Width: 20, Height: 24, Cwd: cwd},
			{ID: "%2", Window: "@1", Index: 1, Left: 21, Top: 0, Width: 59, Height: 24, Cwd: cwd},
		},
	}}
}

// Native tmux/workspace_restore/tests.rs:549
// owned_window_layout_detection_is_fenced_and_precedes_application, as a Go
// row on a private server (native scripts tmux; Go's restore host has no
// scripted runner). Matched: the live #{window_layout} is read through the
// restore's fence after the resize and before any select-layout, and a
// refused read applies nothing. The intact case is the positive control on
// the same server: the layout is applied and the size override released.
//
// Divergence for the final gap review (Ben decides): after a refused read
// native still releases the window, because release_window_size fences on
// the server alone (tmux/workspace_restore.rs:983-998, `&[]`). Go fences the
// release on the created pane as well (its live process, pane_id, pane_pid
// and window_id, tmux guardAt), so once that pane's process was replaced or
// the pane was moved to another window the release is refused too. The
// user-visible effect: the window stays pinned to the saved size
// (window-size manual) until someone unsets it. Both triggers end the same
// way, so they are one divergence. The row can assert the release in the
// intact case only because this restore set manual itself: Go releases only
// while the window is still manual (go-5's condition), never native's
// unconditional unset.
func TestWorkspaceRestoreReadsTheLiveLayoutThroughItsFenceBeforeApplyingIt(t *testing.T) {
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
	detection, apply := restoreFenceWord("#{window_layout}"), restoreFenceWord("select-layout")
	lines := func(args ...string) []string {
		return strings.Split(strings.TrimSpace(server.Run(args...)), "\n")
	}
	for index, test := range []struct {
		session string
		// breakFence changes the first created pane before the detection.
		breakFence func(pane string)
	}{
		{session: "fence-intact"},
		{session: "fence-moved", breakFence: func(pane string) { server.Run("break-pane", "-d", "-s", pane) }},
		{session: "fence-respawned", breakFence: func(pane string) { server.Run("respawn-pane", "-k", "-t", pane) }},
	} {
		prepared, err := PrepareLayout(restoreFenceDocument(server.Socket, test.session, cwd, uint64(index)+1))
		if err != nil {
			t.Fatalf("%s: %v", test.session, err)
		}
		runner := &restoreFenceRunner{path: path, match: detection}
		var window, layoutAfterBreak string
		if test.breakFence != nil {
			runner.before = func() {
				created := lines("list-panes", "-s", "-t", "="+test.session, "-F", "#{window_id} #{pane_id} #{pane_pid}")
				first := strings.Fields(created[0])
				if len(created) != 2 || len(first) != 3 {
					t.Fatalf("%s: panes before detection = %q", test.session, created)
				}
				window = first[0]
				if got := lines("show-options", "-wqv", "-t", window, "window-size")[0]; got != "manual" {
					t.Fatalf("%s: window-size before detection = %q, want manual", test.session, got)
				}
				test.breakFence(first[1])
				after := lines("display-message", "-p", "-t", first[1], "#{window_id} #{pane_pid}")[0]
				if after == first[0]+" "+first[2] {
					t.Fatalf("%s: fixture did not break the fence: %s", test.session, after)
				}
				layoutAfterBreak = lines("display-message", "-p", "-t", window, "#{window_layout}")[0]
			}
		}
		result, err := prepared.Restore(t.Context(), tmux.Client{Path: path, Process: runner}, home.Root{}, false, "")
		if err != nil {
			t.Fatalf("%s: %v", test.session, err)
		}
		read := slices.IndexFunc(runner.calls, func(call string) bool { return strings.Contains(call, detection) })
		applied := slices.IndexFunc(runner.calls, func(call string) bool { return strings.Contains(call, apply) })
		if read < 0 || applied >= 0 && applied < read {
			t.Fatalf("%s: detection at call %d, select-layout at call %d", test.session, read, applied)
		}
		if test.breakFence == nil {
			if len(result.Failures) != 0 || len(result.Windows) != 1 || applied < 0 {
				t.Fatalf("%s: restore = %+v, select-layout at call %d", test.session, result, applied)
			}
			window = result.Windows[0].Native
			if got := lines("list-panes", "-t", window, "-F", "#{pane_left} #{pane_width}"); !slices.Equal(got, []string{"0 20", "21 59"}) {
				t.Fatalf("%s: applied geometry = %q", test.session, got)
			}
			if got := lines("show-options", "-wqv", "-t", window, "window-size")[0]; got != "" {
				t.Fatalf("%s: window-size after the restore = %q, want released", test.session, got)
			}
			continue
		}
		if runner.before != nil {
			t.Fatalf("%s: the fence was never broken", test.session)
		}
		if len(result.Failures) != 1 || len(result.Sessions) != 1 || result.Sessions[0].Action != "partial" {
			t.Fatalf("%s: restore after a refused detection = %+v", test.session, result)
		}
		if applied >= 0 {
			t.Fatalf("%s: select-layout sent after a refused detection: %s", test.session, runner.calls[applied])
		}
		if got := lines("display-message", "-p", "-t", window, "#{window_layout}")[0]; got != layoutAfterBreak {
			t.Fatalf("%s: layout changed from %q to %q", test.session, layoutAfterBreak, got)
		}
		// The divergence: native has released this window by now.
		if got := lines("show-options", "-wqv", "-t", window, "window-size")[0]; got != "manual" {
			t.Fatalf("%s: window-size after the refused restore = %q; Go keeps manual here (labelled divergence)", test.session, got)
		}
	}
}
