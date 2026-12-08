package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// herdrFixtureDriver is a private approved host driver named herdr. Its pane
// is a shell on a private tmux server; snapshot reports the marker the last
// conditional publish stored, and clear removes it.
const herdrFixtureDriver = `#!/bin/sh
set -eu
for op do :; done
d=$(dirname "$0")
request=$(cat)
printf '%s\n' "$op" >> "$d/calls"
case "$op" in
snapshot)
  sed "s|__MARKER__|$(cat "$d/marker")|" "$d/snapshot"
  exit ;;
publish)
  if [ -f "$d/legacy" ]; then
    # CLI-29b1: a driver without conditionalPublish takes no expected
    # binding and publishes unconditionally (native session.rs:675).
    case "$request" in
      *'"expectedBindingId"'*) printf '%s\n' '{"error":{"code":"invalid_request","message":"legacy fixture got an expected binding"}}'; exit ;;
    esac
    printf '%s' "$request" | sed -n 's/.*"marker":\({[^}]*}\).*/\1/p' > "$d/marker"
    test -s "$d/marker"
    printf '%s\n' '{"ok":{}}'
    exit
  fi
  case "$request" in
    *'"expectedBindingId":""'*) ;;
    *) printf '%s\n' '{"error":{"code":"refused","message":"fixture publishes only to an unbound pane"}}'; exit ;;
  esac
  current=$(sed -n 's/.*"bindingId":"\([^"]*\)".*/\1/p' "$d/marker")
  wanted=$(printf '%s' "$request" | sed -n 's/.*"marker":{[^}]*"bindingId":"\([^"]*\)".*/\1/p')
  if [ -n "$current" ] && [ "$current" != "$wanted" ]; then
    printf '%s\n' '{"error":{"code":"refused","message":"fixture pane is bound"}}'
    exit
  fi
  printf '%s' "$request" | sed -n 's/.*"marker":\({[^}]*}\).*/\1/p' > "$d/marker"
  test -s "$d/marker"
  if [ -f "$d/stale-first-publish" ]; then
    rm "$d/stale-first-publish"
    sed 's/"name":"Member"/"name":"Stale"/; s/"canonicalName":"member"/"canonicalName":"stale"/' "$d/marker" > "$d/stale"
    mv "$d/stale" "$d/marker"
  fi
  printf '%s\n' '{"ok":{}}'
  exit ;;
clear)
  printf null > "$d/marker"
  printf '%s\n' '{"ok":{"cleared":true}}'
  exit ;;
name-agent)
  printf '%s' "$request" > "$d/name-agent.request"
  printf '%s\n' '{"ok":{}}'
  exit ;;
esac
cat "$d/$op"
`

// TestRunInHerdrPaneMatchesNative pins native run_observed for a caller in
// an approved herdr pane (CLI-25 slice 2): run --host herdr binds the
// caller's pane through the host's conditional publication, launches the
// agent in the foreground and ends it when the agent exits. The herdr host
// is a fake approved driver over a private tmux pane; no real herdr runs.
func TestRunInHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-hb-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	// "explicit" names --host herdr; "elected" names no host, so native
	// Host::for_caller elects the caller's herdr pane (run_observed).
	// "named" is an elected run on a driver that declares name-agent while
	// the pane reports no agent name: native run_command/agent_name.rs names
	// the agent after admission (first attempt 1 s later), once.
	for _, mode := range []string{"explicit", "elected", "named"} {
		host := map[string]string{"explicit": "--host herdr", "elected": "", "named": ""}[mode]
		marker := map[string]herdrMarkerMode{"explicit": herdrStaleMarker, "elected": herdrPlainMarker, "named": herdrNamingMarker}[mode]
		results := map[string]string{}
		for _, rt := range runtimes {
			results[rt.name] = herdrRunOutcome(t, ctx, rt.executable, rt.rootKey, bin, host, herdrClaudeLaunch, marker)
			t.Logf("%s %s: %s", rt.name, mode, results[rt.name])
		}
		parts := []string{"run=0 ", "during=herdr/herdr-1/Member/running", "marker=Member", "final=herdr/herdr-1/Member/ended"}
		if mode == "named" {
			parts = append(parts, `named={`, `"name":"Member"`, `"paneId":"herdr-1"`, `"bindingId":"<id>"`)
		}
		for _, part := range parts {
			if !strings.Contains(results["go"], part) {
				t.Fatalf("Go run in herdr (%s) = %s; missing %q", mode, results["go"], part)
			}
		}
		if native, ok := results["native"]; ok && native != results["go"] {
			t.Fatalf("run in herdr (%s)\nGo:     %s\nnative: %s", mode, results["go"], native)
		}
	}
}

