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

// An approved external driver whose capabilities declare no capture op.
// Native's capture asks nothing of the capabilities: it opens the driver
// and calls it (host/external/session.rs capture :923-945), so check
// reports what the driver did with the call. Only a host with no approved
// driver is "not installed" (:933-935). The fixture leaves the op out and
// exits 93 on a call it does not know; no tmux is involved.
func TestCheckOfADriverWithoutACaptureOpMatchesNative(t *testing.T) {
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
		identityID = "9cb70dcb-d0ec-45aa-af4c-333177c98942"
		bindingID  = "c094d147-ccf4-40df-b8b6-32a0d28a9ab0"
		serverID   = "f1f1f1f1-0000-4000-8000-000000000003"
		paneID     = "fixture_1"
	)
	socket := filepath.Join(world, "fixture.sock")
	marker := fmt.Sprintf(`{"name":"Worker","canonicalName":"worker","identityId":"%s","bindingId":"%s","serverId":"%s","panePid":%d}`,
		identityID, bindingID, serverID, pane.PID)
	driver := filepath.Join(world, "fixture-driver")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 92
request=$(cat)
case "$3" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot"],"paneId":{"prefix":"fixture_"},"target":"fx{n}"}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"driver-supplied"}}}' ;;
resolve-target) printf '%%s\n' '{"ok":{"paneId":"fixture_1"}}' ;;
snapshot) printf '%%s\n' '{"ok":{"panes":[{"id":"%s","target":"fx1","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}]}}' ;;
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
		if _, err := db.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at) VALUES(?1,'Worker','worker','1','1');
			INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
				pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state)
			VALUES(?2,?1,'fixture',?3,?4,?5,?6,?7,?8,?9,'1','1','unknown');
			INSERT INTO host_servers(server_id,host,socket_path,server_pid,server_start_time,first_seen_at_ms)
			VALUES(?4,'fixture',?5,?6,?7,1)`,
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
			return fmt.Sprintf("status=%d %s", status, strings.TrimSpace(string(out)))
		}
		if out := run("driver", "install", driver, "--yes", "--json"); !strings.HasPrefix(out, "status=0 ") {
			t.Fatalf("%s driver install: %s", tc.flavor, out)
		}
		results[tc.flavor] = "check by name: " + run("check", "Worker", "--json") + "\ncheck by target: " + run("check", "fx1", "--json") +
			"\ncheck by name, human: " + run("check", "Worker")
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	const want = `{"error":{"code":"ERROR","message":"Failed to capture pane fixture_1 on host fixture: Driver fixture: External command failed: Exit { code: Some(93), signal: None }"}}`
	got := results["go"]
	if !strings.Contains(got, "check by name: status=1 "+want+"\n") || !strings.Contains(got, "check by target: status=1 "+want+"\n") {
		t.Errorf("Go check of a driver without a capture op:\n%s", got)
	}
	if native, ok := results["native"]; ok && native != got {
		t.Errorf("check of a driver without a capture op\nGo:\n%s\nnative:\n%s", got, native)
	}
}
