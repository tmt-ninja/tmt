//go:build darwin || linux

package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// CLI-14: check reads a pane on an approved external host like native
// check_command.rs: a name bound there (target.rs resolve_identity) and a
// target in the host's syntax (target.rs resolve, pane branch) are captured
// through the driver's `capture` (Host::capture), and a refused capture reads
// as native capture_failure. Go and native run against the same fixture
// driver; plain sleepers stand in for the host server and panes, no tmux.
// binding list of the same targets (GO1-03) reports native's Report::Pane:
// the pane observation with only the host as its location, and the
// identity only for an active binding.
func TestExternalHostPaneReadsMatchNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	// The private Unix channel socket must fit on both supported OSes.
	t.Setenv("TMPDIR", "/tmp")
	world, err := os.MkdirTemp("/tmp", "g1-check-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	sleeper := func() runtime.Incarnation {
		t.Helper()
		// A plain stand-in process for the host server and panes, not a tmt binary.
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
		identityID = "9cb70dcb-d0ec-45aa-af4c-333177c98943"
		bindingID  = "c094d147-ccf4-40df-b8b6-32a0d28a9ab1"
		serverID   = "f1f1f1f1-0000-4000-8000-000000000004"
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
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot","capture","input","prompt"],"paneId":{"prefix":"fixture_"},"target":"fx{n}","launch":["fixture-open","{session}","{command}"]}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":"%s","pid":%d,"startTime":"driver-supplied"}}}' ;;
resolve-target)
  case "$request" in
  *'"fx1"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_1"}}' ;;
  *'"fx2"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_2"}}' ;;
  *'"fx3"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_3"}}' ;;
  *'"fx4"'*) printf '%%s\n' '{"ok":{"paneId":"fixture_4"}}' ;;
  *) printf '%%s\n' '{"error":{"code":"not_found","message":"no such pane"}}' ;;
  esac ;;
snapshot)
  case "$request" in
  *'"panes":["fixture_2"]'*) printf '%%s\n' '{"ok":{"panes":[{"id":"fixture_2","target":"fx2","cwd":"/fixture/work","command":"sh","panePid":%d,"suggestedName":null,"marker":null}]}}' ;;
  *'"panes":["fixture_3"]'*) printf '%%s\n' '{"ok":{"panes":[{"id":"fixture_3","target":"fx3","cwd":null,"command":"sh","panePid":%[4]d,"suggestedName":null,"marker":null}]}}' ;;
  *'"panes":["fixture_4"]'*) printf '%%s\n' '{"ok":{"panes":[{"id":"fixture_4","target":"fx4","cwd":null,"command":"sh","panePid":%[4]d,"suggestedName":null,"marker":null}]}}' ;;
  *) printf '%%s\n' '{"ok":{"panes":[{"id":"%s","target":"fx1","cwd":null,"command":"claude","panePid":%d,"suggestedName":null,"marker":%s}]}}' ;;
  esac ;;
capture)
  case "$request" in
  *'"paneId":"fixture_3"'*) printf '%%s\n' '{"error":{"code":"failed","message":"fixture capture failed"}}' ;;
  *'"paneId":"fixture_4"'*) kill -TERM $$ ;;
  *'"paneId":"fixture_1"'*'"lines":7'*|*'"lines":7'*'"paneId":"fixture_1"'*) printf '%%s\n' '{"ok":{"text":"worker screen line"}}' ;;
  *'"paneId":"fixture_2"'*'"lines":7'*|*'"lines":7'*'"paneId":"fixture_2"'*) printf '%%s\n' '{"ok":{"text":"open pane line"}}' ;;
  *) printf '%%s\n' '{"error":{"code":"bad_request","message":"unexpected capture"}}' ;;
  esac ;;