// herdrLaunch is what the herdr pane runs after 'run [--host] --save --':
// argv is a shell word list; started names the file that proves the
// foreground started (relative to the world, or "claude" for the fake's
// ready file); running is false for a program that ends during startup.
type herdrLaunch struct {
	argv    string
	started string
	running bool
	// env adds pane variables; <world> is the run's private directory.
	env []string
	// steps are files, relative to the world, written in order after the
	// running admission; each waits for its "<step>.done" reply.
	steps []string
	// stop, relative to the world, ends a provider that does not read the
	// pane; empty types "exit".
	stop string
	// session reports the binding's observed provider session after steps.
	session bool
	// replies reports each step's .done reply and the binding state after it.
	replies bool
	// typed steps and stop are typed into the pane by their base name, and
	// each step's reply is the file it names (no .done suffix).
	typed bool
	// prepare readies provider files in the world before the pane starts.
	prepare func(t *testing.T, world, executable string)
	// afterSteps tests the live binding before the provider is told to quit.
	afterSteps func(t *testing.T, root home.Root, world string, callback func(string) string) string
}

var herdrClaudeLaunch = herdrLaunch{argv: "Member claude", started: "claude", running: true}

// TestRunPiInHerdrPaneMatchesNative pins a managed Pi run in an approved
// herdr pane (CLI-25/27): native run_observed binds the caller's pane and
// admits the launched Pi; its callbacks observe the caller through the
// herdr host (for_verified_caller), so a forged-owner start is refused, the
// real startup records the session, and a prompt and its settled turn end
// are answered; every callback's reply and the binding after it are compared.
func TestRunPiInHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-hpi-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "pi"), "../../test/fixtures/fakepi")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	// Each arm's launcher writes its own launch observation variable.
	launch := herdrLaunch{argv: "Member pi", started: "pi/ready", running: true,
		env: []string{"TMT_PI_FIXTURE_DIR=<world>/pi", "TMT_PI_FIXTURE_SCOPE=" + hookLaunchEnv,
			"PI_CODING_AGENT_DIR=<world>/pi-home", "TMT_PI_FIXTURE_TURN=1"},
		steps: []string{"pi/forged", "pi/startup", "pi/prompt", "pi/settled"}, stop: "pi/stop", session: true, replies: true}
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = herdrRunOutcome(t, ctx, rt.executable, rt.rootKey, bin, "", launch, herdrPlainMarker)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	for _, part := range []string{"run=0 ", "during=herdr/herdr-1/Member/running", "marker=Member",
		"final=herdr/herdr-1/Member/ended", "session=11111111-1111-4111-8111-111111111111",
		"| prompt=", "@herdr/herdr-1/Member/running | settled="} {
		if !strings.Contains(results["go"], part) {
			t.Fatalf("Go Pi run in herdr = %s; missing %q", results["go"], part)
		}
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("Pi run in herdr\nGo:     %s\nnative: %s", results["go"], native)
	}
}

