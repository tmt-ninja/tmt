//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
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

// CLI-14: talk to a member bound on an external host routes through the
// binding's host driver (native delivery.rs send_messages with
// Host::for_server), in both flavors against the same fixture driver.
func TestTalkDeliversToExternalHostMember(t *testing.T) {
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
		identityID = "9cb70dcb-d0ec-45aa-af4c-333177c98940"
		bindingID  = "c094d147-ccf4-40df-b8b6-32a0d28a9aee"
		senderID   = "60000000-0000-4000-8000-000000000011"
		serverID   = "f1f1f1f1-0000-4000-8000-000000000001"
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
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","snapshot","input","prompt"],"paneId":{"prefix":"fixture_"},"launch":["fixture-open","{session}","{command}"]}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"driver-supplied"}}}' ;;
snapshot) printf '%%s\n' '{"ok":{"panes":[{"id":"%s","target":null,"cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}]}}' ;;
prompt|input) printf '%%s %%s\n' "$3" "$request" >> "$FIXTURE_TRACE"; printf '%%s\n' '{"ok":{}}' ;;
*) exit 93 ;;
esac
`, socket, server.PID, paneID, pane.PID, marker)
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ flavor, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.executable == "" || (tc.flavor == "native" && !flavor.NativeCompatible) {
			continue
		}
		t.Run(tc.flavor, func(t *testing.T) {
			private := filepath.Join(world, tc.flavor)
			home, trace := filepath.Join(private, "home"), filepath.Join(private, "trace")
			if err := os.MkdirAll(home, 0700); err != nil {
				t.Fatal(err)
			}
			root := storagetest.Seed(t, filepath.Join(private, "state"))
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
				VALUES(?1,'Worker','worker','1','1'),(?2,'Sender','sender','1','1');
				INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
					pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state)
				VALUES(?3,?1,'fixture',?4,?5,?6,?7,?8,?9,?10,'1','1','unknown')`,
				identityID, senderID, bindingID, paneID, serverID, socket, server.PID, server.Start, pane.PID, pane.Start); err != nil {
				t.Fatal(err)
			}
			run := func(args ...string) ([]byte, int) {
				t.Helper()
				cmd := exec.CommandContext(ctx, tc.executable, args...)
				cmd.Dir = private
				cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+home, tc.rootKey+"="+root.Dir,
					"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath, "FIXTURE_TRACE="+trace)
				out, err := clitest.CombinedOutput(cmd)
				status := 0
				if err != nil {
					var exit *exec.ExitError
					if !errors.As(err, &exit) {
						t.Fatal(err)
					}
					status = exit.ExitCode()
				}
				return out, status
			}
			if out, status := run("driver", "install", driver, "--yes", "--json"); status != 0 {
				t.Fatalf("driver install %d: %s", status, out)
			}
			out, status := run("talk", "Worker", "external talk!", "--detach", "--identity", "Sender", "--json")
			var report map[string]any
			if status != 0 || json.Unmarshal(out, &report) != nil {
				t.Fatalf("talk %d: %s", status, out)
			}
			id, _ := report["requestId"].(string)
			if report["status"] != "sent" || report["pane"] != paneID || !strings.HasPrefix(id, "req_") {
				t.Fatalf("talk report %s", out)
			}
			written, err := os.ReadFile(trace)
			if err != nil {
				t.Fatal(err)
			}
			// Exactly one prompt carries the framed request with pane-safe text.
			lines := strings.Split(strings.TrimSpace(string(written)), "\n")
			if len(lines) != 1 || !strings.HasPrefix(lines[0], "prompt ") {
				t.Fatalf("driver writes %q", written)
			}
			var request struct {
				Socket string `json:"socket"`
				PaneID string `json:"paneId"`
				Text   string `json:"text"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(lines[0], "prompt ")), &request); err != nil ||
				request.Socket != socket || request.PaneID != paneID || !strings.Contains(request.Text, "external talk！") ||
				!strings.Contains(request.Text, id) {
				t.Fatalf("prompt request %q: %v", lines[0], err)
			}
		})
	}
}
