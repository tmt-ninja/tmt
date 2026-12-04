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

// GO1-03: add <target> <name> with a target in an approved external host's
// syntax binds that pane like native binding_command.rs (preflight
// resolve_target, then core bind_identity_with_creation through the host's
// conditional publish). The fixture driver keeps the pane's marker in a
// private state file per arm; a plain sleeper stands in for the host server
// and the pane, so no tmux runs.
func TestAddExternalHostTargetMatchesNative(t *testing.T) {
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
	socket := filepath.Join(world, "fixture.sock")
	driver := filepath.Join(world, "fixture-driver")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 92
request=$(cat)
state="$FIXTURE_STATE"
[ -f "$state/marker" ] || printf null > "$state/marker"
case "$3" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot","publish","clear"],"paneId":{"prefix":"fixture_"},"target":"fx{n}","conditionalPublish":true}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"driver-supplied"}}}' ;;
resolve-target)
  case "$request" in
  *'"fx2"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_2"}}' ;;
  *) printf '%%s\n' '{"error":{"code":"not_found","message":"no such pane"}}' ;;
  esac ;;
snapshot)
  case "$request" in
  *'"panes":['*'"fixture_2"'*|*'"panes":null'*|*'"socket"'*'}') printf '{"ok":{"panes":[{"id":"fixture_2","target":"fx2","cwd":null,"command":"claude","panePid":%d,"agentName":null,"suggestedName":null,"marker":%%s}]}}\n' "$(cat "$state/marker")" ;;
  *) printf '%%s\n' '{"ok":{"panes":[]}}' ;;
  esac ;;
publish)
  case "$request" in
  *'"expectedBindingId":""'*) ;;
  *) printf '%%s\n' '{"error":{"code":"refused","message":"fixture publishes only to an unbound pane"}}'; exit 0 ;;
  esac
  # Driver protocol wire.rs PublishRequest: an empty expectedBindingId means
  # no marker, and the binding's own ID also permits an idempotent retry.
  current=$(sed -n 's/.*"bindingId":"\([^"]*\)".*/\1/p' "$state/marker")
  wanted=$(printf '%%s' "$request" | sed -n 's/.*"marker":{[^}]*"bindingId":"\([^"]*\)".*/\1/p')
  if [ "$(cat "$state/marker")" != null ] && [ "$current" != "$wanted" ]; then
    printf '%%s\n' '{"error":{"code":"refused","message":"fixture pane is bound"}}'
    exit 0
  fi
  printf '%%s' "$request" | sed -n 's/.*"marker":\({[^}]*}\).*/\1/p' > "$state/marker"
  test -s "$state/marker" || { printf null > "$state/marker"; exit 94; }
  printf '%%s\n' '{"ok":{}}' ;;
clear) printf null > "$state/marker"; printf '%%s\n' '{"ok":{"cleared":true}}' ;;
*) exit 93 ;;
esac
`, socket, server.PID, pane.PID)
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	results := map[string]string{}
	for _, tc := range []struct{ flavor, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.executable == "" || (tc.flavor == "native" && !flavor.NativeCompatible) {
			continue
		}
		private := filepath.Join(world, tc.flavor)
		home, state := filepath.Join(private, "home"), filepath.Join(private, "driver-state")
		for _, dir := range []string{home, state} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		root := storagetest.Seed(t, filepath.Join(private, "state"))
		run := func(args ...string) string {
			t.Helper()
			cmd := exec.CommandContext(ctx, tc.executable, args...)
			cmd.Dir = private
			cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+home, tc.rootKey+"="+root.Dir,
				"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath, "FIXTURE_STATE="+state)
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				status = exit.ExitCode()
			}
			return fmt.Sprintf("status=%d %s", status, uuid.ReplaceAllString(strings.TrimSpace(string(out)), "<uuid>"))
		}
		if out := run("driver", "install", driver, "--yes", "--json"); !strings.HasPrefix(out, "status=0 ") {
			t.Fatalf("%s driver install: %s", tc.flavor, out)
		}
		var lines []string
		for _, step := range []struct{ label, target, name string }{
			{"add fresh", "fx2", "Fresh"}, {"ls", "fx2", ""}, {"add other", "fx2", "Other"},
			{"add missing", "fx9", "Missing"}, {"add again", "fx2", "Fresh"},
		} {
			args := []string{"add", step.target, step.name, "--json"}
			if step.name == "" {
				args = []string{"ls", step.target, "--json"}
			}
			lines = append(lines, step.label+": "+run(args...))
		}
		// GO1-03: Fresh, still bound to fx2, as an automatic identity (the
		// same row update in both arms): native Bind's name_auto_identity
		// renames it instead of binding another identity.
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE identities SET auto_named=1 WHERE canonical_name='fresh'`); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, "add auto: "+run("add", "fx2", "Renamed", "--json"), "ls auto: "+run("ls", "fx2", "--json"))
		var names []string
		rows, err := db.QueryContext(ctx, `SELECT canonical_name FROM identities ORDER BY canonical_name`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
		}
		_ = rows.Close()
		_ = db.Close()
		lines = append(lines, "identities: "+strings.Join(names, ","))
		marker, _ := os.ReadFile(filepath.Join(state, "marker"))
		// Native refresh_marker_name republishes the renamed identity's marker.
		lines = append(lines, "marker names Renamed: "+fmt.Sprint(strings.Contains(string(marker), `"name":"Renamed"`)))
		results[tc.flavor] = strings.Join(lines, "\n")
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	got := results["go"]
	for _, want := range []string{
		`add fresh: status=0 {"bound":true,"id":"<uuid>","name":"Fresh","pane":"fixture_2","lifetime":"temporary","agentName":{"status":"not_linked"},"session":{"unbound":null}}`,
		`ls: status=0 {"target":"fx2","identity":{"id":"<uuid>","name":"Fresh"`,
		`add other: status=5 {"error":{"code":"PANE_ALREADY_BOUND"`,
		`add auto: status=0 {"bound":true,"id":"<uuid>","name":"Renamed"`,
		"identities: renamed",
		`add missing: status=3 {"error":{"code":"PANE_NOT_FOUND","message":"Pane target 'fx9' was not found."}}`,
		"marker names Renamed: true",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("Go add of an external target, missing %s:\n%s", want, got)
		}
	}
	if native, ok := results["native"]; ok && native != got {
		t.Fatalf("add external target\nGo:\n%s\nnative:\n%s", got, native)
	}
}