prompt|input) printf '%%s %%s\n' "$3" "$request" >> "$FIXTURE_TRACE"; printf '%%s\n' '{"ok":{}}' ;;
*) exit 93 ;;
esac
`, socket, server.PID, open.PID, refusing.PID, paneID, pane.PID, marker)
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	results := map[string]string{}
	for _, tc := range []struct {
		flavor, executable, rootKey string
		mode                        string
	}{
		{"go", launcher, flavor.EnvHome, "plain"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "plain"},
		{"go", launcher, flavor.EnvHome, "idle"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "idle"},
		{"go", launcher, flavor.EnvHome, "fallback"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "fallback"},
		{"go", launcher, flavor.EnvHome, "ended"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "ended"},
		{"go", launcher, flavor.EnvHome, "ownerless"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "ownerless"},
		{"go", launcher, flavor.EnvHome, "saved"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "saved"},
		{"go", launcher, flavor.EnvHome, "claude"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "claude"},
		{"go", launcher, flavor.EnvHome, "codex"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "codex"},
		{"go", launcher, flavor.EnvHome, "pi"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "pi"},
		{"go", launcher, flavor.EnvHome, "remembered-pi"},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "remembered-pi"},
	} {
		if tc.executable == "" || (tc.flavor == "native" && !flavor.NativeCompatible) {
			continue
		}
		private := filepath.Join(world, tc.flavor+"-"+tc.mode)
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
			VALUES(?2,?1,'fixture',?3,?4,?5,?6,?7,?8,?9,'1','1','unknown');
			INSERT INTO host_servers(server_id,host,socket_path,server_pid,server_start_time,first_seen_at_ms)
			VALUES(?4,'fixture',?5,?6,?7,1)`,
			identityID, bindingID, paneID, serverID, socket, server.PID, server.Start, pane.PID, pane.Start); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		trace := filepath.Join(private, "driver-input")
		run := func(args ...string) string {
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
			return fmt.Sprintf("status=%d %s", status, strings.TrimSpace(string(out)))
		}
		if out := run("driver", "install", driver, "--yes", "--json"); !strings.HasPrefix(out, "status=0 ") {
			t.Fatalf("%s driver install: %s", tc.flavor, out)
		}
		if tc.mode == "idle" || tc.mode == "fallback" || tc.mode == "ended" || tc.mode == "ownerless" || tc.mode == "saved" {
			verifyNamedNonTmuxIdleCheck(t, ctx, root, identityID, pane, server, tc.flavor, tc.mode, func(captureOnly bool) {
				args := []string{"check", "Worker", "--lines", "7", "--json"}
				if captureOnly {
					args = append(args, "--capture-only")
				}
				want := `status=0 {"target":"Worker","pane":"fixture_1","lines":7,"output":"worker screen line","identity":{"name":"Worker","canonicalName":"worker"}}`
				if got := run(args...); got != want {
					t.Fatalf("%s idle check %v: %s, want %s", tc.flavor, args, got, want)
				}
			}, func(message string) (int, error) {
				data, err := os.ReadFile(trace)
				if os.IsNotExist(err) {
					return 0, nil
				}
				return strings.Count(string(data), message), err
			})
			continue
		}
		if tc.mode != "plain" {
			verifyNamedExternalDigestChannel(t, ctx, root, core.Binding{
				ID: bindingID, IdentityID: identityID, PaneID: paneID, PanePID: uint64(pane.PID),
				Server: core.ServerEvidence{Host: "fixture", ID: serverID, Socket: socket, PID: uint64(server.PID), StartTime: server.Start},
			}, pane, server, tc.mode, trace, run)
			continue
		}

		var lines []string
		for _, target := range []string{"Worker", "fx1", "fx2", "fx3", "fx4", "fx9"} {
			lines = append(lines, target+": "+run("check", target, "--lines", "7", "--capture-only", "--json"))
		}
		// Without --capture-only a named member may flush held Digest work
		// first; none is held here, so the capture is the same.
		lines = append(lines, "plain Worker: "+run("check", "Worker", "--lines", "7", "--json"))
		for _, target := range []string{"fx1", "fx2", "fx9"} {
			lines = append(lines, "ls "+target+": "+run("ls", target, "--json"))
		}
		// CLI-14: a pinned capture (native target.rs resolve_capture).
		for _, name := range []string{"Worker", "Other"} {
			lines = append(lines, "pinned "+name+": "+run("check", identityID, "--expect-name", name, "--lines", "7", "--capture-only", "--json"))
		}
		// Native list_presence probes the external server once for all its
		// bindings (ExternalDriver::probe), for a name and for the full list.
		lines = append(lines, "ls Worker: "+run("ls", "Worker", "--json"), "ls: "+run("ls", "--json"))
		lines = append(lines, checkExternalDigestRows(t, ctx, root, identityID, trace, run)...)
		results[tc.flavor] = strings.Join(lines, "\n")
		t.Logf("%s\n%s", tc.flavor, results[tc.flavor])
	}
	got := results["go"]
	for _, want := range []string{
		`"presence":"active","pane":{"id":"fixture_1","command":"claude","target":"fx1","location":{"host":"fixture"}}`,
		`"address":"fixture:fx1","driver":"fixture"`,
		`pinned Worker: status=0 {"target":"` + identityID + `","pane":"fixture_1","lines":7,"output":"worker screen line","identity":{"name":"Worker","canonicalName":"worker"}}`,
		`pinned Other: status=5 {"error":{"code":"IDENTITY_CHANGED","message":"The identity ` + identityID + ` is now named 'Worker', not 'Other'."}}`,
		"digest held: [] calls=0 message=0",
		"digest after: [delivered summary=false] calls=1 message=1",
		`Worker: status=0 {"target":"Worker","pane":"fixture_1","lines":7,"output":"worker screen line","identity":{"name":"Worker","canonicalName":"worker"}}`,
		`fx1: status=0 {"target":"fx1","pane":"fixture_1","lines":7,"output":"worker screen line","identity":{"name":"Worker","canonicalName":"worker"}}`,
		`fx2: status=0 {"target":"fx2","pane":"fixture_2","lines":7,"output":"open pane line"}`,
		`fx3: status=1 {"error":{"code":"ERROR","message":"Failed to capture pane fixture_3 on host fixture: the fixture driver answered failed: fixture capture failed"}}`,
		`plain Worker: status=0 {"target":"Worker","pane":"fixture_1","lines":7,"output":"worker screen line","identity":{"name":"Worker","canonicalName":"worker"}}`,
		`ls fx1: status=0 {"target":"fx1","identity":{"id":"` + identityID + `","name":"Worker","canonicalName":"worker","lifetime":"saved"},"pane":{"id":"fixture_1","command":"claude","target":"fx1","location":{"host":"fixture"}}}`,
		`ls fx2: status=0 {"target":"fx2","identity":null,"pane":{"id":"fixture_2","command":"sh","target":"fx2","cwd":"/fixture/work","location":{"host":"fixture"}}}`,
		`ls fx9: status=3 {"error":{"code":"PANE_NOT_FOUND","message":"Pane target 'fx9' was not found."}}`,
		`fx9: status=3 {"error":{"code":"PANE_NOT_FOUND","message":"Pane target 'fx9' was not found."}}`,
		`fx4: status=1 {"error":{"code":"ERROR","message":"Failed to capture pane fixture_4 on host fixture: Driver fixture: External command failed: Exit { code: None, signal: Some(15) }"}}`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("Go check of an external pane, missing %s:\n%s", want, got)
		}
	}
	if native, ok := results["native"]; ok && native != got {
		t.Fatalf("check external pane\nGo:\n%s\nnative:\n%s", got, native)
	}
}

