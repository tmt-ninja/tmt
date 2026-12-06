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
// recipient_failure while the driver is not approved. Text in the host's
// declared target syntax resolves through the driver (native target.rs
// resolve, pane branch): the bound pane names its binding on the recorded
// server, an unmarked pane has none, and an unknown target is no pane. The
// pane ID alone is still a name (native host.rs is_target). A driver's error
// answer reads as native endpoint_failure, with the restore-access suggestion
// only for a named recipient. Reconciliation repairs only the observed rows:
// a lost temporary member is retired, a mismatched marker detaches. Both runtimes run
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
	server, pane, unmarked := sleeper(), sleeper(), sleeper()
	const (
		identityID = "9cb70dcb-d0ec-45aa-af4c-333177c98941"
		bindingID  = "c094d147-ccf4-40df-b8b6-32a0d28a9aef"
		serverID   = "f1f1f1f1-0000-4000-8000-000000000002"
		paneID     = "fixture_1"
		brokenID   = "5d0c41a6-9a43-4b8c-9df8-6a7c0e1b2c33"
		brokenBind = "7e1f52b7-0b54-4c9d-8e09-7b8d1f2c3d44"
		tempID     = "8f2a63c8-1c65-4d0e-9f1a-8c9e2a3b4e55"
		tempBind   = "9a3b74d9-2d76-4e1f-8a2b-9daf3b4c5f66"
		movedID    = "ab4c85ea-3e87-4f20-9b3c-aeb04c5d6a77"
		movedBind  = "bc5d96fb-4f98-4031-8c4d-bfc15d6e7b88"
	)
	socket := filepath.Join(world, "fixture.sock")
	marker := fmt.Sprintf(`{"name":"Worker","canonicalName":"worker","identityId":"%s","bindingId":"%s","serverId":"%s","panePid":%d}`,
		identityID, bindingID, serverID, pane.PID)
	driver := filepath.Join(world, "fixture-driver")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 92
request=$(cat)
case "$3" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot","input","prompt"],"paneId":{"prefix":"fixture_"},"target":"fx{n}","launch":["fixture-open","{session}","{command}"]}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"driver-supplied"}}}' ;;
resolve-target)
  case "$request" in
  *'"fx1"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_1"}}' ;;
  *'"fx2"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_2"}}' ;;
  *'"fx3"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_3"}}' ;;
  *'"fx4"'*) printf '%%s\n' '{"error":{"code":"failed","message":"fixture resolve failed"}}' ;;
  *'"fx5"'*) exit 3 ;;
  *'"fx6"'*) printf '%%s\n' '{"ok":{"paneId":"other_6"}}' ;;
  *'"fx7"'*) kill -TERM $$ ;;
  *) printf '%%s\n' '{"error":{"code":"not_found","message":"no such pane"}}' ;;
  esac ;;
snapshot)
  first='{"id":"%s","target":"fx1","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}'
  second='{"id":"fixture_2","target":"fx2","cwd":null,"command":"sh","panePid":%d,"suggestedName":null,"marker":null}'
  case "$request" in
  *'"panes":["fixture_1"]'*) printf '{"ok":{"panes":[%%s]}}\n' "$first" ;;
  *'"panes":["fixture_2"]'*) printf '{"ok":{"panes":[%%s]}}\n' "$second" ;;
  *'"panes":["fixture_3"]'*) printf '%%s\n' '{"error":{"code":"failed","message":"fixture snapshot failed"}}' ;;
  *'"panes":["fixture_5"]'*) printf '{"ok":{"panes":[{"id":"fixture_5","target":"fx5","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%%s}]}}\n' '%s' ;;
  *'"panes":['*) printf '%%s\n' '{"ok":{"panes":[]}}' ;;
  *) printf '{"ok":{"panes":[%%s,%%s]}}\n' "$first" "$second" ;;
  esac ;;