// TestRunCodexInHerdrPaneMatchesNative pins a managed Codex run in an
// approved herdr pane (CLI-25/27): native run_observed binds the caller's
// pane and admits the launched Codex with its embedded observers; its
// callbacks observe the caller through the herdr host (for_verified_caller).
// The start, one prompt and its Stop are answered on both arms with the
// binding state after each.
func TestRunCodexInHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-hcx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "codex"), "../../test/fixtures/fakeprovider")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	launch := herdrLaunch{argv: "Member codex", started: "cx/provider-ready", running: true, typed: true, replies: true, session: true,
		env:   []string{"TMT_GO_CODEX_HOOK_FIXTURE=<world>/cx", "CODEX_HOME=<world>/codex-home"},
		steps: []string{"cx/start", "cx/turn-start@1", "cx/turn-stop@1"}, stop: "cx/quit",
		prepare: func(t *testing.T, world, executable string) {
			home := filepath.Join(world, "codex-home")
			if err := os.Mkdir(home, 0o700); err != nil {
				t.Fatal(err)
			}
			installPrivateCodexStop(t, home, executable)
		}}
	results := map[string]string{}
	for _, rt := range runtimes {
		// --no-channel keeps the launch on the embedded observers, as the
		// tmux Codex pairs do.
		results[rt.name] = herdrRunOutcome(t, ctx, rt.executable, rt.rootKey, bin, "--no-channel", launch, herdrPlainMarker)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	for _, part := range []string{"run=0 ", "during=herdr/herdr-1/Member/running", "marker=Member",
		"final=herdr/herdr-1/Member/ended", "session=60000000-0000-4000-8000-000000000001",
		"start=", "| turn-start@1=", "| turn-stop@1="} {
		if !strings.Contains(results["go"], part) {
			t.Fatalf("Go Codex run in herdr = %s; missing %q", results["go"], part)
		}
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("Codex run in herdr\nGo:     %s\nnative: %s", results["go"], native)
	}
}

// TestRunAgyInHerdrPaneMatchesNative pins a managed Antigravity run in an
// approved herdr pane (CLI-25/27): native prepares the launch with no host
// gate (drivers/agy.rs prepare_launch), binds the caller's pane and admits
// the launched Agy; its callbacks observe the caller through the herdr
// host. A forged-scope start, the startup, one prompt and its Stop are
// answered on both arms with the binding state after each.
func TestRunAgyInHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-hag-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "agy"), "../../test/fixtures/fakeprovider")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	// Each arm's launcher writes its own launch observation variable.
	launch := herdrLaunch{argv: "Member agy", started: "ag/provider-ready", running: true, typed: true, replies: true, session: true,
		env: []string{"TMT_GO_AGY_DIGEST_FIXTURE=<world>/ag", "TMT_GO_AGY_MANAGED_SCOPE=" + hookLaunchEnv,
			"ANTIGRAVITY_APP_DATA_DIR=<world>/agy-home"},
		steps: []string{"ag/managed-forged", "ag/startup", "ag/managed-first", "ag/stop-activity-owned"}, stop: "ag/quit",
		afterSteps: func(t *testing.T, root home.Root, _ string, callback func(string) string) string {
			// An activity-only Stop can leave a flusher committing after the
			// callback exits. Use the normal Core writer's bounded SQLite wait
			// on every connection the fixture opens, including for restoration.
			db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=rw&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			write := func(query string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			recorded := herdrDigestRow(t, ctx, db, "SELECT pane_incarnation FROM bindings")
			defer write("UPDATE bindings SET pane_incarnation=?", recorded)
			const activity = "SELECT CAST(json_extract(driver_state,'$.activity.lastActivityMs') AS TEXT) FROM identity_session_preferences"
			write(`UPDATE identity_session_preferences SET driver_state=json_set(driver_state,
				'$.activity.lastActivityMs',1,'$.activity.sinceMs',1)`)
			write("UPDATE bindings SET pane_incarnation='conflicting-pane-start'")
			callback("managed-repeat")
			if got := herdrDigestRow(t, ctx, db, activity); got != "1" {
				t.Fatalf("Agy callback wrote with a conflicting recorded start: %s", got)
			}
			write("UPDATE bindings SET pane_incarnation=NULL")
			callback("managed-repeat")
			if got := herdrDigestRow(t, ctx, db, activity); got == "1" {
				t.Fatal("Agy callback did not write for the verified legacy pane")
			}
			if got := herdrDigestRow(t, ctx, db, "SELECT typeof(pane_incarnation) FROM bindings"); got != "null" {
				t.Fatalf("Agy callback filled the legacy pane start: %s", got)
			}
			return " legacy-pane=admitted,conflict=refused"
		},
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = herdrRunOutcome(t, ctx, rt.executable, rt.rootKey, bin, "--no-channel", launch, herdrPlainMarker)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	for _, part := range []string{"run=0 ", "during=herdr/herdr-1/Member/running", "marker=Member",
		"final=herdr/herdr-1/Member/ended", "session=agy-fixture-session",
		"managed-forged=", "| startup=", "| managed-first=", "| stop-activity-owned="} {
		if !strings.Contains(results["go"], part) {
			t.Fatalf("Go Antigravity run in herdr = %s; missing %q", results["go"], part)
		}
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("Antigravity run in herdr\nGo:     %s\nnative: %s", results["go"], native)
	}
}

func TestAgyBeforeDigestInHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "agy"), "../../test/fixtures/fakeprovider")
	launch := herdrLaunch{argv: "Member agy", started: "ag/provider-ready", running: true, typed: true, session: true,
		env: []string{"TMT_GO_AGY_DIGEST_FIXTURE=<world>/ag", "TMT_GO_AGY_MANAGED_SCOPE=" + hookLaunchEnv,
			"ANTIGRAVITY_APP_DATA_DIR=<world>/agy-home"},
		prepare: func(t *testing.T, world, executable string) { installManagedAgyStopObserver(t, world, executable) },
		steps:   []string{"ag/startup", "ag/managed-first"},
		stop:    "ag/quit",
		afterSteps: func(t *testing.T, root home.Root, world string, callback func(string) string) string {
			return assertAgyExternalBeforeDigest(t, ctx, root, world, callback)
		},
	}
	goRows := herdrRunOutcome(t, ctx, launcher, flavor.EnvHome, bin, "--no-channel", launch, herdrPlainMarker)
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		rows := herdrRunOutcome(t, ctx, native, "TMT_HOME", bin, "--no-channel", launch, herdrPlainMarker)
		if goRows != rows {
			t.Fatalf("Agy BeforeDigest in herdr differs\nGo: %s\nRust: %s", goRows, rows)
		}
	}
}

