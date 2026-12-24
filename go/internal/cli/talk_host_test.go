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
	"regexp"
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
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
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
	} {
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

			// No Digest policy or tick. Low must reach the same live driver
			// without --detach, keep its receipt and leave no live waiter.
			out, status = run("talk", "Worker", "routine check", "--priority", "low", "--identity", "Sender", "--json")
			var low talkReport
			if status != 0 || json.Unmarshal(out, &low) != nil || low.Status != "sent" || low.Pane != paneID ||
				low.Priority != "low" || low.Digest || low.DigestUntilMs != nil || low.RequestID == "" {
				t.Fatalf("low talk %d: %s", status, out)
			}
			written, err = os.ReadFile(trace)
			lines = strings.Split(strings.TrimSpace(string(written)), "\n")
			if err != nil || len(lines) != 2 || !strings.HasPrefix(lines[1], "prompt ") ||
				!strings.Contains(lines[1], "routine check") || !strings.Contains(lines[1], string(low.RequestID)+" --receipt ") {
				t.Fatalf("low prompt %q: %v", written, err)
			}
			var waiting, held bool
			var wake string
			err = db.QueryRowContext(ctx, `SELECT wait_active, wake_state, EXISTS(SELECT 1 FROM focus_items WHERE request_id=?1)
				FROM request_attempts WHERE request_id=?1`, low.RequestID).Scan(&waiting, &wake, &held)
			if err != nil || waiting || held || wake != "sent" {
				t.Fatalf("low waiter=%t held=%t wake=%q: %v", waiting, held, wake, err)
			}

			// An explicit fyi takes the same route without a reply command.
			out, status = run("talk", "Worker", "status note", "--kind", "fyi", "--identity", "Sender", "--json")
			var note map[string]any
			if status != 0 || json.Unmarshal(out, &note) != nil || note["status"] != "sent" || note["priority"] != "low" ||
				note["replyExpected"] != false || note["digestUntilMs"] != nil {
				t.Fatalf("fyi talk %d: %s", status, out)
			}
			written, err = os.ReadFile(trace)
			lines = strings.Split(strings.TrimSpace(string(written)), "\n")
			if err != nil || len(lines) != 3 || !strings.Contains(lines[2], "status note") ||
				!strings.Contains(lines[2], "No reply is expected.") || strings.Contains(lines[2], "--receipt") {
				t.Fatalf("fyi prompt %q: %v", written, err)
			}
		})
	}
}

// CLI-14 slice 3: talk to a target in an approved external host's syntax
// resolves it like channel (native talk_command/preparation.rs -> target.rs
// resolve, pane branch). The bound pane takes the member's Inbox route and
// one prompt through the driver; an unknown target is no pane. A pane with no
// binding takes the Pane route (native refresh, then Host::send input_at:
// paste, then Enter alone), and a paste the driver refuses sends nothing. Go
// and native run against the same fixture driver, with sleepers and no tmux.
func TestTalkToExternalHostTargetMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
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
	server, pane, open, refusing := sleeper(), sleeper(), sleeper(), sleeper()
	const (
		identityID = "9cb70dcb-d0ec-45aa-af4c-333177c98942"
		bindingID  = "c094d147-ccf4-40df-b8b6-32a0d28a9ab0"
		senderID   = "60000000-0000-4000-8000-000000000012"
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
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot","input","prompt"],"paneId":{"prefix":"fixture_"},"target":"fx{n}","launch":["fixture-open","{session}","{command}"]}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"driver-supplied"}}}' ;;
resolve-target)
  case "$request" in
  *'"fx1"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_1"}}' ;;
  *'"fx2"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_2"}}' ;;
  *'"fx3"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_3"}}' ;;
  *) printf '%%s\n' '{"error":{"code":"not_found","message":"no such pane"}}' ;;
  esac ;;
