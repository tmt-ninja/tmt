package workspace

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// slowTmux makes every tmux command of this world's tmt take longer, as on a
// computer that has just started and opens everything at once. No delay gives
// the ordinary tmux back.
func (w *restoreWorld) slowTmux(delay time.Duration) {
	w.t.Helper()
	real, err := lookPath("tmux", clitest.ToolPath)
	if err != nil {
		w.t.Fatal(err)
	}
	path := filepath.Join(w.wrapperDir, "tmux")
	script := fmt.Sprintf("#!/bin/sh\nsleep %.2f\nexec %s \"$@\"\n", delay.Seconds(), shellWord(real))
	if err := os.WriteFile(path+".next", []byte(script), 0700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Rename(path+".next", path); err != nil {
		w.t.Fatal(err)
	}
	w.warmExecutable(path)
}

// #8948: a restore had one limit for everything, so a slow computer left a
// session part restored and its members out.
func TestWorkspaceRestoreOnASlowComputerBringsEverybodyBackAtOnce(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		team.crash()
		// The ordinary world ends after 90 seconds; this restore may take longer.
		var cancel context.CancelFunc
		w.ctx, cancel = context.WithTimeout(t.Context(), 6*time.Minute)
		t.Cleanup(cancel)
		w.slowTmux(300 * time.Millisecond)
		var result restoredTeam
		began := time.Now()
		res := w.runJSON(restoreRun{outside: true, limit: 5 * time.Minute}, &result, "workspace", "restore", "--socket", w.socket)
		t.Logf("the restore took %s", time.Since(began).Round(time.Second))
		w.slowTmux(0)
		w.adoptServer()
		if res.ExitCode != 0 {
			t.Errorf("restore exit %d with %v and sessions %+v: %s", res.ExitCode, result.statuses(), result.Sessions, res.Stderr)
		}
		team.requirePlace("after the slow restore", before)
	})
}

// #8948: the sessions are complete before the first member starts, so each
// member's pane has to be found again when the restore ends between the two.
func TestWorkspaceRestoreStartsWhomOneThatEndedAfterTheLayoutDidNot(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		team.crash()
		w.slowTmux(100 * time.Millisecond)
		real, err := lookPath("tmux", clitest.ToolPath)
		if err != nil {
			t.Fatal(err)
		}
		tmux := func(args ...string) string {
			command := exec.CommandContext(w.ctx, real, append([]string{"-S", w.socket}, args...)...)
			command.Env = w.env(restoreRun{outside: true})
			out, _ := clitest.Output(command)
			return string(out)
		}
		first := exec.CommandContext(w.ctx, w.rt.executable, "workspace", "restore", "--socket", w.socket)
		first.Dir, first.Env = w.workspace, w.env(restoreRun{outside: true})
		if err := clitest.Start(first); err != nil {
			t.Fatal(err)
		}
		w.waitFor(30*time.Second, "the layout", func() bool {
			return len(strings.Fields(tmux("list-panes", "-a", "-F", "#{pane_id}"))) == scalePanes &&
				!strings.Contains(tmux("list-sessions", "-F", "#{@tmt.workspace-restored}"), restoreUnfinished)
		})
		_ = first.Process.Kill()
		_ = first.Wait()
		w.slowTmux(0)
		w.adoptServer()
		if started := strings.Count(tmux("list-panes", "-a", "-F", "#{pane_start_command}"), "resume"); started > scaleMembers/2 {
			t.Fatalf("%d members had started before the kill, so this proves little", started)
		}
		team.restore(0)
		team.requirePlace("after one more restore", before)
	})
}

// A restore that ends in the middle, by Ctrl-C or with its process, leaves
// sessions that the next one completes: no second session beside them, no pane
// twice, and nobody started a second time.
func TestWorkspaceRestoreCompletesWhatAStoppedOneLeft(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		team.crash()
		w.slowTmux(100 * time.Millisecond)
		panes := func() int {
			real, _ := lookPath("tmux", clitest.ToolPath)
			list := exec.CommandContext(w.ctx, real, "-S", w.socket, "list-panes", "-a", "-F", "#{pane_id}")
			list.Env = w.env(restoreRun{outside: true})
			out, err := clitest.Output(list)
			if err != nil {
				return 0
			}
			return len(strings.Fields(string(out)))
		}
		begin := func() (*exec.Cmd, *bytes.Buffer) {
			var out bytes.Buffer
			command := exec.CommandContext(w.ctx, w.rt.executable, "workspace", "restore", "--socket", w.socket)
			command.Dir, command.Env, command.Stdout, command.Stderr = w.workspace, w.env(restoreRun{outside: true}), &out, &out
			if err := clitest.Start(command); err != nil {
				t.Fatal(err)
			}
			return command, &out
		}
		first, _ := begin()
		w.waitFor(20*time.Second, "a part of the workspace to open", func() bool { return panes() >= 4 })
		if res := w.run(restoreRun{outside: true}, "workspace", "restore", "--socket", w.socket); res.ExitCode != 1 ||
			!strings.Contains(string(res.Stderr), "Another restore is still running") {
			t.Fatalf("a restore beside a running one = %d %s%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		_ = first.Process.Kill()
		_ = first.Wait()
		w.adoptServer()
		killed := panes()

		second, out := begin()
		w.waitFor(20*time.Second, "the next restore to go on", func() bool { return panes() >= killed+8 })
		if err := second.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		_ = second.Wait()
		stopped := panes()
		if text := out.String(); second.ProcessState.ExitCode() != 130 || !strings.Contains(text, "Stopped. What is open stays open.") ||
			!strings.Contains(text, "the restore was stopped before it started") || strings.Contains(text, "context ") {
			t.Fatalf("the stopped restore = %d %s", second.ProcessState.ExitCode(), text)
		}
		if stopped >= scalePanes {
			t.Fatalf("all %d panes were open before the stop, so this proves nothing", stopped)
		}

		w.slowTmux(0)
		result := team.restore(0)
		completed := slices.ContainsFunc(result.Sessions, func(session struct{ Name, Action string }) bool { return session.Action == "completed" })
		if !completed {
			t.Fatalf("no session was completed: %+v", result.Sessions)
		}
		after := team.place()
		if !slices.Equal(after.Layout, before.Layout) || !maps.Equal(after.Members, before.Members) {
			t.Fatalf("after the last restore:\npanes   %q\nwant    %q\nmembers %v\nwant    %v", after.Layout, before.Layout, after.Members, before.Members)
		}
	})
}
