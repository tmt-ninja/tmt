//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// CLI-24: channel inspect names the enrollment of a member bound on an
// external host through its approved driver (native channel_command.rs
// binding -> target.rs resolve_identity), and refuses with native
// recipient_failure while the driver is not approved. A host without target
// syntax reserves no pane-shaped text, so its pane ID is read as a name
// (native host.rs is_target). Both runtimes run
// against the same fixture driver; plain sleepers stand in for the host
// server and pane, so no tmux server is involved.
func TestChannelInspectExternalHostTargetMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	sleeper := func() runtime.Incarnation {
		t.Helper()
		// A plain stand-in process for the host server and pane, not a tmt binary.
		cmd := exec.CommandContext(ctx, "/bin/sleep", "120")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		var observed runtime.Incarnation
		waitForPrivateFake(t, ctx, func() (bool, error) {
			found, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, cmd.Process.Pid)
			observed = found.Incarnation
			return err == nil && observed.Valid(), err
		})
		return observed
	}
	server, pane := sleeper(), sleeper()
	const (
		identityID = "9cb70dcb-d0ec-45aa-af4c-333177c98941"
		bindingID  = "c094d147-ccf4-40df-b8b6-32a0d28a9aef"
		serverID   = "f1f1f1f1-0000-4000-8000-000000000002"
		paneID     = "fixture_1"
	)
	socket := filepath.Join(world, "fixture.sock")
	marker := fmt.Sprintf(`{"name":"Worker","canonicalName":"worker","identityId":"%s","bindingId":"%s","serverId":"%s","panePid":%d}`,
		identityID, bindingID, serverID, pane.PID)
	driver := filepath.Join(world, "fixture-driver")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 92
cat >/dev/null
case "$3" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","snapshot","input","prompt"],"paneId":{"prefix":"fixture_"},"launch":["fixture-open","{session}","{command}"]}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"driver-supplied"}}}' ;;
snapshot) printf '%%s\n' '{"ok":{"panes":[{"id":"%s","target":null,"cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}]}}' ;;
*) exit 93 ;;
esac
`, socket, server.PID, paneID, pane.PID, marker)
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	results := map[string]string{}
	for _, tc := range []struct{ flavor, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.executable == "" || (tc.flavor == "native" && !flavor.NativeCompatible) {
			continue
		}
		private := filepath.Join(world, tc.flavor)
		home := filepath.Join(private, "home")
		if err := os.MkdirAll(home, 0700); err != nil {
			t.Fatal(err)
		}
		root := storagetest.Seed(t, filepath.Join(private, "state"))
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
			VALUES(?1,'Worker','worker','1','1');
			INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
				pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state)
			VALUES(?2,?1,'fixture',?3,?4,?5,?6,?7,?8,?9,'1','1','unknown')`,
			identityID, bindingID, paneID, serverID, socket, server.PID, server.Start, pane.PID, pane.Start); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		run := func(args ...string) string {
			t.Helper()
			cmd := exec.CommandContext(ctx, tc.executable, args...)
			cmd.Dir = private
			cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+home, tc.rootKey+"="+root.Dir,
				"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath)
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				status = exit.ExitCode()
			}
			return fmt.Sprintf("status=%d %s", status, strings.TrimSpace(strings.ReplaceAll(string(out), filepath.Base(tc.executable)+" ", "<tmt> ")))
		}
		unapproved := run("channel", "inspect", "Worker", "--json")
		if out := run("driver", "install", driver, "--yes", "--json"); !strings.HasPrefix(out, "status=0 ") {
			t.Fatalf("%s driver install: %s", tc.flavor, out)
		}
		approved := run("channel", "inspect", "Worker", "--json")
		byPane := run("channel", "inspect", paneID, "--json")
		results[tc.flavor] = "unapproved: " + unapproved + "\napproved: " + approved + "\npane: " + byPane
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	if got := results["go"]; !strings.Contains(got, `unapproved: status=1 `) ||
		!strings.Contains(got, "Host driver 'fixture' is unavailable or not approved. No pane input occurred.") ||
		!strings.Contains(got, `approved: status=0 {"bindingId":"`+bindingID+`","enrollments":[]}`) ||
		!strings.Contains(got, `pane: status=3 {"error":{"code":"NAME_NOT_FOUND","message":"Identity '`+paneID+`' was not found."`) {
		t.Fatalf("Go channel inspect of an external member:\n%s", got)
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("channel inspect external target\nGo:\n%s\nnative:\n%s", results["go"], native)
	}
}