func assertAgyExternalBeforeDigest(t *testing.T, ctx context.Context, root home.Root, world string, callback func(string) string) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	worker := core.IdentityID(herdrDigestRow(t, ctx, db, "SELECT identity_id FROM bindings"))
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// The snapshot reader stays read-only throughout the callback assertions.
	// Seed the private database through a separate writable connection.
	seed, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	seed.SetMaxOpenConns(1)
	if _, err := seed.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		t.Fatal(err)
	}
	seedPrivateDigestItem(t, ctx, store, seed, worker)
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	row := func(query string) string { return herdrDigestRow(t, ctx, db, query) }
	binding := func() string {
		return row(`SELECT json_array(runtime_state,last_transition,observed_provider_session_id,
			runtime_pid,runtime_start_identity,launch_owner_pid,launch_owner_start_identity)
			FROM bindings`)
	}
	// Decode the aggregate's text as JSON before embedding it: crossing
	// the scalar subquery can discard SQLite's JSON subtype.
	const capture = `SELECT json_array(
		json((SELECT json_group_array(text) FROM recent_responses)),
		(SELECT count(*) FROM hook_capture_receipts WHERE outcome='committed'),
		(SELECT count(*) FROM focus_checklists),
		(SELECT count(*) FROM focus_items WHERE checklist_id IS NULL),
		(SELECT count(*) FROM capture_batches WHERE closed_ms IS NULL))`
	before := binding()
	const ready = `[[],0,0,1,1]`
	if got := row(capture); got != ready {
		t.Fatalf("external Digest seed = %s, want %s", got, ready)
	}
	check := func(stage, expected string) string {
		t.Helper()
		out := callback(stage)
		waitPrivateHookCaptures(t, ctx, root)
		got := row(capture)
		if out != "{}" || binding() != before || got != expected {
			t.Fatalf("external BeforeDigest %s: output=%q, binding=%s (before %s), capture=%s (want %s)",
				stage, out, binding(), before, got, expected)
		}
		return got
	}
	check("digest-external-wrong-session", ready)
	const exact = "digest-continue-discovered"
	registry := filepath.Join(root.Dir, "drivers.json")
	if err := os.Rename(registry, registry+".private"); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if err := os.Rename(registry+".private", registry); err != nil {
				t.Fatal(err)
			}
		}()
		check(exact, ready)
	}()
	marker := filepath.Join(world, "marker")
	saved, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if err := os.WriteFile(marker, saved, 0600); err != nil {
				t.Fatal(err)
			}
		}()
		if err := os.WriteFile(marker, []byte("null"), 0600); err != nil {
			t.Fatal(err)
		}
		check(exact, ready)
	}()
	return " beforeDigest=" + check(exact, `[["digest final evidence"],1,0,1,1]`)
}

