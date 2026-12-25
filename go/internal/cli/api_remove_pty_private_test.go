package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestAPIRemoveKeptBuiltinMemberMatchesNative pins native api/identities.rs
// remove (verified_stop remove_by_id) for a built-in member: identity.remove
// observes the member through its supervisor, removes an ended member and
// closes its kept terminal (close_kept_terminal), and refuses a running one
// with its identity, binding and terminal intact. It reuses
// removeBuiltinOutcomeVia with the API as the removal.
func TestAPIRemoveKeptBuiltinMemberMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-ar-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	modes := []string{"claude-ended", "claude-running", "claude-marker-cleared-ended"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			results[rt.name][mode] = removeBuiltinOutcomeVia(t, ctx, rt.executable, rt.rootKey, bin, mode, removeByAPI(t))
			t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
		}
	}
	removed := `api=0 {"outcome":"removed","identityId":"<id>","name":"Member"} identities=0 bindings=0 socket=gone`
	want := map[string]string{
		"claude-ended":                removed,
		"claude-running":              "identities=1 bindings=1 socket=kept",
		"claude-marker-cleared-ended": `api=0 {"outcome":"removed","identityId":"<id>","name":"Member","pane":"kept","paneReason":"Its terminal stays open: TMT cannot prove that it is still Member's."} identities=0 bindings=0 socket=kept`,
	}
	for _, mode := range modes {
		if !strings.Contains(results["go"][mode], want[mode]) {
			t.Fatalf("Go identity.remove %s = %s; missing %q", mode, results["go"][mode], want[mode])
		}
	}
	if !strings.Contains(results["go"]["claude-running"], `"code":"AGENT_RUNNING"`) {
		t.Fatalf("Go identity.remove of a running member = %s", results["go"]["claude-running"])
	}
}

// removeByAPI removes the member by its exact UUID through one api frame.
func removeByAPI(t *testing.T) builtinRemoval {
	return func(ctx context.Context, root home.Root, runInput func(context.Context, []byte, ...string) (int, string)) (string, int, string) {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		var id string
		err = db.QueryRowContext(ctx, `SELECT id FROM identities WHERE name='Member' AND retired_at_ms IS NULL`).Scan(&id)
		_ = db.Close()
		if err != nil {
			t.Fatalf("member id: %v", err)
		}
		frame, _ := json.Marshal(map[string]any{"version": 1, "operation": "identity.remove",
			"input": map[string]any{"identityId": id, "expectedName": "Member"}})
		status, out := runInput(ctx, append(frame, '\n'), "api")
		return "api", status, strings.ReplaceAll(out, id, "<id>")
	}
}

// The board's Close and delete: identity.stop closes the ended member's
// terminal, so its supervisor is gone when identity.remove follows. That is a
// lost endpoint, and the remove applies without waiting for a reconcile. A shell
// that a person opened there after the agent ended goes with the terminal, but
// a program that runs in it needs that person's yes.
func TestAPIRemoveRightAfterStopClosedTheBuiltinTerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-as-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	for _, shell := range []string{"", idleSlowShell, busyShell} {
		t.Run(map[string]string{"": "no shell opened there", idleSlowShell: "a shell", busyShell: "a shell that runs a program"}[shell], func(t *testing.T) {
			var stopped string
			remove := removeByAPI(t)
			result := removeBuiltinOutcomeVia(t, ctx, launcher, flavor.EnvHome, bin, "claude-session-ended",
				func(ctx context.Context, root home.Root, runInput func(context.Context, []byte, ...string) (int, string)) (string, int, string) {
					db, err := sql.Open("sqlite", piSnapshotDSN(root))
					if err != nil {
						t.Fatal(err)
					}
					var id string
					err = db.QueryRowContext(ctx, `SELECT id FROM identities WHERE name='Member' AND retired_at_ms IS NULL`).Scan(&id)
					_ = db.Close()
					if err != nil {
						t.Fatalf("member id: %v", err)
					}
					if shell != "" {
						openShell(t, ctx, root, shell)
					}
					frame, _ := json.Marshal(map[string]any{"version": 1, "operation": "identity.stop",
						"input": map[string]any{"identityId": id, "expectedName": "Member", "close": true, "remove": shell == busyShell}})
					status, out := runInput(ctx, append(frame, '\n'), "api")
					if stopped = out; shell == busyShell {
						if status == 0 {
							return "api", status, out
						}
						everyDeleteAsksAbout(t, ctx, root, runInput, frame, "sleep")
						behindASilentTerminal(t, ctx, root, runInput, frame, "sleep")
					}
					return remove(ctx, root, runInput)
				})
			if shell == busyShell {
				// The result is that of an identity.remove without a stop.
				for _, refusal := range []string{stopped, result} {
					if !strings.Contains(refusal, `"programs":["sleep"],"seen":["`) {
						t.Fatalf("a delete over a running program = %s", refusal)
					}
				}
				if !strings.Contains(result, "identities=1 bindings=1 socket=kept") {
					t.Fatalf("a refused delete left %s", result)
				}
				return
			}
			if !strings.Contains(stopped, `"outcome":"already-ended"`) || !strings.Contains(stopped, `"pane":"closed"`) {
				t.Fatalf("identity.stop = %s", stopped)
			}
			want := `api=0 {"outcome":"removed","identityId":"<id>","name":"Member"} identities=0 bindings=0 socket=gone`
			if !strings.Contains(result, want) {
				t.Fatalf("identity.remove after stop = %s; missing %q", result, want)
			}
		})
	}
}