snapshot)
  case "$request" in
  *'"panes":["fixture_2"]'*) printf '%%s\n' '{"ok":{"panes":[{"id":"fixture_2","target":"fx2","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":null}]}}' ;;
  *'"panes":["fixture_3"]'*) printf '%%s\n' '{"ok":{"panes":[{"id":"fixture_3","target":"fx3","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":null}]}}' ;;
  *) if [ -f "$FIXTURE_GONE" ]; then printf '%%s\n' '{"ok":{"panes":[]}}'
     elif [ -f "$FIXTURE_UNMARKED" ]; then printf '%%s\n' '{"ok":{"panes":[{"id":"%s","target":"fx1","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":null}]}}'
     else printf '%%s\n' '{"ok":{"panes":[{"id":"%s","target":"fx1","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}]}}'; fi ;;
  esac ;;
prompt|input)
  printf '%%s %%s\n' "$3" "$request" >> "$FIXTURE_TRACE"
  if [ -f "$FIXTURE_REFUSE" ]; then printf '%%s\n' '{"error":{"code":"unsupported","message":"fixture refuses input"}}'; exit; fi
  case "$request" in
  *'"paneId":"fixture_3"'*) printf '%%s\n' '{"error":{"code":"unsupported","message":"fixture refuses input"}}' ;;
  *) printf '%%s\n' '{"ok":{}}' ;;
  esac ;;
