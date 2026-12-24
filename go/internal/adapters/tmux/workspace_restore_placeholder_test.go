package tmux

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scriptedPlaceholder is a restore host with a fenced server and one
// placeholder pane this restore created, both this test's own process, on a
// scripted tmux.
func scriptedPlaceholder(t *testing.T) (*WorkspaceRestoreHost, *scriptedRestoreTmux, RestoredTarget) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "socket")
	if err := os.WriteFile(socket, nil, 0600); err != nil {
		t.Fatal(err)
	}
	self := fmt.Sprint(os.Getpid())
	tmux := &scriptedRestoreTmux{answers: []string{
		strings.Join([]string{socket, self, "22"}, "\t") + "\n",
		strings.Join([]string{socket, self, "22", "$2", "@3", "%4", self, "0"}, "\t") + "\n",
	}}
	host, err := Client{Path: scriptedTmuxPath, Process: tmux}.BeginWorkspaceRestore(t.Context(), socket)
	if err != nil {
		t.Fatal(err)
	}
	target, err := host.CreateSession(t.Context(), "work", "tmt-restore-bootstrap", "/tmp", 80, 24, true, "unfinished 7/$1", "7/%1")
	if err != nil {
		t.Fatal(err)
	}
	tmux.calls, tmux.seen = 0, nil
	return host, tmux, target
}

// Native tmux/workspace_restore/tests.rs:892
// the_placeholder_shell_is_proven_without_its_name: /bin/sh is bash on one
// system and dash on another, so neither the checks nor the read-back ask
// for the shell's name.
func TestWorkspaceRestorePlaceholderIsProvenWithoutItsShellName(t *testing.T) {
	host, tmux, target := scriptedPlaceholder(t)
	var tests []string
	for _, check := range bootstrapChecks(target) {
		tests = append(tests, check.test)
	}
	checks := strings.Join(tests, " ")
	if strings.Contains(checks, "pane_current_command") {
		t.Fatalf("a check asks for the shell's name: %s", checks)
	}
	for _, proof := range []string{"pane_pid", "pane_start_command", "session_id", "window_id", "window_panes"} {
		if !strings.Contains(checks, proof) {
			t.Fatalf("no check on %s: %s", proof, checks)
		}
	}
	tmux.answers = []string{strings.Join([]string{"%4", fmt.Sprint(os.Getpid()), "/dev/tty", "/bin/sh user-script"}, workspaceSessionSeparator) + "\n"}
	reason, err := host.RemoveBootstrap(t.Context(), target)
	if err != nil || reason == "" {
		t.Fatalf("a placeholder with another start command = %q, %v; want it kept with a reason", reason, err)
	}
	if len(tmux.seen) != 1 || strings.Contains(strings.Join(tmux.seen[0], " "), "pane_current_command") {
		t.Fatalf("the read-back = %q, want one command that asks for no shell name", tmux.seen)
	}
}

// Native tests.rs:935 a_refused_placeholder_removal_names_what_no_longer_holds:
// after the guarded kill is refused, the eleven conditions are asked one by
// one and the ones that no longer hold are named.
func TestWorkspaceRestoreRefusedPlaceholderRemovalNamesWhatNoLongerHolds(t *testing.T) {
	refused := restoreRefused + "\n"
	t.Run("a client attached to its session", func(t *testing.T) {
		host, tmux, target := scriptedPlaceholder(t)
		checks := bootstrapChecks(target)
		tmux.answers = []string{refused}
		for _, check := range checks {
			answer := "1\n"
			if strings.Contains(check.label, "attached") {
				answer = "0\n"
			}
			tmux.answers = append(tmux.answers, answer)
		}
		reason, err := host.killBootstrap(t.Context(), target)
		if err != nil || reason != "a client is attached to its session" {
			t.Fatalf("reason = %q, %v", reason, err)
		}
		if tmux.calls != 1+len(checks) || len(checks) != 11 {
			t.Fatalf("tmux was asked %d times for %d checks, want one guarded kill and one question each of eleven", tmux.calls, len(checks))
		}
		if _, kept := host.owned[target.Pane]; !kept {
			t.Fatal("a kept placeholder is no longer this restore's")
		}
	})
	t.Run("every condition holds again by the time it is asked", func(t *testing.T) {
		host, tmux, target := scriptedPlaceholder(t)
		tmux.answers = []string{refused}
		for range bootstrapChecks(target) {
			tmux.answers = append(tmux.answers, "1\n")
		}
		if reason, err := host.killBootstrap(t.Context(), target); err != nil || reason != "tmux changed it while it was checked" {
			t.Fatalf("reason = %q, %v", reason, err)
		}
	})
	t.Run("a pane that is gone by then needs no removal", func(t *testing.T) {
		host, tmux, target := scriptedPlaceholder(t)
		// The scripted tmux fails the first question: the pane is gone.
		tmux.answers = []string{refused}
		reason, err := host.killBootstrap(t.Context(), target)
		if err != nil || reason != "" || tmux.calls != 2 {
			t.Fatalf("reason = %q, %v after %d commands; want removed after the kill and one question", reason, err, tmux.calls)
		}
		if _, kept := host.owned[target.Pane]; kept {
			t.Fatal("a pane that is gone is still this restore's")
		}
	})
}

// Native tests.rs:987 an_accepted_placeholder_removal_kills_it_under_every_condition.
func TestWorkspaceRestoreAcceptedPlaceholderRemovalKillsItUnderEveryCondition(t *testing.T) {
	host, tmux, target := scriptedPlaceholder(t)
	tmux.answers = []string{""}
	reason, err := host.killBootstrap(t.Context(), target)
	if err != nil || reason != "" || tmux.calls != 1 {
		t.Fatalf("reason = %q, %v after %d commands; want removed by the one guarded kill", reason, err, tmux.calls)
	}
	guard := strings.Join(tmux.seen[0], " ")
	for _, check := range bootstrapChecks(target) {
		// Conditions are folded into one format, so each test's own text
		// is inside it.
		if !strings.Contains(guard, strings.TrimSuffix(strings.TrimPrefix(check.test, "#{"), "}")) {
			t.Fatalf("the guarded kill carries no %q: %s", check.label, guard)
		}
	}
	if !strings.Contains(guard, restoreCommand([]string{"kill-pane", "-t", "%4"})) {
		t.Fatalf("the guarded command is not the kill of the placeholder: %s", guard)
	}
	if _, kept := host.owned[target.Pane]; kept {
		t.Fatal("a removed placeholder is still this restore's")
	}
}