const (
	// idleSlowShell runs nothing and ignores the hangup, so the closed terminal
	// needs its whole grace to end.
	idleSlowShell = `trap '' HUP; : > "$1"; exec /bin/sleep 300`
	busyShell     = `/bin/sleep 300 & : > "$1"; wait`
)

// openShell opens a person's shell in the ended member's terminal.
func openShell(t *testing.T, ctx context.Context, root home.Root, script string) {
	t.Helper()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	entry := readPrivatePTYEntry(t, ctx, store)
	ready := filepath.Join(root.Dir, "slow-shell")
	if _, err := pty.RelaunchTerminal(ctx, root, *entry.identity, *entry.binding, ptyprotocol.RelaunchShell,
		[]string{"/bin/sh", "-c", script, "sh", ready}); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(ready); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("the shell did not start")
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// everyDeleteAsksAbout sends the stop and remove of a member that TMT cannot
// stop, for no launcher or conversation proves its agent: what is left is the
// remove, and that names the program too.
func everyDeleteAsksAbout(t *testing.T, ctx context.Context, root home.Root,
	runInput func(context.Context, []byte, ...string) (int, string), frame []byte, program string,
) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+root.Database+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `UPDATE bindings SET observed_provider_session_id=NULL, launch_owner_pid=NULL, launch_owner_start_identity=NULL`); err != nil {
		t.Fatal(err)
	}
	_, out := runInput(ctx, append(frame, '\n'), "api")
	t.Logf("a delete whose stop is refused: %s", out)
	if !strings.Contains(out, `"signalled":false`) || !strings.Contains(out, `"programs":["`+program+`"]`) {
		t.Fatalf("a delete whose stop was refused = %s", out)
	}
}

// behindASilentTerminal deletes while the supervisor does not answer. The
// program is still named, and the member stays until a person decides.
func behindASilentTerminal(t *testing.T, ctx context.Context, root home.Root,
	runInput func(context.Context, []byte, ...string) (int, string), frame []byte, program string,
) {
	t.Helper()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	entry := readPrivatePTYEntry(t, ctx, store)
	supervisor := int(entry.binding.Server.PID)
	suspendForTest(t, ctx, root, supervisor)
	defer signalForTest(t, context.WithoutCancel(ctx), root, "-CONT", supervisor)
	programs, seen, err := keptShellPrograms(ctx, root, *entry.identity, *entry.binding)
	if err != nil || len(programs) != 1 || programs[0] != program || len(seen) == 0 {
		t.Fatalf("behind a silent terminal: %v, %v, %v", programs, seen, err)
	}
	words := program + " runs in Member's shell, and its terminal does not answer. Nothing was removed."
	if _, out := runInput(ctx, append(frame, '\n'), "api"); !strings.Contains(out, `"code":"AGENT_RUNNING"`) || !strings.Contains(out, words) ||
		!strings.Contains(out, `"programs":["`+program+`"]`) || !strings.Contains(out, `"agent":{`) {
		t.Fatalf("a delete behind a silent terminal = %s", out)
	}
	if status, out := runInput(ctx, nil, "rm", "Member", "--force"); status != 5 || !strings.Contains(out, strings.TrimSuffix(words, ".")) {
		t.Fatalf("rm behind a silent terminal = %d, %s", status, out)
	}
}