*) exit 93 ;;
esac
`, socket, server.PID, paneID, pane.PID, marker, unmarked.PID, unmarked.PID, marker)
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
			VALUES(?1,'Worker','worker','1','1'),(?10,'Broken','broken','1','1'),(?14,'Moved','moved','1','1');
			INSERT INTO identities(id,name,canonical_name,created_at,updated_at,lifetime) VALUES(?12,'Temp','temp','1','1','temporary');
			INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
				pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state)
			VALUES(?2,?1,'fixture',?3,?4,?5,?6,?7,?8,?9,'1','1','unknown'),
				(?11,?10,'fixture','fixture_3',?4,?5,?6,?7,?8,?9,'1','1','unknown'),
				(?13,?12,'fixture','fixture_4',?4,?5,?6,?7,?16,?17,'1','1','unknown'),
				(?15,?14,'fixture','fixture_5',?4,?5,?6,?7,?16,?17,'1','1','unknown');
			INSERT INTO host_servers(server_id,host,socket_path,server_pid,server_start_time,first_seen_at_ms)
			VALUES(?4,'fixture',?5,?6,?7,1)`,
			identityID, bindingID, paneID, serverID, socket, server.PID, server.Start, pane.PID, pane.Start, brokenID, brokenBind,
			tempID, tempBind, movedID, movedBind, unmarked.PID, unmarked.Start); err != nil {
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
		lines := []string{"unapproved: " + unapproved, "approved: " + approved, "pane: " + run("channel", "inspect", paneID, "--json")}
		lines = append(lines, "broken: "+run("channel", "inspect", "Broken", "--json"))
		// A lost temporary member is retired and a mismatched marker detaches
		// its binding (native reconcile_observed); read the rows afterwards.
		lines = append(lines, "temp: "+run("channel", "inspect", "Temp", "--json"), "moved: "+run("channel", "inspect", "Moved", "--json"))
		db, err = sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		var tempRetired, tempBindings, movedRetired, movedBindings, workerBindings int
		if err := db.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM identities WHERE id=?1 AND retired_at_ms IS NOT NULL),
			(SELECT count(*) FROM bindings WHERE identity_id=?1),
			(SELECT count(*) FROM identities WHERE id=?2 AND retired_at_ms IS NOT NULL),
			(SELECT count(*) FROM bindings WHERE identity_id=?2),
			(SELECT count(*) FROM bindings WHERE identity_id=?3)`, tempID, movedID, identityID).Scan(
			&tempRetired, &tempBindings, &movedRetired, &movedBindings, &workerBindings); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		lines = append(lines, fmt.Sprintf("rows: temp retired=%d bindings=%d; moved retired=%d bindings=%d; worker bindings=%d",
			tempRetired, tempBindings, movedRetired, movedBindings, workerBindings))
		for _, target := range []string{"fx1", "fx2", "fx9", "fx3", "fx4", "fx5", "fx6", "fx7"} {
			lines = append(lines, target+": "+run("channel", "inspect", target, "--json"))
		}
		// The approved executable drifts (a private fixture rewrite): its
		// recorded syntax still names targets, but the driver is not run.
		drifted, err := os.ReadFile(driver)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(driver, append(drifted, []byte("# drifted\n")...), 0700); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, "drift name: "+run("channel", "inspect", "Worker", "--json"), "drift fx1: "+run("channel", "inspect", "fx1", "--json"))
		if err := os.WriteFile(driver, drifted, 0700); err != nil {
			t.Fatal(err)
		}
		results[tc.flavor] = strings.Join(lines, "\n")
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	if got := results["go"]; !strings.Contains(got, `unapproved: status=1 `) ||
		!strings.Contains(got, "Host driver 'fixture' is unavailable or not approved. No pane input occurred.") ||
		!strings.Contains(got, `approved: status=0 {"bindingId":"`+bindingID+`","enrollments":[]}`) ||
		!strings.Contains(got, `pane: status=3 {"error":{"code":"NAME_NOT_FOUND","message":"Identity '`+paneID+`' was not found."`) ||
		!strings.Contains(got, `fx1: status=0 {"bindingId":"`+bindingID+`","enrollments":[]}`) ||
		!strings.Contains(got, `fx2: status=3 {"error":{"code":"BINDING_NOT_FOUND","message":"'fx2' has no binding, so it names no channel enrollment."`) ||
		!strings.Contains(got, `fx9: status=3 {"error":{"code":"PANE_NOT_FOUND","message":"Pane target 'fx9' was not found."}}`) ||
		!strings.Contains(got, `broken: status=1 {"error":{"code":"RECONCILIATION_FAILED","message":"Host driver fixture: fixture snapshot failed","suggestion":"Restore access to the fixture server at '`+socket+`' and retry this command."}}`) ||
		!strings.Contains(got, `fx3: status=1 {"error":{"code":"RECONCILIATION_FAILED","message":"Host driver fixture: fixture snapshot failed"}}`) ||
		!strings.Contains(got, `temp: status=3 {"error":{"code":"NAME_NOT_FOUND","message":"Identity 'Temp' was not found."`) ||
		!strings.Contains(got, `moved: status=3 {"error":{"code":"NAME_NOT_FOUND","message":"Identity 'Moved' is not active."`) ||
		!strings.Contains(got, "rows: temp retired=1 bindings=0; moved retired=0 bindings=0; worker bindings=1") ||
		!strings.Contains(got, "drift name: status=1 {\"error\":{\"code\":\"RECONCILIATION_FAILED\",\"message\":\"Host driver 'fixture' is unavailable or not approved.") ||
		!strings.Contains(got, `drift fx1: status=1 {"error":{"code":"RECONCILIATION_FAILED","message":"Host driver fixture is not installed."}}`) ||
		!strings.Contains(got, `fx4: status=1 {"error":{"code":"RECONCILIATION_FAILED","message":"Host driver fixture: fixture resolve failed"}}`) ||
		!strings.Contains(got, `fx5: status=1 {"error":{"code":"RECONCILIATION_FAILED","message":"Driver fixture: External command failed: Exit { code: Some(3), signal: None }"}}`) ||
		!strings.Contains(got, `fx7: status=1 {"error":{"code":"RECONCILIATION_FAILED","message":"Driver fixture: External command failed: Exit { code: None, signal: Some(15) }"}}`) ||
		!strings.Contains(got, `fx6: status=1 {"error":{"code":"RECONCILIATION_FAILED","message":"Driver fixture: resolve-target: the resolved pane ID is outside the declared syntax"}}`) {
		t.Fatalf("Go channel inspect of an external member:\n%s", got)
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("channel inspect external target\nGo:\n%s\nnative:\n%s", results["go"], native)
	}
}
