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
	"slices"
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
	ctx, cancel := context.WithTimeout(t.Context(), privateFixtureTimeoutScale*60*time.Second)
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
	socket := filepath.Join(world, "fixture.sock")
	driver := filepath.Join(world, "fixture-driver")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 92
# The driver wire is one compact JSON object, with or without a final
# newline. Read it in this process so probes do not wait for a cat child.
IFS= read -r request || :
state="$FIXTURE_STATE"
printf '%%s\n' "$3" >> "$state/calls"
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
  [ ! -f "$state/probe-unavailable" ] || exit 95
  IFS= read -r marker < "$state/marker" || :
  case "$request" in
  *'"fixture_8"'*) exit 95 ;; # an unreachable pane: native probe Unknown
  *'"panes":['*'"fixture_2"'*|*'"panes":null'*|*'"socket"'*'}') printf '{"ok":{"panes":[{"id":"fixture_2","target":"fx2","cwd":null,"command":"claude","panePid":%d,"agentName":null,"suggestedName":null,"marker":%%s}]}}\n' "$marker" ;;
  *) printf '%%s\n' '{"ok":{"panes":[]}}' ;;
  esac ;;
publish)
  if [ -f "$state/refuse-publish" ]; then
    printf '%%s\n' '{"error":{"code":"refused","message":"fixture cosmetic publication refused"}}'; exit 0
  fi
  # Driver protocol wire.rs PublishRequest: expectedBindingId compares the
  # marker with this ID, empty meaning no marker, and the binding's own ID
  # also permits an idempotent retry.
  case "$request" in
  *'"expectedBindingId":"'*) ;;
  *) printf '%%s\n' '{"error":{"code":"refused","message":"fixture publishes only conditionally"}}'; exit 0 ;;
  esac
  # Extract the fixture's flat marker and UUID fields without launching
  # a pipeline for each field inside the driver's request deadline.
  expected=${request#*'"expectedBindingId":"'}
  expected=${expected%%%%'"'*}
  IFS= read -r current < "$state/marker" || :
  case "$current" in
    null) current= ;;
    *) current=${current#*'"bindingId":"'}; current=${current%%%%'"'*} ;;
  esac
  marker=${request#*'"marker":'}
  marker=${marker%%%%'}'*}'}'
  case "$marker" in *'"bindingId":"'*) ;; *) exit 94 ;; esac
  wanted=${marker#*'"bindingId":"'}
  wanted=${wanted%%%%'"'*}
  if [ "$current" != "$expected" ] && [ "$current" != "$wanted" ]; then
    printf '%%s\n' '{"error":{"code":"refused","message":"fixture pane is bound"}}'
    exit 0
  fi
  printf '%%s' "$marker" > "$state/marker"
  if [ -f "$state/stage-stale" ]; then
    rm "$state/stage-stale"
    sed 's/"name":"Fresh"/"name":"Stale"/; s/"canonicalName":"fresh"/"canonicalName":"stale"/' "$state/marker" > "$state/stale-marker"
    mv "$state/stale-marker" "$state/marker"
  fi
  test -s "$state/marker" || { printf null > "$state/marker"; exit 94; }
  printf '%%s\n' '{"ok":{}}' ;;
name-agent)
  printf '%%s\n' '{"ok":{}}' ;;
clear) printf null > "$state/marker"; printf '%%s\n' '{"ok":{"cleared":true}}' ;;
*) exit 93 ;;
esac
`, socket, server.PID, pane.PID)
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	namingDriver := filepath.Join(world, "fixture-naming-driver")
	namingScript := strings.Replace(script, `"publish","clear"]`, `"publish","clear","name-agent"]`, 1)
	if err := os.WriteFile(namingDriver, []byte(namingScript), 0700); err != nil {
		t.Fatal(err)
	}

	// CLI-29b1: a driver without conditionalPublish. Native publish_if sends
	// it no expected binding and publishes unconditionally (session.rs:675).
	legacyDriver := filepath.Join(world, "fixture-legacy-driver")
	legacyScript := strings.Replace(script, `,"conditionalPublish":true`, ``, 1)
	legacyScript = strings.Replace(legacyScript, `  case "$request" in
  *'"expectedBindingId":"'*) ;;
  *) printf '%s\n' '{"error":{"code":"refused","message":"fixture publishes only conditionally"}}'; exit 0 ;;
  esac