// PROBE (not for merge): CLI-24 target syntax.
// CLI-24: channel inspect names the enrollment of a member bound on an
// external host through its approved driver (native channel_command.rs
// binding -> target.rs resolve_identity), and refuses with native
// recipient_failure while the driver is not approved. A host without target
// syntax reserves no pane-shaped text, so its pane ID is read as a name
// (native host.rs is_target). Both runtimes run
// against the same fixture driver; plain sleepers stand in for the host
// server and pane, so no tmux server is involved.
func TestProbeChannelExternalTargetSyntax(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	sleeper := func() runtime.Incarnation {
		t.Helper()
		// A plain stand-in process for the host server and pane, not a tmt binary.
		cmd := exec.CommandContext(ctx, "/bin/sleep", "120")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		var observed runtime.Incarnation
		waitForPrivateFake(t, ctx, func() (bool, error) {
			found, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, cmd.Process.Pid)
			observed = found.Incarnation
			return err == nil && observed.Valid(), err
		})
		return observed
	}
	server, pane, unmarked := sleeper(), sleeper(), sleeper()
	const (
		identityID = "9cb70dcb-d0ec-45aa-af4c-333177c98941"
		bindingID  = "c094d147-ccf4-40df-b8b6-32a0d28a9aef"
		serverID   = "f1f1f1f1-0000-4000-8000-000000000002"
		paneID     = "fixture_1"
	)
	socket := filepath.Join(world, "fixture.sock")
	marker := fmt.Sprintf(`{"name":"Worker","canonicalName":"worker","identityId":"%s","bindingId":"%s","serverId":"%s","panePid":%d}`,
		identityID, bindingID, serverID, pane.PID)
	driver := filepath.Join(world, "fixture-driver")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 92
request=$(cat)
printf '%%s %%s\n' "$3" "$request" >> "$FIXTURE_TRACE"
case "$3" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot","input","prompt"],"paneId":{"prefix":"fixture_"},"target":"fx{n}","launch":["fixture-open","{session}","{command}"]}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"%s"}}}' ;;
resolve-target)
  case "$request" in
  *'"fx1"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_1"}}' ;;
  *'"fx2"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_2"}}' ;;
  *) printf '%%s\n' '{"error":{"code":"not_found","message":"no such pane"}}' ;;
  esac ;;
snapshot)
  first='{"id":"%s","target":"fx1","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}'
  second='{"id":"fixture_2","target":"fx2","cwd":null,"command":"sh","panePid":%d,"suggestedName":null,"marker":null}'
  case "$request" in
  *'"panes":["fixture_1"]'*) printf '{"ok":{"panes":[%%s]}}\n' "$first" ;;
  *'"panes":["fixture_2"]'*) printf '{"ok":{"panes":[%%s]}}\n' "$second" ;;
  *'"panes":['*) printf '%%s\n' '{"ok":{"panes":[]}}' ;;
  *) printf '{"ok":{"panes":[%%s,%%s]}}\n' "$first" "$second" ;;
  esac ;;
*) exit 93 ;;
esac
`, socket, server.PID, server.Start, paneID, pane.PID, marker, unmarked.PID)
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	results := map[string]string{}
	for _, tc := range []struct{ flavor, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.executable == "" || (tc.flavor == "native" && !flavor.NativeCompatible) {
			continue
		}
		private := filepath.Join(world, tc.flavor)
		home := filepath.Join(private, "home")
		if err := os.MkdirAll(home, 0700); err != nil {
			t.Fatal(err)
		}
		root := storagetest.Seed(t, filepath.Join(private, "state"))
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
			VALUES(?1,'Worker','worker','1','1');
			INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
				pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state)
			VALUES(?2,?1,'fixture',?3,?4,?5,?6,?7,?8,?9,'1','1','unknown')`,
			identityID, bindingID, paneID, serverID, socket, server.PID, server.Start, pane.PID, pane.Start); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		run := func(args ...string) string {
			t.Helper()
			cmd := exec.CommandContext(ctx, tc.executable, args...)
			cmd.Dir = private
			cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+home, tc.rootKey+"="+root.Dir,
				"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath, "FIXTURE_TRACE="+filepath.Join(private, "trace"))
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				status = exit.ExitCode()
			}
			return fmt.Sprintf("status=%d %s", status, strings.TrimSpace(strings.ReplaceAll(string(out), filepath.Base(tc.executable)+" ", "<tmt> ")))
		}
		if out := run("driver", "install", driver, "--yes", "--json"); !strings.HasPrefix(out, "status=0 ") {
			t.Fatalf("%s driver install: %s", tc.flavor, out)
		}
		var lines []string
		for _, target := range []string{"fx1", "fx2", "fx9", "Worker"} {
			lines = append(lines, target+": "+run("channel", "inspect", target, "--json"))
		}
		calls, _ := os.ReadFile(filepath.Join(private, "trace"))
		lines = append(lines, "driver calls: "+strings.ReplaceAll(strings.TrimSpace(string(calls)), "\n", " | "))
		results[tc.flavor] = strings.Join(lines, "\n")
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	// PROBE: fail on purpose so a non-verbose CI run prints both arms.
	t.Fatalf("PROBE results\n== go ==\n%s\n== native ==\n%s", results["go"], results["native"])
}
