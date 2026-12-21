//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Preserve native hook order and check the frozen Rust grant separately.
func TestFreshManagedCodexArgvMatchesNative(t *testing.T) {
	// Register world cleanup before the server so kill-server always runs first.
	world := t.TempDir()
	server := tmuxtest.Start(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	pane := strings.TrimSpace(server.Run("display-message", "-p", "-t", "t:", "#{pane_id}"))
	// Keep the pane addressable after tmt exits so the next subtest can respawn
	// it and freshCodexArgv can wait until tmux reaps the pane process.
	server.Run("set-option", "-w", "-t", pane, "remain-on-exit", "on")
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt")

	// A caller's own -c hooks table whose events and keys are out of sorted
	// order: native keeps both in source order (toml_edit, serde_json
	// preserve_order) and appends Core's observers after them.
	const caller = `hooks={Stop=[{hooks=[{type="command",timeout=7,command="/caller/stop"}]}],` +
		`PreToolUse=[{matcher="Bash",hooks=[{type="command",command="/caller/pre"}]}]}`
	for _, row := range []struct {
		name  string
		extra []string
	}{{"no caller hooks", nil}, {"caller hooks out of sorted order", []string{"-c", caller}}} {
		t.Run(row.name, func(t *testing.T) {
			results := map[string]string{}
			for _, tc := range []struct{ flavor, executable, rootKey string }{
				{"go", goBinary, flavor.EnvHome},
			} {
				results[tc.flavor] = freshCodexArgv(t, server, pane, filepath.Join(world, strings.ReplaceAll(row.name, " ", "-"), tc.flavor),
					tc.executable, tc.rootKey, row.extra)
			}

			// Expected bytes, checked on the Go arm even when no native oracle is present.
			want := func(launcher string) string {
				observer := func(args string) string {
					return `{"hooks"=[{"type"="command","command"="'` + launcher + `' ` + args + `","timeout"=3}]}`
				}
				lifecycle := `"SessionStart"=[` + observer("__hook codex") + `],"SessionEnd"=[` + observer("__hook codex") +
					`],"UserPromptSubmit"=[` + observer("__hook codex") + `]`
				stop := observer("__hook codex --activity-only") + `,` + observer("__digest-hook codex --discover-launch")
				hooks := `hooks={` + lifecycle + `,"Stop"=[` + stop + `],"Interrupt"=[` + observer("__hook codex") + `]}`
				if row.extra != nil {
					hooks = `hooks={"Stop"=[{"hooks"=[{"type"="command","timeout"=7,"command"="/caller/stop"}]},` + stop +
						`],"PreToolUse"=[{"matcher"="Bash","hooks"=[{"type"="command","command"="/caller/pre"}]}],` +
						lifecycle + `,"Interrupt"=[` + observer("__hook codex") + `]}`
				}
				args := append([]string{"--no-daemon"}, row.extra...)
				args = append(args, "/h/recipient.mjs", "/b/tmt", "/r/log", "-", "codex", "-", "-c", hooks)
				return strings.Join(args, "\n") + "\n"
			}
			// Which launcher path the hooks name is settled by the native comparison.
			if got := results["go"]; got != want("<private>/bin/tmt") && got != want("<target>") {
				t.Fatalf("Go fresh managed Codex argv:\n%s\nwant Go bytes:\n%s", got, want("<target>"))
			}
		})
	}
}

// freshCodexArgv launches a fresh managed Codex through one arm and returns the
// argv its private fake provider recorded, with that arm's paths named.
func freshCodexArgv(t *testing.T, server *tmuxtest.Server, pane, private, executable, rootKey string, extra []string) string {
	t.Helper()
	home, bin, root := filepath.Join(private, "home"), filepath.Join(private, "bin"), filepath.Join(private, "state")
	for _, dir := range []string{home, bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Both arms launch through the same symlink. The hooks name the launcher as
	// each runtime resolves its own executable (native current_exe, Go
	// os.Executable), so the resolved target is named <target> and the pair
	// compares which of the two paths each writes.
	target, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	tmt := filepath.Join(bin, "tmt")
	if err := os.Symlink(executable, tmt); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(private, "argv")
	fake := filepath.Join(private, "codex")
	// Record argv atomically and exit so tmt finishes its foreground lifecycle
	// and releases private state without leaving a sleeper behind.
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+shellWord(record)+".partial\nmv "+
		shellWord(record)+".partial "+shellWord(record)+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// No provider setup: the invocation override then carries every observer,
	// so the pair also pins native's event order.
	env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), rootKey + "=" + root}
	args := append(append([]string{fake}, extra...), "/h/recipient.mjs", "/b/tmt", "/r/log", "-", "codex", "-")
	launch := "exec env " + strings.Join(shellWords(env), " ") + " " + shellWord(tmt) + " run codex-recipient " +
		strings.Join(shellWords(args), " ") + " >" + shellWord(filepath.Join(private, "launch.log")) + " 2>&1"
	server.Run("respawn-pane", "-k", "-t", pane, launch)
	deadline := time.Now().Add(20 * time.Second)
	defer func() {
		waitFreshCodexPaneExit(t, server, pane, filepath.Join(private, "launch.log"), deadline, t.Failed())
	}()
	// Bounded readiness: the fake renames its record into place once written.
	for ; ; time.Sleep(50 * time.Millisecond) {
		argv, err := os.ReadFile(record)
		if err == nil {
			return strings.ReplaceAll(strings.ReplaceAll(string(argv), target, "<target>"), private, "<private>")
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if paneDead(server, pane) {
			// Recheck record in case the fake wrote it right before exiting.
			if argv, err := os.ReadFile(record); err == nil {
				return strings.ReplaceAll(strings.ReplaceAll(string(argv), target, "<target>"), private, "<private>")
			}
			log, _ := os.ReadFile(filepath.Join(private, "launch.log"))
			t.Fatalf("launch exited before reaching the provider: %s", log)
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(private, "launch.log"))
			t.Fatalf("launch never reached the provider: %s", log)
		}
	}
}