// checkExternalDigestRows holds one due Digest item for the unmanaged
// Worker and pairs native check_command.rs digest::flush_idle on the
// external host: a capture-only check leaves it held, and an ordinary check
// delivers the full checklist once through the driver before capture.
func checkExternalDigestRows(t *testing.T, ctx context.Context, root home.Root, identityID, trace string,
	run func(...string) string,
) []string {
	t.Helper()
	const message = "exact retained external check prompt"
	store, _ := seedHeldCheckDigest(t, ctx, root, identityID, message)
	worker := core.IdentityID(identityID)
	history := func() string {
		t.Helper()
		page, err := store.ReadHistory(ctx, core.DigestChecklistQuery{IdentityID: worker, NowMs: uint64(time.Now().UnixMilli()), Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		var outcomes []string
		for _, checklist := range page.Checklists {
			outcomes = append(outcomes, fmt.Sprintf("%s summary=%v", checklist.Outcome, checklist.Summary != nil))
		}
		return fmt.Sprintf("%v", outcomes)
	}
	inputs := func() string {
		data, _ := os.ReadFile(trace)
		return fmt.Sprintf("calls=%d message=%d", strings.Count(string(data), "\n"), strings.Count(string(data), message))
	}
	rows := []string{"digest capture-only: " + run("check", "Worker", "--lines", "7", "--capture-only", "--json")}
	rows = append(rows, "digest held: "+history()+" "+inputs())
	for i := range 2 {
		rows = append(rows, fmt.Sprintf("digest check %d: %s", i+1, run("check", "Worker", "--lines", "7", "--json")))
	}
	return append(rows, "digest after: "+history()+" "+inputs())
}

// seedHeldCheckDigest retains a due wake while unbound, then restores the exact
// endpoint before any public check command opens the database.
func seedHeldCheckDigest(t *testing.T, ctx context.Context, root home.Root, identityID, message string) (*storage.Storage, *sql.DB) {
	t.Helper()
	if err := os.WriteFile(root.Config, []byte(`{"defaults":{"pasteEnterDelayMs":0}}`), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	_, _, sender := requestIdentitiesFixture()
	now := uint64(time.Now().UnixMilli())
	worker := core.IdentityID(identityID)
	if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(*sender, now) }); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WritePolicy(ctx, core.DigestPolicyWrite{
		IdentityID: worker, OwnerID: sender.ID, SetterID: sender.ID, NowMs: now, UntilMs: now + 60_000,
	}); err != nil {
		t.Fatal(err)
	}
	// As in the tmux pair, the item is retained while Worker is unbound;
	// the identical binding row is then restored.
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `CREATE TEMP TABLE kept AS SELECT * FROM bindings WHERE identity_id=?1;
		DELETE FROM bindings WHERE identity_id=?1`, identityID); err != nil {
		t.Fatal(err)
	}
	held, err := storage.NewRequestService(store, wallClock{}).Enqueue(ctx, core.PrepareRequest{
		RequestID: "req_b25b4e8d-d3bb-4d7b-ba23-b01ffc8a083f", AttemptID: "a_req_b25b4e8d-d3bb-4d7b-ba23-b01ffc8a083f",
		Kind: core.RequestKindRequest, Origin: core.RequestOriginAutomation,
		Originator: core.Originator{Kind: core.OriginatorUnknown}, Recipient: &worker,
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &worker}, Message: message,
		ExpiresAtMs: now + 120_000, RetentionDays: 1,
		DeliveryPolicy: &core.RequestDeliveryPolicy{Kind: core.DigestKindReview, Mode: core.RequestDeliveryRequest, Automatic: true},
	})
	if err != nil || held.DigestUntilMs == nil {
		t.Fatalf("retained request: %+v %v", held, err)
	}
	if due, err := store.MarkDue(ctx, core.DigestDueQuery{IdentityID: worker, NowMs: now}); err != nil || due.HeldCount != 1 {
		t.Fatalf("mark due: %+v %v", due, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO bindings SELECT * FROM kept; DROP TABLE kept`); err != nil {
		t.Fatal(err)
	}
	return store, db
}

const checkIdleSession = "fa124b44-ab37-4ba9-afde-3efab8eb32af"
const checkCodexCapability = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func seedCheckIdleActivity(t *testing.T, ctx context.Context, db *sql.DB, identityID, driver string, child, owner runtime.Incarnation) {
	t.Helper()
	const session = checkIdleSession
	edit := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	edit(`UPDATE bindings SET runtime_state='running',observed_provider_session_id=?2,
		runtime_pid=?3,runtime_start_identity=?4,launch_owner_pid=?5,launch_owner_start_identity=?6
		WHERE identity_id=?1`, identityID, session, child.PID, child.Start, owner.PID, owner.Start)
	edit(`INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
		VALUES (?1,'agy',?6,'default',?2,3,json_object('activity',
			json_object('session',?2,'pid',?3,'start',?4,'state','idle','turn',NULL,'sinceMs',?5,'lastActivityMs',?5)))
		ON CONFLICT(identity_id) DO UPDATE SET preferred_harness=excluded.preferred_harness,
			remembered_harness=excluded.remembered_harness,runtime_mode=excluded.runtime_mode,
			provider_session_id=excluded.provider_session_id,driver_state_version=excluded.driver_state_version,
			driver_state=excluded.driver_state,stale_at_ms=NULL,resume_pending_at_ms=NULL`,
		identityID, session, child.PID, child.Start, hookNowMs(), driver)
}

func verifyNamedNonTmuxIdleCheck(t *testing.T, ctx context.Context, root home.Root, identityID string,
	child, owner runtime.Incarnation, engine, mode string, check func(captureOnly bool), countInput func(string) (int, error),
) {
	t.Helper()
	const marker = "exact retained idle check prompt"
	const tail = "end of full idle check prompt"
	message := marker
	if mode == "fallback" {
		// Over Claude's 9,000-character hook budget, below 32 KiB,
		// and short enough per line for a terminal's canonical input.
		message += "\n" + strings.Repeat(strings.Repeat("x", 120)+"\n", 76) + tail
	}
	t.Logf("checking named idle Digest: runtime=%s mode=%s", engine, mode)
	store, db := seedHeldCheckDigest(t, ctx, root, identityID, message)
	seedCheckIdleActivity(t, ctx, db, identityID, "claude", child, owner)
	edit := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	worker := core.IdentityID(identityID)
	history := func() []core.DigestHistoryRecord {
		t.Helper()
		page, err := store.ReadHistory(ctx, core.DigestChecklistQuery{IdentityID: worker, NowMs: hookNowMs(), Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return page.Checklists
	}
	held := func(stage string) {
		t.Helper()
		policies, err := store.ReadPolicies(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{worker}, NowMs: hookNowMs()})
		if err != nil || len(policies) != 1 || policies[0].HeldCount != 1 {
			t.Fatalf("%s lost held item: %+v, %v", stage, policies, err)
		}
		if rows := history(); len(rows) != 0 {
			t.Fatalf("%s made a claim: %+v", stage, rows)
		}
		for _, text := range []string{marker, "▚ TMT Digest · "} {
			if count, err := countInput(text); err != nil || count != 0 {
				t.Fatalf("%s/%s %s sent input for %q: count=%d, %v", engine, mode, stage, text, count, err)
			}
		}
	}
	check(true)
	held("capture-only")
	edit(`UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state','working')
		WHERE identity_id=?`, identityID)
	check(false)
	held("working")
	edit(`UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state','idle')
		WHERE identity_id=?`, identityID)
	edit(`UPDATE bindings SET launch_owner_start_identity='ps-v1:Mon Jan 2 15:04:05 2006' WHERE identity_id=?`, identityID)
	check(false)
	held("owner drift")
	edit(`UPDATE bindings SET launch_owner_start_identity=?2 WHERE identity_id=?1`, identityID, owner.Start)
	if mode == "ownerless" {
		edit(`UPDATE bindings SET launch_owner_pid=NULL,launch_owner_start_identity=NULL WHERE identity_id=?`, identityID)
	} else if mode == "ended" {
		// First make the runtime live but off the pane's ancestry, then
		// restore the live pane runtime without editing the ended status.
		seedCheckIdleActivity(t, ctx, db, identityID, "claude", owner, owner)
		edit(`UPDATE bindings SET runtime_state='ended',last_transition='ended' WHERE identity_id=?`, identityID)
		check(false)
		held("live off-pane ended runtime")
		seedCheckIdleActivity(t, ctx, db, identityID, "claude", child, owner)
		edit(`UPDATE bindings SET runtime_state='ended',last_transition='ended' WHERE identity_id=?`, identityID)
	}

	if mode == "saved" {
		edit(`UPDATE identity_session_preferences SET stale_at_ms=?2,resume_pending_at_ms=?2 WHERE identity_id=?1`,
			identityID, hookNowMs())
	}

	check(false)
	check(false)
	rows := history()
	if len(rows) != 1 || rows[0].Outcome != core.DigestStateDelivered || rows[0].Summary != nil {
		t.Fatalf("named idle check must deliver exactly one full checklist: %+v", rows)
	}
	if mode == "ended" {
		var saved string
		if err := db.QueryRowContext(ctx, "SELECT runtime_state FROM bindings WHERE identity_id=?", identityID).Scan(&saved); err != nil || saved != "ended" {
			t.Fatalf("idle delivery changed the ended row: %q, %v", saved, err)
		}
	}

	wake := digest.WakeLine(rows[0].ChecklistID, 1)
	want, forbid := []string{wake}, marker
	if mode == "fallback" {
		want, forbid = []string{marker, tail}, "▚ TMT Digest · "
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		count, err := countInput(forbid)
		if err != nil || count != 0 {
			return false, fmt.Errorf("%s/%s unexpected input %q: count=%d, %v", engine, mode, forbid, count, err)
		}
		for _, text := range want {
			count, err := countInput(text)
			if err != nil || count > 1 {
				return false, fmt.Errorf("%s/%s expected one %q: count=%d, %v", engine, mode, text, count, err)
			}
			if count != 1 {
				return false, nil
			}
		}
		return true, nil
	})
}

func verifyNamedExternalDigestChannel(t *testing.T, ctx context.Context, root home.Root, binding core.Binding,
	child, owner runtime.Incarnation, mode, trace string, run func(...string) string,
) {
	t.Helper()
	const message = "private idle advisory"
	const generation = "b946d70f-9280-4e67-8d3e-234b761a5e0d"
	store, db := seedHeldCheckDigest(t, ctx, root, string(binding.IdentityID), message)
	self, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, os.Getpid())
	if err != nil || self.State != runtime.Alive {
		t.Fatalf("observe fixture process: %+v, %v", self, err)
	}
	driver, rememberedDriver := mode, mode
	if mode == "pi" {
		// Pi enrollment wins over remembered Claude and preferred Agy.
		rememberedDriver = "claude"
	} else if mode == "remembered-pi" {
		driver, rememberedDriver = "pi", "pi"
	}
	if driver == "pi" {
		// Pi requires the Unix peer to be the exact foreground process.
		child = self.Incarnation
	}
	seedCheckIdleActivity(t, ctx, db, string(binding.IdentityID), rememberedDriver, child, owner)
	processRow := func(key runtime.Incarnation) map[string]any {
		return map[string]any{"pid": key.PID, "start": key.Start}
	}
	directory := channel.ClaudeDirectory(root)
	enrollment := map[string]any{"version": 1, "bindingId": binding.ID, "generation": generation, "launchOwner": processRow(owner)}
	frame := make(chan string, 1)
	if driver == "codex" {
		directory = filepath.Join(directory, "codex")
		port := startCheckCodexAdvisory(t, ctx, frame)
		enrollment["foreground"] = map[string]any{"state": "known", "process": processRow(child)}
		enrollment["attribution"] = map[string]any{"identityId": binding.IdentityID, "host": binding.Server.Host, "serverId": binding.Server.ID,
			"socketPath": binding.Server.Socket, "server": processRow(owner), "paneId": binding.PaneID, "panePid": binding.PanePID}
		enrollment["ready"] = map[string]any{"server": processRow(self.Incarnation), "port": port, "thread": checkIdleSession}
		if err := os.MkdirAll(filepath.Join(directory, generation), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, generation, "capability"), []byte(checkCodexCapability), 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		if driver == "pi" {
			directory = filepath.Join(directory, "pi")
			enrollment["foreground"] = processRow(child)
			enrollment["claude"] = nil
		} else {
			enrollment["claude"] = processRow(child)
		}
		enrollment["identityId"] = binding.IdentityID
		enrollment["pane"] = map[string]any{"host": binding.Server.Host, "serverId": binding.Server.ID, "socketPath": binding.Server.Socket,
			"serverPid": binding.Server.PID, "serverStartTime": binding.Server.StartTime, "paneId": binding.PaneID, "panePid": binding.PanePID}
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		startCheckUnixAdvisory(t, ctx, filepath.Join(directory, string(binding.ID)+".sock"), driver, generation, child.PID, frame)
	}
	raw, err := json.Marshal(enrollment)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, string(binding.ID)+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if out := run("check", "Worker", "--lines", "7", "--json"); !strings.HasPrefix(out, "status=0 ") {
		t.Fatalf("%s advisory check: %s", driver, out)
	}
	select {
	case text := <-frame:
		if !strings.Contains(text, message) {
			t.Fatalf("%s advisory bytes: %q", driver, text)
		}
	case <-ctx.Done():
		t.Fatalf("%s advisory was not sent: %v", driver, ctx.Err())
	}
	page, err := store.ReadHistory(ctx, core.DigestChecklistQuery{IdentityID: binding.IdentityID, Limit: 10, NowMs: hookNowMs()})
	want := core.DigestStateDelivered
	if driver == "claude" {
		want = core.DigestStateUncertain
	}
	if err != nil || len(page.Checklists) != 1 || page.Checklists[0].Outcome != want {
		t.Fatalf("%s advisory history: %+v, %v", driver, page, err)
	}
	var confirmed *uint64
	if err := db.QueryRowContext(ctx, "SELECT confirmed_at_ms FROM focus_checklists WHERE id=?", page.Checklists[0].ChecklistID).Scan(&confirmed); err != nil ||
		(confirmed != nil) != (driver == "pi") {
		t.Fatalf("%s advisory confirmation = %v, %v", driver, confirmed, err)
	}

	if data, err := os.ReadFile(trace); !os.IsNotExist(err) {
		t.Fatalf("%s advisory fell back to host input: %q, %v", driver, data, err)
	}
}

func startCheckUnixAdvisory(t *testing.T, ctx context.Context, socket, driver, generation string, pid int, frame chan<- string) {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(socket)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
		t.Fatalf("fixture advisory socket mode = %v, want a 0600 socket", info.Mode())
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		deadline, _ := ctx.Deadline()
		_ = conn.SetDeadline(deadline)
		if driver == "pi" {
			_, _ = fmt.Fprintf(conn, `{"version":1,"session":%q,"pid":%d}`+"\n", checkIdleSession, pid)
		}
		var sent struct {
			Content, Generation, Session, Attempt string
			Urgent                                bool
			Version                               uint8
			Deadline                              uint64 `json:"deadline"`
		}
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err != nil {
			frame <- fmt.Sprintf("advisory frame read failed: %v", err)
			return
		}
		if err := json.Unmarshal(line, &sent); err != nil || sent.Generation != generation {
			frame <- "advisory frame was malformed or named another generation"
			return
		}
		if driver == "pi" {
			if sent.Version != 1 || sent.Session != checkIdleSession || !core.ValidUUID(sent.Attempt) ||
				sent.Urgent || sent.Deadline == 0 {
				frame <- "Pi advisory frame failed version, session, attempt, urgency or deadline validation"
				return
			}
			_, _ = fmt.Fprintf(conn, `{"outcome":"started","attempt":%q,"generation":%q,"session":%q,"sha256":"%x"}`+"\n",
				sent.Attempt, generation, checkIdleSession, sha256.Sum256([]byte(sent.Content)))
		} else {
			_, _ = fmt.Fprintln(conn, `{"written":true}`)
		}
		frame <- sent.Content
	}()
}

func startCheckCodexAdvisory(t *testing.T, ctx context.Context, frame chan<- string) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+checkCodexCapability {
			http.Error(w, "invalid fixture capability", http.StatusUnauthorized)
			return
		}
		socket, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer socket.CloseNow()
		read := func(method string) (json.RawMessage, map[string]json.RawMessage) {
			var msg struct {
				ID     json.RawMessage
				Method string
				Params map[string]json.RawMessage
			}
			_, body, err := socket.Read(ctx)
			if err != nil || json.Unmarshal(body, &msg) != nil || msg.Method != method {
				return nil, nil
			}
			return msg.ID, msg.Params
		}
		write := func(id json.RawMessage, result any) bool {
			body, err := json.Marshal(map[string]any{"id": id, "result": result})
			return err == nil && socket.Write(ctx, websocket.MessageText, body) == nil
		}
		id, _ := read("initialize")
		if id == nil || !write(id, map[string]string{"userAgent": "fixture/0.160.0 (fixture)"}) {
			frame <- ""
			return
		}
		read("initialized")
		id, params := read("thread/queue/add")
		if id == nil || string(params["threadId"]) != fmt.Sprintf("%q", checkIdleSession) {
			frame <- ""
			return
		}
		write(id, map[string]any{"queuedSubmission": map[string]any{
			"id": "provider-submission", "clientUserMessageId": params["clientUserMessageId"], "input": params["input"],
		}})
		frame <- string(params["input"])
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return listener.Addr().(*net.TCPAddr).Port
}