`, `  case "$request" in
  *'"expectedBindingId"'*) printf '%s\n' '{"error":{"code":"invalid_request","message":"legacy fixture got an expected binding"}}'; exit 0 ;;
  esac
  printf '%s' "$request" | sed -n 's/.*"marker":\({[^}]*}\).*/\1/p' > "$state/marker"
  printf '%s\n' '{"ok":{}}'; exit 0
`, 1)
	if legacyScript == script || !strings.Contains(legacyScript, "legacy fixture got an expected binding") {
		t.Fatal("legacy fixture script did not change")
	}
	if err := os.WriteFile(legacyDriver, []byte(legacyScript), 0700); err != nil {
		t.Fatal(err)
	}

	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	results := map[string]string{}
	for _, tc := range []struct {
		flavor, executable, rootKey string
		naming, legacy              bool
	}{
		{"go", launcher, flavor.EnvHome, false, false},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", false, false},
		{"go", launcher, flavor.EnvHome, true, false},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", true, false},
		{"go", launcher, flavor.EnvHome, false, true},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", false, true},
	} {
		if tc.executable == "" || (tc.flavor == "native" && !flavor.NativeCompatible) {
			continue
		}
		private := filepath.Join(world, tc.flavor)
		install := driver
		if tc.naming {
			private += "-naming"
			install = namingDriver
		}
		if tc.legacy {
			private += "-legacy"
			install = legacyDriver
		}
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
		if out := run("driver", "install", install, "--yes", "--json"); !strings.HasPrefix(out, "status=0 ") {
			t.Fatalf("%s driver install: %s", tc.flavor, out)
		}
		if tc.naming {
			if err := os.WriteFile(filepath.Join(state, "stage-stale"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			out := run("add", "fx2", "Fresh", "--json")
			if !strings.HasPrefix(out, "status=0 ") || !strings.Contains(out, `"agentName":{"status":"set","name":"Fresh"}`) {
				t.Fatalf("%s external add with naming: %s", tc.flavor, out)
			}
			data, err := os.ReadFile(filepath.Join(state, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			calls := strings.Fields(string(data))
			first := slices.Index(calls, "publish")
			last := slices.Index(calls, "name-agent")
			if first < 0 || last != len(calls)-1 {
				t.Fatalf("%s add did not end with one name-agent call: %v", tc.flavor, calls)
			}
			rest := calls[first+1 : last]
			second := slices.Index(rest, "publish")
			if second < 1 || !slices.Contains(rest[:second], "snapshot") || slices.Contains(rest[second+1:], "publish") {
				t.Fatalf("%s add did not refresh its stale marker before naming: %v", tc.flavor, calls)
			}
			marker, err := os.ReadFile(filepath.Join(state, "marker"))
			if err != nil || !strings.Contains(string(marker), `"name":"Fresh"`) {
				t.Fatalf("%s add left marker %q: %v", tc.flavor, marker, err)
			}
			continue
		}

		if tc.legacy {
			// A guarded add, its listing, an occupied pane, then the same
			// name again (the bound identity's ordinary rebind).
			var legacy []string
			for _, args := range [][]string{{"add", "fx2", "Fresh", "--json"}, {"ls", "fx2", "--json"},
				{"add", "fx2", "Other", "--json"}, {"add", "fx2", "Fresh", "--json"}} {
				legacy = append(legacy, strings.Join(args[:len(args)-1], " ")+": "+run(args...))
			}
			marker, _ := os.ReadFile(filepath.Join(state, "marker"))
			legacy = append(legacy, "marker names Fresh: "+fmt.Sprint(strings.Contains(string(marker), `"name":"Fresh"`)))
			results[tc.flavor+"-legacy"] = strings.Join(legacy, "\n")
			if tc.flavor == "go" && !strings.HasPrefix(legacy[0], "add fx2 Fresh: status=0 ") {
				t.Fatalf("Go refused a legacy driver's guarded add:\n%s", results["go-legacy"])
			}
			continue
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
		// same row update in both arms). Native Bind renames an automatic
		// identity only without a pane selector (binding_command.rs:584-590),
		// so an add naming the pane refuses like any occupied pane.
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE identities SET auto_named=1 WHERE canonical_name='fresh'`); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, "add auto: "+run("add", "fx2", "Renamed", "--json"), "ls auto: "+run("ls", "fx2", "--json"),
			"mv: "+run("mv", "Fresh", "Renamed", "--json"))
		identities := func() string {
			t.Helper()
			var names []string
			rows, err := db.QueryContext(ctx, `SELECT i.canonical_name, i.retired_at_ms IS NOT NULL, b.pane_id IS NOT NULL
				FROM identities i LEFT JOIN bindings b ON b.identity_id = i.id ORDER BY 1, 2, 3`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var name string
				var retired, bound bool
				if err := rows.Scan(&name, &retired, &bound); err != nil {
					t.Fatal(err)
				}
				names = append(names, fmt.Sprintf("%s(retired=%t,bound=%t)", name, retired, bound))
			}
			return strings.Join(names, ",")
		}
		markerNames := func(name string) string {
			marker, _ := os.ReadFile(filepath.Join(state, "marker"))
			return fmt.Sprint(strings.Contains(string(marker), `"name":"`+name+`"`))
		}
		// mv's Renamed cosmetics: native refresh_marker_name republishes it.
		lines = append(lines, "identities: "+identities(), "marker names Renamed: "+markerNames("Renamed"))
		clearMarker := func() {
			t.Helper()
			if err := os.WriteFile(filepath.Join(state, "marker"), []byte("null"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		renamedID := func() string {
			t.Helper()
			var id string
			if err := db.QueryRowContext(ctx, `SELECT id FROM identities WHERE canonical_name='renamed' AND retired_at_ms IS NULL`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return id
		}
		// GO1-03: native reconcile_before_bind before a plain add's bind
		// (operations.rs:34-55). With the marker gone the binding is a
		// MarkerMismatch (observation.rs:71-73): detached, and the same
		// temporary identity binds again.
		clearMarker()
		unmarkedID := renamedID()
		lines = append(lines, "add unmarked: "+run("add", "fx2", "Renamed", "--json"),
			"unmarked identity kept: "+fmt.Sprint(renamedID() == unmarkedID))
		// A different pane process is EndpointLost (observation.rs:63-70): the
		// temporary identity is retired and a new Renamed binds.
		clearMarker()
		if _, err := db.ExecContext(ctx, `UPDATE bindings SET pane_pid=pane_pid+100000`); err != nil {
			t.Fatal(err)
		}
		lostID := renamedID()
		lines = append(lines, "add lost: "+run("add", "fx2", "Renamed", "--json"), "ls lost: "+run("ls", "fx2", "--json"),
			"identities lost: "+identities(), "lost identity replaced: "+fmt.Sprint(renamedID() != lostID),
			"marker lost names Renamed: "+markerNames("Renamed"))
		// The named binding now records a pane the driver cannot snapshot:
		// Unknown evidence, which native reconcile_before_bind refuses.
		if _, err := db.ExecContext(ctx, `UPDATE bindings SET pane_id='fixture_8' WHERE identity_id IN
			(SELECT id FROM identities WHERE canonical_name='renamed' AND retired_at_ms IS NULL)`); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, "add unknown: "+run("add", "fx2", "Renamed", "--json"), "identities unknown: "+identities())
		// GO1-03: fx2's marker still names that binding, which exists (now on
		// fixture_8), so native observe_for_binding refuses to claim it.
		lines = append(lines, "add owned marker: "+run("add", "fx2", "Claimed", "--json"))
		// Its binding row gone, the marker is an orphan (operations.rs:404-414):
		// a plain add replaces it through publish_if with that binding expected.
		if _, err := db.ExecContext(ctx, `DELETE FROM bindings WHERE pane_id='fixture_8'`); err != nil {
			t.Fatal(err)
		}
		// Listing can detach a binding. Keep the database state on either
		// side of ls if the occupied-pane lookup aborts the transcript.
		lines = append(lines, "add orphan: "+run("add", "fx2", "Claimed", "--json"))
		afterAdd := identities()
		lines = append(lines, "ls orphan: "+run("ls", "fx2", "--json"),
			"marker orphan names Claimed: "+markerNames("Claimed"))
		afterList := identities()
		defer func() {
			if t.Failed() {
				calls, err := os.ReadFile(filepath.Join(state, "calls"))
				t.Logf("%s orphan binding after add: %s; after ls: %s\n%s\ndriver calls: %s (read error: %v)",
					tc.flavor, afterAdd, afterList, strings.Join(lines, "\n"), strings.Join(strings.Fields(string(calls)), " "), err)
			}
		}()
		lines = append(lines, externalRefusedSaveRows(t, ctx, db, state, run)...)
		lines = append(lines, externalCosmeticRenameRows(t, ctx, db, state, run)...)

		_ = db.Close()
		results[tc.flavor] = strings.Join(lines, "\n")
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	got := results["go"]
	for _, want := range []string{
		`add fresh: status=0 {"bound":true,"id":"<uuid>","name":"Fresh","pane":"fixture_2","lifetime":"temporary","agentName":{"status":"not_linked"},"session":{"unbound":null}}`,
		`ls: status=0 {"target":"fx2","identity":{"id":"<uuid>","name":"Fresh"`,
		`add other: status=5 {"error":{"code":"PANE_ALREADY_BOUND"`,
		`add auto: status=5 {"error":{"code":"PANE_ALREADY_BOUND"`,
		`mv: status=0 {"renamed":true,"previousName":"Fresh","identity":{"id":"<uuid>","name":"Renamed","canonicalName":"renamed","lifetime":"temporary"},"pane":{"id":"fixture_2","updated":true},"agentName":{"status":"not_linked"}}`,
		"identities: other(retired=true,bound=false),renamed(retired=false,bound=true),renamed(retired=true,bound=false)\n",
		`add unmarked: status=0 {"bound":true,"id":"<uuid>","name":"Renamed","pane":"fixture_2","lifetime":"temporary"`,
		"unmarked identity kept: true",
		`add lost: status=0 {"bound":true,"id":"<uuid>","name":"Renamed","pane":"fixture_2","lifetime":"temporary"`,
		"identities lost: other(retired=true,bound=false),renamed(retired=false,bound=true),renamed(retired=true,bound=false),renamed(retired=true,bound=false)\n",
		"lost identity replaced: true",
		"marker lost names Renamed: true",
		`add unknown: status=1 {"error":{"code":"RECONCILIATION_FAILED"`,
		"identities unknown: other(retired=true,bound=false),renamed(retired=false,bound=true),renamed(retired=true,bound=false),renamed(retired=true,bound=false)\n",
		`add owned marker: status=1 {"error":{"code":"RECONCILIATION_FAILED"`,
		`add orphan: status=0 {"bound":true,"id":"<uuid>","name":"Claimed","pane":"fixture_2","lifetime":"temporary"`,
		`ls orphan: status=0 {"target":"fx2","identity":{"id":"<uuid>","name":"Claimed"`,
		"marker orphan names Claimed: true",
		`add missing: status=3 {"error":{"code":"PANE_NOT_FOUND","message":"Pane target 'fx9' was not found."}}`,
		"marker names Renamed: true",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("Go add of an external target, missing %s:\n%s", want, got)
		}
	}
	// Native abandon_creation (operations.rs:1025): 'add other' and 'add
	// auto' created Other and Renamed before refusing PANE_ALREADY_BOUND and
	// retired them; both arms keep those retired rows.
	if native, ok := results["native"]; ok && native != got {
		t.Fatalf("add external target\nGo:\n%s\nnative:\n%s", got, native)
	}
	t.Logf("go legacy\n%s", results["go-legacy"])
	if native, ok := results["native-legacy"]; ok && native != results["go-legacy"] {
		t.Fatalf("add through a driver without conditionalPublish\nGo:\n%s\nnative:\n%s", results["go-legacy"], native)
	}
}

// Native bind_with_origin commits create_or_resolve before it checks
// destination ownership. A refusal cannot undo promotion of an existing name.
func externalRefusedSaveRows(t *testing.T, ctx context.Context, db *sql.DB, state string, run func(...string) string) []string {
	t.Helper()
	const name, canonical, id = "ExistingTemp", "existingtemp", "55555555-5555-4555-8555-555555555555"
	if _, err := db.ExecContext(ctx, `INSERT INTO identities (id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES (?,?,?,'temporary','1','1')`, id, name, canonical); err != nil {
		t.Fatal(err)
	}
	markerPath := filepath.Join(state, "marker")
	markerBytes := func() string {
		t.Helper()
		data, err := os.ReadFile(markerPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	step := "after orphan listing"
	occupiedBinding := func() string {
		t.Helper()
		var row string
		if err := db.QueryRowContext(ctx, `SELECT json_array(id,identity_id,transport,pane_id,server_id,socket_path,
			server_pid,server_start_time,pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state,
			last_transition,runtime_pid,runtime_start_identity,observed_provider_session_id,
			launch_owner_pid,launch_owner_start_identity,plain_program,runtime_start_refusal)
			FROM bindings WHERE pane_id='fixture_2'`).Scan(&row); err != nil {
			t.Fatalf("%s: read occupied fixture_2 binding: %v", step, err)
		}
		return row
	}
	marker, occupied := markerBytes(), occupiedBinding()
	var rows []string
	for _, tc := range []struct {
		label, target, refusal, lifetime string
		save                             bool
	}{
		{"occupied without save", "fx2", `status=5 {"error":{"code":"PANE_ALREADY_BOUND"`, "temporary", false},
		{"unresolved with save", "fx9", `status=3 {"error":{"code":"PANE_NOT_FOUND"`, "temporary", true},
		{"occupied with save", "fx2", `status=5 {"error":{"code":"PANE_ALREADY_BOUND"`, "saved", true},
	} {
		args := []string{"add", tc.target, name, "--json"}
		if tc.save {
			args = append(args, "--save")
		}
		out := run(args...)
		if !strings.HasPrefix(out, tc.refusal) {
			t.Fatalf("%s: %s, want %s", tc.label, out, tc.refusal)
		}
		var got string
		if err := db.QueryRowContext(ctx, `SELECT json_group_array(json_array(
			i.id,i.lifetime,i.retired_at_ms IS NULL,b.id IS NULL))
			FROM identities i LEFT JOIN bindings b ON b.identity_id=i.id WHERE i.canonical_name=?`,
			canonical).Scan(&got); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`[[%q,%q,1,1]]`, id, tc.lifetime)
		step = tc.label
		if got != want || occupiedBinding() != occupied || markerBytes() != marker {
			t.Fatalf("%s: identity rows %s, want %s; occupied binding and marker must stay exact", tc.label, got, want)
		}
		rows = append(rows, tc.label+": "+out+"; existing identity stays unbound and "+tc.lifetime)
	}
	return rows
}

func externalCosmeticRenameRows(t *testing.T, ctx context.Context, db *sql.DB, state string, run func(...string) string) []string {
	t.Helper()
	markerPath := filepath.Join(state, "marker")
	marker, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatal(err)
	}
	foreign := regexp.MustCompile(`"bindingId":"[^"]+"`).ReplaceAllString(string(marker), `"bindingId":"44444444-4444-4444-8444-444444444444"`)
	current := strings.ReplaceAll(strings.ReplaceAll(string(marker), `"name":"Claimed"`, `"name":"Current"`),
		`"canonicalName":"claimed"`, `"canonicalName":"current"`)
	baseline := "Claimed"
	var rows []string
	for _, tc := range []struct{ name, marker, flag, pane string }{
		{"Current", current, "", `"pane":{"id":"fixture_2","updated":true}`},
		{"Foreign", foreign, "", `"pane":null`},
		{"Missing Marker", "null", "", `"pane":null`},
		{"Unavailable", string(marker), "probe-unavailable", `"pane":null`},
		{"Refused", string(marker), "refuse-publish", `"pane":{"id":"fixture_2","updated":false}`},
	} {
		if err := os.WriteFile(markerPath, []byte(tc.marker), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, "calls"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		flag := filepath.Join(state, tc.flag)
		if tc.flag != "" {
			if err := os.WriteFile(flag, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		out := run("mv", baseline, tc.name, "--json")
		if tc.flag != "" {
			if err := os.Remove(flag); err != nil {
				t.Fatal(err)
			}
		}
		if !strings.HasPrefix(out, "status=0 ") || !strings.Contains(out, tc.pane) {
			t.Fatalf("%s cosmetic rename: %s, want %s", tc.name, out, tc.pane)
		}
		var name string
		if err := db.QueryRowContext(ctx, `SELECT i.name FROM bindings b JOIN identities i ON i.id=b.identity_id WHERE b.pane_id='fixture_2'`).Scan(&name); err != nil ||
			name != tc.name {
			t.Fatalf("%s cosmetic rename changed the bound result: %q, %v", tc.name, name, err)
		}
		data, err := os.ReadFile(markerPath)
		if err != nil || string(data) != tc.marker {
			t.Fatalf("%s cosmetic rename changed marker %q: %v", tc.name, data, err)
		}
		calls, err := os.ReadFile(filepath.Join(state, "calls"))
		if err != nil || strings.Contains(string(calls), "publish\n") != (tc.flag == "refuse-publish") {
			t.Fatalf("%s cosmetic rename publication trace: %q, %v", tc.name, calls, err)
		}
		rows = append(rows, tc.name+": "+out)
		baseline = tc.name
	}
	return rows
}
