//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func sessionRunWorld(t *testing.T) *restartWorld {
	t.Helper()
	bin := t.TempDir()
	exe := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, t.Context(), exe, "../../cmd/tmt")
	buildPrivateFixture(t, t.Context(), filepath.Join(bin, "claude"), "../../test/fixtures/fakeagent")
	tmuxtest.TraceWrapper(t, bin)
	server := tmuxtest.StartDefault(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := restartWorldOn(t, dir, exe, bin, server)
	w.env = invoke.OverlayEnv(w.env, []string{"TMUX_TMPDIR=" + filepath.Dir(filepath.Dir(server.Socket))})
	return w
}

func TestRunSessionResumeForwardsMissingOptionsAnswer(t *testing.T) {
	w := sessionRunWorld(t)
	person := w.begin("worker", "claude", "--append-system-prompt private")
	w.quit("worker", person)
	w.backAtShell(person)
	w.say(person, w.tmt+" run --host tmux --session resumed --resume worker")
	w.shows(person, "Start it like this? [y/n]")
	w.shows(person, "--append-system-prompt")
	w.say(person, "y")
	w.shows(person, "worker started in tmux")
	pane := strings.TrimSpace(w.server.Run("list-panes", "-t", "=resumed:", "-F", "#{pane_id}"))
	w.runsIn("worker", pane, 2)
	// Agreement can also be remembered. Check the actual pane command so
	// that a saved answer alone cannot make this test pass.
	command := w.server.Run("display-message", "-p", "-t", pane, "#{pane_start_command}")
	if !strings.Contains(command, "--accept-missing-options") {
		t.Fatalf("resume did not forward the answer: %s", command)
	}
	w.gave(2, "claude", "--resume")
	w.gaveNone(2, "--append-system-prompt", "--accept-missing-options")
}

func TestRunSessionFromScript(t *testing.T) {
	w := sessionRunWorld(t)
	server, dir := w.server, w.dir
	panes := func() string {
		return server.Run("list-panes", "-a", "-F", "#{session_name} #{window_name} #{pane_id}")
	}
	ids := func() string {
		return server.Run("list-panes", "-a", "-F", "#{session_id} #{window_id} #{pane_id}")
	}
	before := ids()
	args := []string{"run", "--host", "tmux", "--session", "Team 7", "--json", "--save"}
	online := w.env
	empty := t.TempDir()
	w.env = invoke.OverlayEnv(online, []string{"TMUX_TMPDIR=" + empty})
	if refusal := w.run(3, append(args, "Worker", "claude")...); !strings.Contains(refusal, "Open tmux first") {
		t.Fatalf("missing server: %s", refusal)
	}
	if entries, err := os.ReadDir(empty); err != nil || len(entries) != 0 {
		t.Fatalf("changed empty server directory: %v, %v", entries, err)
	}
	w.env = online
	w.run(1, append(args, "--model", "bad!", "Worker", "claude")...)
	w.run(1, append(args, "Worker", "/does-not-exist/command")...)
	if after := ids(); after != before {
		t.Fatalf("refused launch opened a pane: %s", after)
	}
	tail := []string{"--session-id", "f91a9473-391b-4056-a862-50f8dfbcab03", "a 'quoted' $word"}
	out := w.run(0, append(append(args, "Worker", "claude"), tail...)...)
	var report sessionRunReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.Status != "started" || report.Member != "Worker" ||
		report.Session != "Team 7" || report.Host != "tmux" || report.Pane == "" || !strings.Contains(report.Message, "created") {
		t.Fatalf("run: %s, %v", out, err)
	}
	w.gave(1, "claude", tail...)
	if got := w.given()[0].Folder; got != dir {
		t.Fatalf("folder %q, want %q", got, dir)
	}
	if got := w.member("Worker"); got.Pane != report.Pane || got.RunningDriver != "claude" {
		t.Fatalf("member %+v", got)
	}
	opened := panes()
	openedIDs := ids()
	if !strings.Contains(opened, "Team 7 Worker "+report.Pane+"\n") {
		t.Fatalf("windows: %s", opened)
	}
	if refusal := w.run(5, append(args, "Worker", "claude")...); !strings.Contains(refusal, "resume --move") || !strings.Contains(refusal, report.Pane) || ids() != openedIDs {
		t.Fatalf("repeat: %s, panes %s", refusal, panes())
	}

	// A second request uses the existing session. The original window
	// stays selected, even when the new agent exits during startup.
	w.mode("claude-die", true)
	failed := w.run(1, append(args, "Next", "claude")...)
	var next sessionRunReport
	if err := json.Unmarshal([]byte(failed), &next); err != nil || next.Status != "unconfirmed" ||
		next.Pane == "" || next.Pane == report.Pane || !strings.Contains(next.Message, next.Pane) ||
		!strings.Contains(next.Message, flavor.Binary+" check -- Next") {
		t.Fatalf("unconfirmed: %s, %v", failed, err)
	}
	if got := panes(); !strings.Contains(got, "Team 7 Next "+next.Pane+"\n") ||
		strings.Count(got, "Team 7 ") != 2 || len(w.given()) != 2 {
		t.Fatalf("failed start retried or pane lost: %s, starts %+v", got, w.given())
	}
	if current := strings.TrimSpace(server.Run("display-message", "-p", "-t", "=Team 7:", "#{pane_id}")); current != report.Pane {
		t.Fatalf("focus moved from %s to %s", report.Pane, current)
	}
	closed := w.run(0, "stop", "Worker", "--close", "--json")
	var stopped struct{ Outcome, Pane string }
	if err := json.Unmarshal([]byte(closed), &stopped); err != nil || stopped.Outcome != "stopped" || stopped.Pane != "closed" {
		t.Fatalf("stop: %s (%v)", closed, err)
	}
	if got := panes(); strings.Contains(got, "Team 7 Worker ") || !strings.Contains(got, "Team 7 Next "+next.Pane+"\n") {
		t.Fatalf("wrong window closed: %s", got)
	}
}
