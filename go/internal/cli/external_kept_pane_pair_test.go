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
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// An external host's driver returns the bound pane, and this machine cannot
// sample that pane's process start. Native keeps the row with no start
// (host/external/session.rs observe :524-534, observation :559-566) and
// core decides by its PID and marker (binding/observation.rs :61-87): the
// binding is Active. A reader that drops the row instead sees a verified
// server without the pane, which is a LOST pane: the reconcile detaches a
// saved binding or retires a temporary identity that are both there, a
// write the user cannot see. Every command that reconciles an external
// binding is run here on a fresh copy of the same record, and each row is
// what the command answered with what it left in the store. The control is
// the snapshot that really has no pane, where the detach must happen.
//
// The fixture answers a capture, so a check of such a pane is compared end
// to end. A driver that declares no capture op is another difference (Go
// refuses before it starts the driver, native starts it): an open PORTING
// line with both sentences, and its own pair when it is ported.
//
// The world has no tmux: a fixture driver script, a sleeper as the host's
// server, and a pane pid that no process holds.
func TestExternalPaneWithNoSampledStartIsNotLostMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	// A plain stand-in process for the host server, not a tmt binary.
	sleeper := exec.CommandContext(ctx, "/bin/sleep", "120")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() })
	var server runtime.Incarnation
	waitForPrivateFake(t, ctx, func() (bool, error) {
		found, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, sleeper.Process.Pid)
		server = found.Incarnation
		return err == nil && server.Valid(), err
	})
	// A pid no process holds, as the process observation itself reports it,
	// inside every platform's pid range so the batched read takes it.
	gone := 99990
	for ; ; gone-- {
		found, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, gone)
		if err != nil {
			t.Fatal(err)
		}
		if found.State == runtime.Gone {
			break
		}
	}
	const (
		identityID = "9cb70dcb-d0ec-45aa-af4c-333177c98942"
		bindingID  = "c094d147-ccf4-40df-b8b6-32a0d28a9ab0"
		serverID   = "f1f1f1f1-0000-4000-8000-000000000003"
		paneID     = "fixture_1"
		paneStart  = "ps-v1:Mon Jan 1 00:00:00 2001"
	)
	socket := filepath.Join(world, "fixture.sock")
	marker := fmt.Sprintf(`{"name":"Worker","canonicalName":"worker","identityId":"%s","bindingId":"%s","serverId":"%s","panePid":%d}`,
		identityID, bindingID, serverID, gone)
	driver := filepath.Join(world, "fixture-driver")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 92
request=$(cat)
case "$3" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot","clear","capture"],"paneId":{"prefix":"fixture_"},"target":"fx{n}"}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"driver-supplied"}}}' ;;
resolve-target) printf '%%s\n' '{"ok":{"paneId":"fixture_1"}}' ;;
snapshot)
  if [ -f "$FIXTURE_GONE" ]; then printf '%%s\n' '{"ok":{"panes":[]}}'
  else printf '%%s\n' '{"ok":{"panes":[{"id":"%s","target":"fx1","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}]}}'; fi ;;
