//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// between runs change right after the next write of the given kind, in the same
// transaction: what another command does in that gap, at every run.
func (w *restartWorld) between(event, change string) (drop func()) {
	w.t.Helper()
	db := w.database()
	if _, err := db.ExecContext(w.ctx, "CREATE TRIGGER in_the_gap AFTER "+event+" BEGIN "+change+"; END"); err != nil {
		w.t.Fatal(err)
	}
	return func() {
		w.t.Helper()
		if _, err := db.ExecContext(w.ctx, "DROP TRIGGER in_the_gap"); err != nil {
			w.t.Fatal(err)
		}
	}
}

var endStatus = regexp.MustCompile(`(?m)^status \d`)

// backAtShell waits for the launcher of an ended agent, which still writes.
func (w *restartWorld) backAtShell(pane string) {
	w.t.Helper()
	w.say(pane, "echo shell-$((1+1))")
	w.shows(pane, "shell-2")
}

// losesTo resumes worker in pane with these options, which must refuse and name the way to winner.
func (w *restartWorld) losesTo(pane, winner, text string, starts int, options string) {
	w.t.Helper()
	w.say(pane, "clear; "+w.tmt+" resume worker"+options+"; echo status $?")
	var screen string
	w.until("answered in "+pane, func() bool {
		screen = w.screen(pane)
		return endStatus.MatchString(screen) // not the typed command itself
	})
	if !strings.Contains(screen, "status 5") || !strings.Contains(screen, text+winner) ||
		w.named(screen) != "focus -- worker" || strings.Contains(screen, "was stopped") {
		w.t.Fatalf("not refused with the way to %s:\n%s", winner, screen)
	}
	if got := w.starts(); len(got) != starts {
		w.t.Fatalf("starts = %+v, want %d", got, starts)
	}
}

// raceBesideTheOldPane: the member's own pane starts it while another pane,
// which found it ended too, takes its binding over (#9035).
func raceBesideTheOldPane(options string) func(*testing.T, *restartWorld) {
	return func(t *testing.T, w *restartWorld) {
		first := w.start("worker", "claude")
		w.quit("worker", first)
		w.backAtShell(first)
		second := w.terminal()
		// This process stands for the launcher in the first pane: it runs, and its
		// agent is not recorded yet.
		self, err := runtime.Observer{Process: process.Runner{}}.Observe(w.ctx, os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		drop := w.between("INSERT ON binding_reservations", fmt.Sprintf(`
		INSERT INTO launch_observations (binding_id, owner_pid, owner_start, driver, created_at_ms, expires_at_ms, preferences_fingerprint)
		VALUES (NEW.old_binding_id, %d, '%s', 'claude', NEW.created_at_ms, NEW.created_at_ms + 3600000, '%s')`,
			os.Getpid(), self.Incarnation.Start, strings.Repeat("0", 64)))
		w.losesTo(second, first, "Another command is starting worker in tmux pane ", 1, options)
		drop()
		if _, err := w.database().ExecContext(w.ctx, "DELETE FROM launch_observations WHERE owner_pid = ?", os.Getpid()); err != nil {
			t.Fatal(err)
		}
		// The one that lost left nothing behind: the member resumes in that pane.
		w.say(second, "clear; "+w.tmt+" resume worker")
		w.runsIn("worker", second, 2)
	}
}

// raceInTheOldPane: another pane takes the member over after the member's own
// pane has checked it and before it begins the launch.
func raceInTheOldPane(options string) func(*testing.T, *restartWorld) {
	return func(t *testing.T, w *restartWorld) {
		first := w.start("worker", "claude")
		w.quit("worker", first)
		w.backAtShell(first)
		second := w.terminal()
		pid := strings.TrimSpace(w.server.Run("display-message", "-p", "-t", second, "#{pane_pid}"))
		drop := w.between("UPDATE OF last_verified_at ON bindings", fmt.Sprintf(`
		DELETE FROM bindings WHERE id = NEW.id;
		INSERT INTO bindings (id, identity_id, transport, server_id, socket_path, server_pid, server_start_time,
			pane_id, pane_pid, bound_at, last_verified_at)
		VALUES ('%s', NEW.identity_id, NEW.transport, NEW.server_id, NEW.socket_path, NEW.server_pid, NEW.server_start_time,
			'%s', %s, NEW.bound_at, NEW.last_verified_at)`, talkUUID(), second, pid))
		w.losesTo(first, second, "Another command is starting worker in tmux pane ", 1, options)
		drop()
	}
}

// raceNeverStops: a plain resume found the agent ended, and the member runs
// again before that resume moves it. The new agent is not the one it checked.
func raceNeverStops(t *testing.T, w *restartWorld) {
	first := w.start("worker", "claude")
	w.quit("worker", first)
	w.backAtShell(first)
	store, err := storage.Open(w.ctx, w.root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	name := "worker"
	selection := identitySelection{explicit: &name}
	ended, failure := readResumeSnapshot(w.ctx, store, selection, false)
	if failure != nil {
		t.Fatal(failure)
	}
	w.say(first, "clear; "+w.tmt+" resume worker")
	w.runsIn("worker", first, 2)
	agent := w.agentOf(first)

	second := w.terminal()
	bindings := newBindingCLI(store, func(string) (string, bool) { return "", false })
	bindings.root = w.root
	target := bindings.tmuxMoveTarget(callerClaim{pane: ports.PaneRef{Server: ended.PriorBinding.Server.Socket, PaneID: second}})
	var stdout, stderr bytes.Buffer
	status := application{}.runResumeMove(w.ctx, w.root, invocation{path: []string{"resume"}, operands: []string{name}, options: map[string]string{}},
		bindings, store, selection, target, ended, nil, &stdout, &stderr)
	if status != 5 || !strings.Contains(stderr.String(), "worker is already running in tmux pane "+first) {
		t.Errorf("status %d: %s", status, stderr.String())
	}
	// The same one step later, after its first look.
	effect := effectNotLaunched
	if _, failure := (application{}).moveBinding(context.WithoutCancel(w.ctx), bindings, store, target, *ended, &effect, nil); failure == nil ||
		failure.Status != 5 || effect != effectNotLaunched {
		t.Errorf("moved %v, effect %v", failure, effect)
	}
	if now := w.agentOf(first); now != agent || len(w.ended()) != 1 || len(w.starts()) != 2 {
		t.Errorf("agent %s, was %s; ended %+v, starts %+v", now, agent, w.ended(), w.starts())
	}
}