func paneState(server *tmuxtest.Server, pane string) (dead bool, pid int) {
	fields := strings.Fields(server.Run("display-message", "-p", "-t", pane, "#{pane_dead} #{pane_pid}"))
	if len(fields) == 0 {
		return false, 0
	}
	dead = fields[0] == "1"
	if len(fields) >= 2 {
		pid, _ = strconv.Atoi(fields[1])
	}
	return dead, pid
}

func paneDead(server *tmuxtest.Server, pane string) bool {
	dead, _ := paneState(server, pane)
	return dead
}

// waitFreshCodexPaneExit waits until tmux reaps the launched tmt process so
// nothing can still write into the subtest's private state directory during
// respawn or TempDir cleanup.
func waitFreshCodexPaneExit(t *testing.T, server *tmuxtest.Server, pane, launchLog string, deadline time.Time, stopNow bool) {
	t.Helper()
	dead, pid := paneState(server, pane)
	if dead {
		return
	}
	if !stopNow {
		for time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
			if paneDead(server, pane) {
				return
			}
		}
		log, _ := os.ReadFile(launchLog)
		t.Errorf("fresh codex launch process did not exit before cleanup (pid=%d): %s", pid, log)
		return
	}
	if pid <= 0 {
		return
	}
	observer := runtime.Observer{Process: process.Runner{}}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	before, err := observer.Observe(stopCtx, pid)
	if err != nil || !before.Incarnation.Valid() || before.State == runtime.Gone {
		return
	}
	server.Run("respawn-pane", "-k", "-t", pane, "true")
	for stopCtx.Err() == nil {
		time.Sleep(50 * time.Millisecond)
		observed, err := observer.Observe(stopCtx, pid)
		if err == nil && observed.Match(before.Incarnation) == runtime.Gone {
			return
		}
	}
	log, _ := os.ReadFile(launchLog)
	t.Errorf("fresh codex launch process did not exit after failure cleanup (pid=%d): %s", pid, log)
}

func shellWord(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }

func shellWords(values []string) []string {
	words := make([]string, len(values))
	for i, value := range values {
		words[i] = shellWord(value)
	}
	return words
}