clear) printf 'clear\n' >> "$FIXTURE_TRACE"; printf '%%s\n' '{"ok":{"cleared":true}}' ;;
capture) printf '%%s\n' '{"ok":{"text":"kept pane screen"}}' ;;
*) exit 93 ;;
esac
`, socket, server.PID, paneID, gone, marker)
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		name string
		args []string
	}{
		{"check by name", []string{"check", "Worker", "--json"}},
		{"channel by name", []string{"channel", "inspect", "Worker", "--json"}},
		{"channel by target", []string{"channel", "inspect", "fx1", "--json"}},
		{"ls", []string{"ls", "--json"}},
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
		query := func(statement string, args ...any) (value string) {
			t.Helper()
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if strings.HasPrefix(statement, "SELECT") {
				if err := db.QueryRowContext(ctx, statement, args...).Scan(&value); err != nil {
					t.Fatal(err)
				}
				return value
			}
			if _, err := db.ExecContext(ctx, statement, args...); err != nil {
				t.Fatal(err)
			}
			return ""
		}
		// The same record before every row, whatever the row before left.
		seed := func(lifetime string) {
			t.Helper()
			query(`DELETE FROM bindings`)
			query(`DELETE FROM identities`)
			query(`INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) VALUES(?1,'Worker','worker',?2,'1','1')`,
				identityID, lifetime)
			query(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
				pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state)
				VALUES(?1,?2,'fixture',?3,?4,?5,?6,?7,?8,?9,'1','1','unknown')`,
				bindingID, identityID, paneID, serverID, socket, server.PID, server.Start, gone, paneStart)
			query(`INSERT OR REPLACE INTO host_servers(server_id,host,socket_path,server_pid,server_start_time,first_seen_at_ms)
				VALUES(?1,'fixture',?2,?3,?4,1)`, serverID, socket, server.PID, server.Start)
		}
		trace := filepath.Join(private, "trace")
		var stdin string
		run := func(args ...string) string {
			t.Helper()
			cmd := exec.CommandContext(ctx, tc.executable, args...)
			if stdin != "" {
				cmd.Stdin, stdin = strings.NewReader(stdin), ""
			}
			cmd.Dir = private
			cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+home, tc.rootKey+"="+root.Dir,
				"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath,
				"FIXTURE_GONE="+filepath.Join(private, "gone"), "FIXTURE_TRACE="+trace)
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				status = exit.ExitCode()
			}
			return fmt.Sprintf("status=%d %s", status, strings.NewReplacer(private, "<private>", world, "<world>",
				"'"+filepath.Base(tc.executable)+" ", "'<tmt> ", filepath.Base(tc.executable)+" ", "<tmt> ").Replace(strings.TrimSpace(string(out))))
		}
		stored := func() string {
			return fmt.Sprintf("live identity rows=%s bindings=%s pane start=%s",
				query(`SELECT COUNT(*) FROM identities WHERE id=?1 AND retired_at_ms IS NULL`, identityID),
				query(`SELECT COUNT(*) FROM bindings WHERE id=?1`, bindingID),
				query(`SELECT COALESCE((SELECT pane_incarnation FROM bindings WHERE id=?1),'none')`, bindingID))
		}
		seed("saved")
		if out := run("driver", "install", driver, "--yes", "--json"); !strings.HasPrefix(out, "status=0 ") {
			t.Fatalf("%s driver install: %s", tc.flavor, out)
		}
		var document strings.Builder
		for _, lifetime := range []string{"saved", "temporary"} {
			for _, row := range rows {
				seed(lifetime)
				out := run(row.args...)
				if row.name == "ls" {
					t.Logf("%s %s ls: %s", tc.flavor, lifetime, out)
					// The listing carries times; the row is its status and
					// what it says of the member.
					out = fmt.Sprintf("%s lists the member active=%t on its pane=%t", out[:strings.Index(out+" ", " ")],
						strings.Contains(out, `"presence":"active"`), strings.Contains(out, `"pane":"`+paneID+`"`))
				}
				fmt.Fprintf(&document, "%s, %s: %s\n  stored: %s\n", row.name, lifetime, out, stored())
			}
		}
		// The API's remove (native verified_stop/identity.rs remove_by_id,
		// core binding/operations.rs remove_entry :1353-1379): the
		// identity goes either way, and the driver is asked to clear the
		// marker only for an Active binding (:1149-1153). Read as lost, the
		// marker stays on a pane that is there.
		clears := func() int {
			written, _ := os.ReadFile(trace)
			return strings.Count(string(written), "clear\n")
		}
		seed("saved")
		before := clears()
		stdin = `{"version":1,"operation":"identity.remove","input":{"identityId":"` + identityID + `","expectedName":"Worker"}}` + "\n"
		fmt.Fprintf(&document, "api remove, saved: %s\n  stored: %s marker clears asked of the driver=%d\n", run("api"), stored(), clears()-before)
		if tc.flavor == "go" {
			// Two more readers decide on the same evidence and have no
			// row of their own: the API's stop (the same lifecycle
			// evidence; it reports the pane gone for a lost one) and
			// guarded add (a lost saved binding lets the name be bound
			// to another pane). Both are asked in this process, over
			// this arm's approved driver.
			seed("saved")
			identity := core.Identity{ID: identityID, Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
			binding := core.Binding{ID: bindingID, IdentityID: identityID, PaneID: paneID, PanePID: uint64(gone), PaneIncarnation: new(paneStart),
				Server: core.ServerEvidence{Host: "fixture", ID: serverID, Socket: socket, PID: uint64(server.PID), StartTime: server.Start}}
			binder := bindingCLI{root: root}
			lifecycle := lifecycleBindingEvidence(ctx, root, binder, identity, binding)
			guarded, _ := core.EvaluateBinding(identity, &binding, binder.guardedRecordedProbe(ctx, binding))
			if lifecycle != core.BindingActive || guarded != core.BindingActive {
				t.Errorf("a returned pane with no sampled start: lifecycle evidence %v, guarded add %v; want active (%v)",
					lifecycle, guarded, core.BindingActive)
			}
		}
		// The control: the driver's snapshot really has no pane.
		if err := os.WriteFile(filepath.Join(private, "gone"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, lifetime := range []string{"saved", "temporary"} {
			seed(lifetime)
			fmt.Fprintf(&document, "control, the pane is gone, %s: %s\n  stored: %s\n", lifetime, run("check", "Worker", "--json"), stored())
		}
		results[tc.flavor] = document.String()
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	const kept = "live identity rows=1 bindings=1 pane start=" + "ps-v1:Mon Jan 1 00:00:00 2001"
	got := results["go"]
	if strings.Count(got, "  stored: "+kept+"\n") != 8 || strings.Count(got, `"output":"kept pane screen`) != 2 || !strings.Contains(got, " marker clears asked of the driver=1\n") ||
		!strings.Contains(got, "control, the pane is gone, saved: status=3 ") ||
		!strings.Contains(got, "saved: status=3 {\"error\":{\"code\":\"NAME_NOT_FOUND\"") ||
		!strings.Contains(got, "  stored: live identity rows=1 bindings=0 pane start=none\n") ||
		!strings.Contains(got, "  stored: live identity rows=0 bindings=0 pane start=none\n") {
		t.Errorf("Go on an external pane with no sampled start:\n%s", got)
	}
	if native, ok := results["native"]; ok && native != got {
		t.Errorf("an external pane with no sampled start\nGo:\n%s\nnative:\n%s", got, native)
	}
}