*) exit 93 ;;
esac
`, socket, server.PID, open.PID, refusing.PID, paneID, pane.PID, paneID, pane.PID, marker)
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	results := map[string]string{}
	for _, tc := range []struct{ flavor, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
	} {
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
		if _, err := db.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
			VALUES(?1,'Worker','worker','1','1'),(?2,'Sender','sender','1','1'),
				('60000000-0000-4000-8000-000000000013','Idle','idle','1','1');
			INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
				pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state)
			VALUES(?3,?1,'fixture',?4,?5,?6,?7,?8,?9,?10,'1','1','unknown');
			INSERT INTO host_servers(server_id,host,socket_path,server_pid,server_start_time,first_seen_at_ms)
			VALUES(?5,'fixture',?6,?7,?8,1)`,
			identityID, senderID, bindingID, paneID, serverID, socket, server.PID, server.Start, pane.PID, pane.Start); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		run := func(args ...string) (map[string]any, string) {
			t.Helper()
			cmd := exec.CommandContext(ctx, tc.executable, args...)
			cmd.Dir = private
			cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+home, tc.rootKey+"="+root.Dir,
				"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath, "FIXTURE_TRACE="+trace,
				"FIXTURE_REFUSE="+filepath.Join(private, "refuse"), "FIXTURE_GONE="+filepath.Join(private, "gone"),
				"FIXTURE_UNMARKED="+filepath.Join(private, "unmarked"))
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				status = exit.ExitCode()
			}
			var report map[string]any
			_ = json.Unmarshal(out, &report)
			return report, fmt.Sprintf("status=%d %s", status, strings.TrimSpace(string(out)))
		}
		if _, out := run("driver", "install", driver, "--yes", "--json"); !strings.HasPrefix(out, "status=0 ") {
			t.Fatalf("%s driver install: %s", tc.flavor, out)
		}
		report, out := run("talk", "fx1", "external target talk", "--detach", "--identity", "Sender", "--json")
		id, _ := report["requestId"].(string)
		written, _ := os.ReadFile(trace)
		lines := strings.Split(strings.TrimSpace(string(written)), "\n")
		prompts := 0
		for _, line := range lines {
			if strings.HasPrefix(line, "prompt ") && strings.Contains(line, "external target talk") && id != "" && strings.Contains(line, id) {
				prompts++
			}
		}
		row := fmt.Sprintf("fx1: status=%v pane=%v recipient=%v prompts=%d of %d writes", report["status"], report["pane"],
			report["recipient"], prompts, len(lines))
		if !strings.HasPrefix(id, "req_") {
			row += " raw=" + out
		}
		_, missing := run("talk", "fx9", "no pane", "--detach", "--identity", "Sender", "--json")
		row += "\nfx9: " + missing
		// The unbound pane takes the Pane route: paste, then Enter alone.
		report, out = run("talk", "fx2", "unbound pane talk", "--detach", "--identity", "Sender", "--json")
		id, _ = report["requestId"].(string)
		written, _ = os.ReadFile(trace)
		var inputs []string
		for _, line := range strings.Split(strings.TrimSpace(string(written)), "\n") {
			if !strings.Contains(line, `"paneId":"fixture_2"`) {
				continue
			}
			switch {
			case strings.HasPrefix(line, "input ") && strings.Contains(line, `"enter":false`) && id != "" &&
				strings.Contains(line, id) && strings.Contains(line, "unbound pane talk"):
				inputs = append(inputs, "paste")
			case strings.HasPrefix(line, "input ") && strings.Contains(line, `"text":""`) && strings.Contains(line, `"enter":true`):
				inputs = append(inputs, "enter")
			default:
				inputs = append(inputs, "other")
			}
		}
		row += fmt.Sprintf("\nfx2: status=%v pane=%v inputs=%v", report["status"], report["pane"], inputs)
		if !strings.HasPrefix(id, "req_") {
			row += " raw=" + out
		}
		// A pane without an identity cannot keep a message without a reply:
		// an explicit fyi types nothing and names the flags that send it.
		before, _ := os.ReadFile(trace)
		if _, out := run("talk", "fx2", "status note", "--kind", "fyi", "--identity", "Sender", "--json"); !strings.HasPrefix(out, "status=1 ") ||
			!strings.Contains(out, "USAGE_ERROR") || !strings.Contains(out, "--priority normal --reply") {
			t.Fatalf("fyi to an unbound pane: %s", out)
		}
		if after, _ := os.ReadFile(trace); string(after) != string(before) {
			t.Fatalf("a refused fyi reached the driver: %s", after)
		}
		// Every failure row is the whole document: code, message,
		// suggestion and stage in native's key order, request and target
		// fields, with only the request ID, the fixture's private paths and
		// the binary name normalized. A field-by-field projection hid a key
		// order difference and read deliveryState from the wrong level.
		failed := func(label string, args ...string) string {
			_, out := run(append([]string{"talk"}, append(args, "--identity", "Sender", "--json")...)...)
			requestID := regexp.MustCompile(`req_[0-9a-f-]+`).FindString(out)
			if requestID == "" {
				requestID = "<no request id>"
			}
			return "\n" + label + ": " + strings.NewReplacer(requestID, "<id>", private, "<private>",
				"'"+filepath.Base(tc.executable)+" ", "'<tmt> ", filepath.Base(tc.executable)+" ", "<tmt> ").Replace(out)
		}
		// A refused paste sent nothing (the Pane route, Delivery::Transport).
		row += failed("fx3", "fx3", "refused pane talk", "--detach")
		// Native talk's channel-refusal shapes for a named member
		// (talk_command.rs :460-467 ChannelUnavailable, :172-180
		// unverified_delivery, :536-551 Transport).
		record := filepath.Join(root.Dir, "channels", bindingID+".json")
		if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(record, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		row += failed("unreadable enrollment", "Worker", "fenced member talk", "--detach")
		if err := os.Remove(record); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(private, "refuse"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		row += failed("refused member", "Worker", "refused member talk", "--detach")
		// The member's binding records a plain program and its host would
		// accept input: native delivery::status answers NotAgent for a
		// present binding on every host and talk refuses before it stores
		// anything (preparation.rs :62-66). A request typed there would run
		// as a command, so the row also proves that no attempt was stored
		// and that the driver was asked for no input.
		if err := os.Remove(filepath.Join(private, "refuse")); err != nil {
			t.Fatal(err)
		}
		attempts := func() (count int) {
			t.Helper()
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_attempts").Scan(&count); err != nil {
				t.Fatal(err)
			}
			return count
		}
		driverWrites := func() int {
			written, _ := os.ReadFile(trace)
			return strings.Count(string(written), "\n")
		}
		db, err = sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE bindings SET plain_program='bash' WHERE identity_id=?1", identityID); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		storedBefore, writesBefore := attempts(), driverWrites()
		row += failed("plain program member", "Worker", "plain member talk", "--detach")
		row += fmt.Sprintf(" attempts stored=%d driver writes=%d", attempts()-storedBefore, driverWrites()-writesBefore)
		// An unbound recipient waits for its inbox pull: the timeout carries
		// native inspection()'s unbound form (talk_command.rs :127-137).
		row += failed("unbound timeout", "Idle", "unbound member talk", "--timeout", "1")
		// Native delivery::status on a host other than tmux (delivery.rs
		// :339-392, host/driver.rs status :232-260). A present pane whose
		// RECORDED runtime is gone and was not replaced is Offline: the
		// request is queued for the inbox, nothing reaches the driver, and
		// the loss is written. Then the pane itself gone from the driver's
		// snapshot: Offline again, from the first status read.
		agent := exec.CommandContext(ctx, "/bin/sleep", "120")
		if err := agent.Start(); err != nil {
			t.Fatal(err)
		}
		var recorded runtime.Incarnation
		waitForPrivateFake(t, ctx, func() (bool, error) {
			found, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, agent.Process.Pid)
			recorded = found.Incarnation
			return err == nil && recorded.Valid(), err
		})
		// The stand-in is this test's own child, ended and reaped here.
		_ = agent.Process.Kill()
		_ = agent.Wait()
		waitForPrivateFake(t, ctx, func() (bool, error) {
			found, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, recorded.PID)
			return err == nil && found.State == runtime.Gone, nil
		})
		state := func(query string, args ...any) (value string) {
			t.Helper()
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.QueryRowContext(ctx, query, args...).Scan(&value); err != nil {
				t.Fatal(err)
			}
			return value
		}
		db, err = sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE bindings SET plain_program=NULL, runtime_state='running', last_transition='started',
			runtime_pid=?2, runtime_start_identity=?3 WHERE identity_id=?1`, identityID, recorded.PID, recorded.Start); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		storedBefore, writesBefore = attempts(), driverWrites()
		row += failed("recorded runtime gone", "Worker", "offline member talk", "--detach")
		row += fmt.Sprintf(" attempts stored=%d driver writes=%d runtime state=%s", attempts()-storedBefore, driverWrites()-writesBefore,
			state("SELECT runtime_state FROM bindings WHERE identity_id=?1", identityID))
		if err := os.WriteFile(filepath.Join(private, "gone"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		storedBefore, writesBefore = attempts(), driverWrites()
		row += failed("pane gone", "Worker", "gone pane talk", "--detach")
		row += fmt.Sprintf(" attempts stored=%d driver writes=%d bindings of the member=%s", attempts()-storedBefore, driverWrites()-writesBefore,
			state("SELECT COUNT(*) FROM bindings WHERE identity_id=?1", identityID))
		// The pane is back in the driver's snapshot without the binding's
		// marker. Status decides nothing (native MarkerMismatch is an
		// unknown presence), and resolution reconciles the host's fresh
		// snapshot before anything is stored (target.rs :147-167, core
		// binding/observation.rs :287-317): the request waits for the
		// member, nothing is typed, and the binding stays (#8844).
		if err := os.Remove(filepath.Join(private, "gone")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(private, "unmarked"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		storedBefore, writesBefore = attempts(), driverWrites()
		row += failed("marker missing", "Worker", "unmarked pane talk", "--detach")
		row += fmt.Sprintf(" attempts stored=%d driver writes=%d bindings of the member=%s", attempts()-storedBefore,
			driverWrites()-writesBefore, state("SELECT COUNT(*) FROM bindings WHERE identity_id=?1", identityID))
		results[tc.flavor] = row
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	want := `fx9: status=3 {"error":{"code":"PANE_NOT_FOUND","message":"Pane target 'fx9' was not found."`
	if got := results["go"]; !strings.HasPrefix(got, "fx1: status=sent pane="+paneID+" ") ||
		!strings.Contains(got, " prompts=1 of 1 writes") || !strings.Contains(got, want) ||
		!strings.Contains(got, "fx2: status=sent pane=fixture_2 inputs=[paste enter]") ||
		!strings.Contains(got, "no longer carries the mark of Worker and may belong to somebody else, so the request waits.") ||
		!strings.HasSuffix(got, " attempts stored=1 driver writes=0 bindings of the member=1") ||
		!strings.Contains(got, `fx3: status=1 {"error":{"code":"DELIVERY_PREPARATION_FAILED","message":"Message preparation failed before pane input.","suggestion":"Inspect with '<tmt> result <id>' and '<tmt> check fx3' before deciding whether to retry.","stage":"prepare"},"requestId":"<id>","target":"fx3","pane":"fixture_3"}`) {
		t.Fatalf("Go talk to an external target:\n%s", got)
	}
}