// The board's delete of an agent that does not leave at once (#9085). The quit
// keys make fake Claude report another turn, so its record changes while the
// stop waits; a plain program has no conversation to quit; a suspended agent
// reads no key. Each stop ends the program and the remove right after applies.
func TestAPIDeleteEndsWhatTheMemberRuns(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-ad-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	for _, tc := range []struct {
		name, mode string
		during     func(ctx context.Context, db *sql.DB) error
	}{
		{"the record changes during the stop", "claude-session-stubborn", func(ctx context.Context, db *sql.DB) error {
			// What the agent's own hooks write while the stop waits.
			result, err := db.ExecContext(ctx, `UPDATE identity_session_preferences
				SET driver_state=json_set(driver_state, '$.activity.lastActivityMs', json_extract(driver_state, '$.activity.lastActivityMs')+1)
				WHERE json_extract(driver_state, '$.activity.lastActivityMs') IS NOT NULL`)
			if err != nil {
				return err
			}
			if rows, err := result.RowsAffected(); err != nil || rows != 1 {
				return fmt.Errorf("activity rows changed = %d, %v", rows, err)
			}
			return nil
		}},
		{"a plain program", "plain-running", nil},
		{"no conversation yet", "claude-running", nil},
		{"suspended", "claude-session-suspended", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stopped string
			remove := removeByAPI(t)
			result := removeBuiltinOutcomeVia(t, ctx, launcher, flavor.EnvHome, bin, tc.mode,
				func(ctx context.Context, root home.Root, runInput func(context.Context, []byte, ...string) (int, string)) (string, int, string) {
					db, err := sql.Open("sqlite", "file:"+root.Database+"?_pragma=busy_timeout(5000)")
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					var id string
					var pid int
					if err := db.QueryRowContext(ctx, `SELECT i.id, b.runtime_pid FROM identities i JOIN bindings b ON b.identity_id=i.id
						WHERE i.name='Member' AND i.retired_at_ms IS NULL`).Scan(&id, &pid); err != nil {
						t.Fatal(err)
					}
					if tc.mode == "claude-session-suspended" {
						suspendForTest(t, ctx, root, pid)
					}
					changed := make(chan error, 1)
					go func() {
						if tc.during == nil {
							changed <- nil
							return
						}
						time.Sleep(2 * time.Second) // inside the 10 s that the quit may take
						changed <- tc.during(ctx, db)
					}()
					frame, _ := json.Marshal(map[string]any{"version": 1, "operation": "identity.stop",
						"input": map[string]any{"identityId": id, "expectedName": "Member", "close": true}})
					_, stopped = runInput(ctx, append(frame, '\n'), "api")
					if err := <-changed; err != nil {
						t.Fatal(err)
					}
					return remove(ctx, root, runInput)
				})
			if !strings.Contains(stopped, `"outcome":"stopped"`) || !strings.Contains(stopped, `"pane":"closed"`) {
				t.Errorf("identity.stop = %s", stopped)
			}
			want := `api=0 {"outcome":"removed","identityId":"<id>","name":"Member"} identities=0 bindings=0 socket=gone`
			if !strings.Contains(result, want) {
				t.Errorf("identity.remove after stop = %s; missing %q", result, want)
			}
		})
	}
}

// suspendForTest stops one process of the test's own world and waits until the
// kernel shows it.
func suspendForTest(t *testing.T, ctx context.Context, root home.Root, pid int) {
	t.Helper()
	signalForTest(t, ctx, root, "-STOP", pid)
	for {
		seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, pid)
		if err == nil && seen.State == runtime.Suspended {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("suspended agent = %+v, %v", seen, err)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// signalForTest signals one process of the test's own world.
func signalForTest(t *testing.T, ctx context.Context, root home.Root, signal string, pid int) {
	t.Helper()
	out, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: "/bin/kill", Args: []string{signal, strconv.Itoa(pid)},
		Env: append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(filepath.Dir(root.Dir), "home"),
			flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath), Timeout: 5 * time.Second, MaxOut: 1 << 10})
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("%s %d: exit %d, %q (%v)", signal, pid, out.ExitCode, out.Stderr, err)
	}
}