func herdrDigestRow(t *testing.T, ctx context.Context, db *sql.DB, query string) string {
	t.Helper()
	var row string
	if err := db.QueryRowContext(ctx, query).Scan(&row); err != nil {
		t.Fatal(err)
	}
	return row
}

// TestRunPlainProgramInHerdrPaneMatchesNative pins native run_observed for a
// plain program in an approved herdr pane (CLI-25 L1): the same bind and
// foreground as an agent, with a plain admission (run.rs). A long-lived
// program runs until it reads a line; one that exits during startup keeps
// its status and ends the binding.
func TestRunPlainProgramInHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-hp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	for _, row := range []struct {
		name   string
		launch herdrLaunch
		want   []string
	}{
		{"long-lived", herdrLaunch{argv: `Shell sh -c 'printf x > started; read line'`, started: "started", running: true},
			[]string{"run=0 ", "during=herdr/herdr-1/Shell/running", "marker=Shell", "final=herdr/herdr-1/Shell/ended"}},
		{"startup exit", herdrLaunch{argv: `Quick sh -c 'printf x > started; exit 7'`, started: "started"},
			[]string{"run=7 ", "marker=Quick"}},
	} {
		results := map[string]string{}
		for _, rt := range runtimes {
			results[rt.name] = herdrRunOutcome(t, ctx, rt.executable, rt.rootKey, bin, "--host herdr", row.launch, herdrPlainMarker)
			t.Logf("%s %s: %s", rt.name, row.name, results[rt.name])
		}
		for _, part := range row.want {
			if !strings.Contains(results["go"], part) {
				t.Fatalf("Go plain run in herdr (%s) = %s; missing %q", row.name, results["go"], part)
			}
		}
		if native, ok := results["native"]; ok && native != results["go"] {
			t.Fatalf("plain run in herdr (%s)\nGo:     %s\nnative: %s", row.name, results["go"], native)
		}
	}
}

// herdrMarkerMode is how the fixture herdr host treats the run's marker and
// naming: plain declares no name-agent; stale declares it, leaves the first
// publish stale and reports an agent name; naming declares it and reports
// none, so the run names the agent.
type herdrMarkerMode uint8

const (
	herdrPlainMarker herdrMarkerMode = iota
	herdrStaleMarker
	herdrNamingMarker
)

func herdrRunOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, host string, launch herdrLaunch, mode herdrMarkerMode) string {
	t.Helper()
	staleMarker := mode == herdrStaleMarker
	world, err := os.MkdirTemp("/tmp", "g2-hr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
	if dir := filepath.Dir(launch.started); dir != "." {
		if err := os.MkdirAll(filepath.Join(world, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	claudeDir := filepath.Join(world, "claude-fixture")
	if err := os.Mkdir(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := home.Resolve(func(key string) (string, bool) {
		if key == flavor.EnvHome {
			return filepath.Join(world, "state"), true
		}
		return "", false
	}, filepath.Join(world, "home"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(world, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(world, name))
		return err == nil
	}
	// diagnose explains a failed wait: the pane's screen and the driver's
	// calls and files.
	diagnose := func() string { return "" }
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		wait, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		for !ok() {
			select {
			case <-wait.Done():
				t.Fatalf("%s %s never happened\n%s", filepath.Base(executable), what, diagnose())
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	// No inherited herdr or tmux caller reaches the fixture's commands.
	env := clitest.RequireEnvironment(t, invoke.OverlayEnv(tmuxtest.GuardEnv(), []string{
		"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
		rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir,
		"PATH=" + bin + ":" + clitest.ToolPath, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=", "TMT_EXECUTABLE=" + executable,
		"HERDR_PANE_ID=", "HERDR_SOCKET_PATH=", "HERDR_ENV=",
		"TMT_FAKE_CLAUDE=" + claudeDir, "CLAUDE_CONFIG_DIR=" + filepath.Join(world, "claude-config"),
	}))
	if launch.prepare != nil {
		launch.prepare(t, world, executable)
	}
	driver := filepath.Join(world, "tmt-driver-herdr")
	if err := os.WriteFile(driver, []byte(herdrFixtureDriver), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile("capabilities", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`)
	writeFile("marker", "null")
	if staleMarker {
		writeFile("stale-first-publish", "")
	}
	if mode != herdrPlainMarker {
		capabilities, err := os.ReadFile(filepath.Join(world, "capabilities"))
		if err != nil {
			t.Fatal(err)
		}
		writeFile("capabilities", strings.Replace(string(capabilities), `"publish","clear"]`, `"publish","clear","name-agent"]`, 1))
	}
	installed, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Args: []string{"driver", "install", driver, "--yes"},
		Env: env, Dir: world, Timeout: 10 * time.Second, MaxOut: 4096})
	if err != nil || installed.ExitCode != 0 {
		t.Fatalf("install private herdr driver: %+v, %v", installed, err)
	}

	// The herdr pane: a shell that waits for the fixture, then runs the
	// launch in the foreground with no tmux caller, and keeps its status.
	server := tmuxtest.Start(t)
	script := `while [ ! -f go ]; do sleep 0.05; done
eval "set -- \"\$1\" \"\$2\" $3"
exe=$1 host=$2
shift 2
env -u TMUX -u TMUX_PANE FIXTURE_HERDR_PANE=herdr-1 "$exe" run $host --save -- "$@"
printf '%s' "$?" > status.tmp && /bin/mv status.tmp status
while [ ! -f done ]; do sleep 0.05; done`
	window := []string{"new-window", "-d", "-t", "=t:", "-c", world, "-P", "-F", "#{pane_id}",
		"env", "-i", "PATH=" + bin + ":" + clitest.ToolPath, "HOME=" + filepath.Join(world, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(world, "config"), rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir,
		"TMT_EXECUTABLE=" + executable, "TMT_FAKE_CLAUDE=" + claudeDir, "CLAUDE_CONFIG_DIR=" + filepath.Join(world, "claude-config")}
	for _, assignment := range launch.env {
		window = append(window, strings.ReplaceAll(assignment, "<world>", world))
	}
	pane := strings.TrimSpace(server.Run(append(window, "/bin/sh", "-c", script, "herdr-pane", executable, host, launch.argv)...))
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(world, "done"), nil, 0o600)
		if !exists("status") {
			server.Run("send-keys", "-t", pane, "-l", "exit")
			server.Run("send-keys", "-t", pane, "Enter")
		}
	})
	var shellPID int
	if _, err := fmt.Sscan(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}")), &shellPID); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(world, "herdr.sock")
	writeFile("caller", fmt.Sprintf(`{"ok":{"pane":{"id":"herdr-1","socket":%q,"shellPid":%d}}}`, socket, shellPID))
	writeFile("server", fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}`, socket, os.Getpid()))
	// With name-agent declared (the stale mode), native run.rs starts its
	// agent naming after admission, first due 1 s later. The pane already
	// reports an agent name, so on both runtimes every naming probe ends the
	// naming without a name-agent call (agent_name.rs: an agent with any
	// name keeps it), however long the run lasts.
	agentName := "null"
	if staleMarker {
		agentName = `"Member"`
	}
	writeFile("snapshot", fmt.Sprintf(`{"ok":{"panes":[{"id":"herdr-1","panePid":%d,"command":"sh","target":"h1","cwd":null,"agentName":%s,"suggestedName":null,"marker":__MARKER__}]}}`, shellPID, agentName))
	diagnose = func() string {
		var b strings.Builder
		b.WriteString("pane:\n" + server.Run("capture-pane", "-p", "-J", "-t", pane, "-S", "-60"))
		for _, name := range []string{"calls", "marker", "status"} {
			data, err := os.ReadFile(filepath.Join(world, name))
			fmt.Fprintf(&b, "\n%s: %q %v", name, data, err)
		}
		fmt.Fprintf(&b, "\nbinding: %s", herdrBindingRow(t, ctx, root))
		return b.String()
	}
	writeFile("go", "")

	started := filepath.Join(world, launch.started)
	if launch.started == "claude" {
		started = filepath.Join(claudeDir, "ready")
	}
	waitFor("foreground start", func() bool { _, err := os.Stat(started); return err == nil })
	name := strings.Fields(launch.argv)[0]
	during := "-"
	if launch.running {
		// The foreground reports it started; the launcher admits it only
		// after it observes that foreground (native run_observed polls the
		// same way), so wait for the admission instead of sampling.
		running := "herdr/herdr-1/" + name + "/running"
		waitFor("running admission", func() bool { return herdrBindingRow(t, ctx, root) == running })
		during = herdrBindingRow(t, ctx, root)
	}
	marker, _ := os.ReadFile(filepath.Join(world, "marker"))
	if staleMarker {
		data, err := os.ReadFile(filepath.Join(world, "calls"))
		if err != nil {
			t.Fatal(err)
		}
		calls := strings.Fields(string(data))
		publishes := 0
		for _, call := range calls {
			if call == "publish" {
				publishes++
			}
			if call == "name-agent" {
				t.Fatalf("foreground run named the agent: %v", calls)
			}
		}
		// We sample after the fake starts. The first publish leaves an
		// owned stale name and only pre-spawn cosmetics can repair it.
		if publishes != 2 || !strings.Contains(string(marker), `"name":"Member"`) {
			t.Fatalf("foreground marker refresh: %q, calls %v", marker, calls)
		}
	}

	markerName := "none"
	if strings.Contains(string(marker), `"name":"`+name+`"`) {
		markerName = name
	}
	var replies []string
	typeLine := func(line string) {
		server.Run("send-keys", "-t", pane, "-l", line)
		server.Run("send-keys", "-t", pane, "Enter")
	}
	for _, step := range launch.steps {
		reply := step + ".done"
		if launch.typed {
			reply = step
			typeLine(filepath.Base(step))
		} else {
			writeFile(step, "")
		}
		waitFor(step+" reply", func() bool { return exists(reply) })
		if launch.replies {
			data, err := os.ReadFile(filepath.Join(world, reply))
			if err != nil {
				t.Fatal(err)
			}
			replies = append(replies, filepath.Base(step)+"="+strings.TrimSpace(string(data))+"@"+herdrBindingRow(t, ctx, root))
		}
	}
	var extra string
	if launch.afterSteps != nil {
		extra = launch.afterSteps(t, root, world, func(stage string) string {
			t.Helper()
			reply := filepath.Join(world, filepath.Dir(launch.started), stage)
			if err := os.Remove(reply); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			typeLine(stage)
			waitFor(stage+" reply", func() bool { _, err := os.Stat(reply); return err == nil })
			data, err := os.ReadFile(reply)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		})
	}
	session := ""
	if launch.session {
		session = " session=" + herdrObservedSession(t, ctx, root)
	}
	if len(replies) != 0 {
		// Per-run identity, binding and private paths differ between arms.
		text := strings.ReplaceAll(strings.Join(replies, " | "), world, "<world>")
		session += " replies=" + regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`).
			ReplaceAllStringFunc(text, func(id string) string {
				if id == "11111111-1111-4111-8111-111111111111" || strings.HasPrefix(id, "60000000-0000-4000-8000-") {
					return id
				}
				return "<id>"
			})
	}
	named := ""
	if mode == herdrNamingMarker {
		// The request bytes as sent (native serde order, deadlineMs first);
		// only the run's private socket, binding and pane process are
		// normalized.
		waitFor("agent naming", func() bool { return exists("name-agent.request") })
		data, err := os.ReadFile(filepath.Join(world, "name-agent.request"))
		if err != nil {
			t.Fatal(err)
		}
		request := regexp.MustCompile(`"panePid":[0-9]+`).ReplaceAllString(strings.ReplaceAll(string(data), world, "<world>"), `"panePid":"<pid>"`)
		named = " named=" + regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`).ReplaceAllString(request, "<id>")
	}
	if launch.stop != "" && launch.typed {
		typeLine(filepath.Base(launch.stop))
	} else if launch.stop != "" {
		writeFile(launch.stop, "")
	} else if launch.running {
		server.Run("send-keys", "-t", pane, "-l", "exit")
		server.Run("send-keys", "-t", pane, "Enter")
	}
	waitFor("run exit", func() bool { return exists("status") })
	status, err := os.ReadFile(filepath.Join(world, "status"))
	if err != nil {
		t.Fatal(err)
	}
	return "run=" + string(status) + " during=" + during + " marker=" + markerName + " final=" + herdrBindingRow(t, ctx, root) + session + named + extra
}

// herdrObservedSession is the binding's observed provider session.
func herdrObservedSession(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var session sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT observed_provider_session_id FROM bindings`).Scan(&session); err != nil {
		return "none"
	}
	return session.String
}

func herdrBindingRow(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var transport, pane, name string
	var state sql.NullString
	err = db.QueryRowContext(ctx, `SELECT b.transport, b.pane_id, i.name, b.runtime_state FROM bindings b
		JOIN identities i ON i.id = b.identity_id`).Scan(&transport, &pane, &name, &state)
	if err != nil {
		return "none"
	}
	return transport + "/" + pane + "/" + name + "/" + state.String
}

// TestRunHostTmuxFromHerdrPaneMatchesNative pins native run_command.rs
// run_observed: when Host::for_caller elects the caller's herdr pane, an
// explicit --host tmux is not the caller's host, so the launch is refused
// after settings admission, with nothing recorded. The caller is a shell
// whose own PID the fake herdr driver reports as the pane's shell, so the
// ancestry is real without a terminal; no tmux runs.
func TestRunHostTmuxFromHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-ht-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	results := map[string]string{}
	for _, rt := range []struct{ name, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if rt.executable == "" || (rt.name == "native" && !flavor.NativeCompatible) {
			continue
		}
		// No socket is opened, so the world may live in the test's temp root.
		world := t.TempDir()
		root := storagetest.Seed(t, filepath.Join(world, "state"))
		write := func(name, body string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(world, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		socket := filepath.Join(world, "herdr.sock")
		write("capabilities", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`)
		write("marker", "null")
		write("server", fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}`, socket, os.Getpid()))
		driver := filepath.Join(world, "tmt-driver-herdr")
		if err := os.WriteFile(driver, []byte(herdrFixtureDriver), 0o700); err != nil {
			t.Fatal(err)
		}
		env := clitest.RequireEnvironment(t, invoke.OverlayEnv(tmuxtest.GuardEnv(), []string{
			"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
			rt.rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir,
			"PATH=" + bin + ":" + clitest.ToolPath, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=",
			"HERDR_PANE_ID=", "HERDR_SOCKET_PATH=", "HERDR_ENV=",
		}))
		installed, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: rt.executable, Args: []string{"driver", "install", driver, "--yes"},
			Env: env, Dir: world, Timeout: 10 * time.Second, MaxOut: 4096})
		if err != nil || installed.ExitCode != 0 {
			t.Fatalf("%s install private herdr driver: %+v, %v", rt.name, installed, err)
		}
		// The shell records itself as the herdr pane's shell, then runs the
		// launch as its child.
		script := `printf '{"ok":{"pane":{"id":"herdr-1","socket":"%s","shellPid":%d}}}' "$2" "$$" > "$3/caller"
printf '{"ok":{"panes":[{"id":"herdr-1","panePid":%d,"command":"sh","target":"h1","cwd":null,"agentName":null,"suggestedName":null,"marker":__MARKER__}]}}' "$$" > "$3/snapshot"
FIXTURE_HERDR_PANE=herdr-1 "$1" run --host tmux --save -- Member claude
printf '%s' "$?" > "$3/status"`
		ran, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", script, "caller", rt.executable, socket, world},
			Env: env, Dir: world, Timeout: 30 * time.Second, MaxOut: 8192})
		if err != nil {
			t.Fatalf("%s run: %v", rt.name, err)
		}
		status, _ := os.ReadFile(filepath.Join(world, "status"))
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		var identities int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM identities`).Scan(&identities); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		stderr := strings.ReplaceAll(strings.TrimSpace(string(ran.Stderr)), filepath.Base(rt.executable), "<tmt>")
		results[rt.name] = fmt.Sprintf("status=%s identities=%d stdout=%s stderr=%s", status, identities,
			strings.TrimSpace(string(ran.Stdout)), stderr)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	want := "status=3 identities=0 stdout= stderr=error: The caller is not in the requested tmux host; no member was launched and no fallback was used\n" +
		"hint: Run the same command in a pane of the requested host, or select the built-in host"
	if results["go"] != want {
		t.Fatalf("Go --host tmux from herdr = %s\nwant %s", results["go"], want)
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("--host tmux from herdr\nGo:     %s\nnative: %s", results["go"], native)
	}
}
