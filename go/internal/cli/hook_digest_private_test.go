//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestAgyDigestEmptyResponseMatchesNative(t *testing.T) {
	goCore := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if goCore.err != nil {
		t.Fatal(goCore.err)
	}
	for _, binary := range []struct{ name, path string }{
		{"Go", goCore.path},
	} {
		t.Run(binary.name, func(t *testing.T) {
			world := t.TempDir()
			nativeRoot, goRoot := filepath.Join(world, "native"), filepath.Join(world, "go")
			environment := []string{"HOME=" + world, "TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot,
				"TMUX_TMPDIR=" + filepath.Join(world, "tmux"), "PATH=" + clitest.ToolPath}
			for _, command := range []string{"__digest-hook", "__focus-hook"} {
				for _, worker := range []bool{false, true} {
					args, expected := []string{command, "agy", "--discover-launch"}, "{}"
					if worker {
						args, expected = append(args, "--worker"), ""
					}
					out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
						Path: binary.path, Dir: world, Env: environment, Args: args,
						Stdin: []byte("{}"), Timeout: 4 * time.Second, MaxOut: 4096,
					})
					if err != nil || out.ExitCode != 0 || out.Truncated || string(out.Stdout) != expected || len(out.Stderr) != 0 {
						t.Fatalf("%v: status %d, stdout %q, stderr %q, err %v, want stdout %q", args, out.ExitCode, out.Stdout, out.Stderr, err, expected)
					}
				}
			}
			for _, root := range []string{nativeRoot, goRoot} {
				if _, err := os.Lstat(root); !os.IsNotExist(err) {
					t.Fatalf("empty callback provisioned root %q: %v", root, err)
				}
			}
		})
	}
}

// The fake provider remains the real, independently verified ancestor of
// both the CLI parent and worker. Seed only the already-admitted coordinates:
// the ordinary Antigravity callback and launch paths are separate slices.
func TestPrivateAgyStopLeavesDigestPending(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	world := t.TempDir()
	fake, launcher := filepath.Join(world, "agy"), filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	server := tmuxtest.Start(t)
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{
		Server: server.Socket, Session: "t", Window: "agy-stop", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh",
			Args: []string{"-c", `/bin/stty -echo && "$1"; printf '\nfixture-agy-exit=%s\n' "$?"; IFS= read -r keep`, "fixture", fake},
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world,
				flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath,
				"TMT_EXECUTABLE="+launcher, "TMT_GO_AGY_DIGEST_FIXTURE="+world))},
	})
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		t.Helper()
		var result []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			raw, err := os.ReadFile(filepath.Join(world, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			result = raw
			return err == nil, err
		})
		return string(result)
	}
	pid, err := strconv.Atoi(read("provider-ready"))
	if err != nil {
		t.Fatal(err)
	}
	main, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, pid)
	if err != nil || main.State != runtime.Alive {
		t.Fatalf("fake provider incarnation = %+v, %v", main, err)
	}
	if _, err := host.EnsureServerID(ctx, pane.Server); err != nil {
		t.Fatal(err)
	}
	probe, err := host.ProbeBinding(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 || probe.Panes[0].Incarnation == nil {
		t.Fatalf("fake pane probe = %+v, %v", probe, err)
	}
	const session = "agy-fixture-session"
	identity := core.Identity{ID: "44444444-4444-4444-8444-444444444444", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	binding := core.Binding{ID: "77777777-7777-4777-8777-777777777777", IdentityID: identity.ID,
		Server: probe.Server, PaneID: pane.PaneID, PanePID: probe.Panes[0].PID, PaneIncarnation: probe.Panes[0].Incarnation}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(identity, hookNowMs())
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO bindings(id, identity_id, transport, pane_id,
		server_id, socket_path, server_pid, server_start_time, pane_pid, pane_incarnation, bound_at, last_verified_at,
		runtime_state, runtime_pid, runtime_start_identity, launch_owner_pid, launch_owner_start_identity, observed_provider_session_id)
		VALUES (?,?,'tmux',?,?,?,?,?,?,?,datetime('now'),datetime('now'),'running',?,?,?,?,?)`,
		binding.ID, identity.ID, pane.PaneID, binding.Server.ID, binding.Server.Socket, binding.Server.PID, binding.Server.StartTime,
		binding.PanePID, *binding.PaneIncarnation, pid, main.Incarnation.Start, binding.PanePID, *binding.PaneIncarnation, session); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id)
		VALUES (?,'agy','agy','default',?)`, identity.ID, session); err != nil {
		t.Fatal(err)
	}
	if published, err := host.PublishBinding(ctx, binding, identity); err != nil || !published {
		t.Fatalf("private binding marker = %t, %v", published, err)
	}
	seedPrivateDigestItem(t, ctx, store, db, identity.ID)
	stage := func(name string) string {
		t.Helper()
		server.Run("send-keys", "-t", pane.PaneID, "-l", name)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
		return read(name)
	}
	if got := stage("drift"); got != "{}" {
		t.Fatalf("mismatched session produced %q", got)
	}
	var checklists int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM focus_checklists").Scan(&checklists); err != nil || checklists != 0 {
		t.Fatalf("mismatched session claimed %d checklists: %v", checklists, err)
	}
	for _, name := range []string{"digest", "repeat"} {
		if got := stage(name); got != "{}" {
			t.Fatalf("%s callback produced %q", name, got)
		}
	}
	var pending int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM focus_checklists WHERE identity_id=?1),
		(SELECT count(*) FROM focus_items WHERE identity_id=?1)`, identity.ID).
		Scan(&checklists, &pending); err != nil || checklists != 0 || pending != 1 {
		t.Fatalf("Agy Stop changed Digest state: checklists=%d pending=%d: %v", checklists, pending, err)
	}
	server.Run("send-keys", "-t", pane.PaneID, "-l", "quit")
	server.Run("send-keys", "-t", pane.PaneID, "Enter")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		return strings.Contains(server.Run("capture-pane", "-p", "-t", pane.PaneID), "fixture-agy-exit=0\n"), nil
	})
}

func TestPrivateClaudeStopPublishesAndClosesExactContinuation(t *testing.T) {
	privateClaudeTurn(t, false)
}

func TestManualRebindKeepsLiveClaudePromptAndStop(t *testing.T) {
	privateClaudeTurn(t, true)
}

func privateClaudeTurn(t *testing.T, rebind bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	server := tmuxtest.Start(t)
	world, config, bin := t.TempDir(), t.TempDir(), t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	launcher, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "claude")
	for _, build := range [][2]string{{launcher, "../../cmd/tmt"}, {fake, "../../test/fixtures/fakeclaude"}} {
		if output, err := privateFixtureBuild(ctx, build[0], build[1]).CombinedOutput(); err != nil {
			t.Fatalf("build fixture: %v %s", err, output)
		}
	}
	fakeSettings, err := json.Marshal(map[string]any{"hooks": map[string]any{"Stop": []any{map[string]any{"hooks": []any{
		map[string]any{"type": "command", "command": "'" + strings.ReplaceAll(launcher, "'", "'\\''") + "' __hook claude", "timeout": 3},
	}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "settings.json"), fakeSettings, 0600); err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "claude-stop", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `/bin/stty -echo && "$1" run --save Worker "$2"; printf '\nfixture-launch-exit=%s\n' "$?"; IFS= read -r keep`, "fixture", launcher, fake},
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath, "CLAUDE_CONFIG_DIR="+config, "TMT_FAKE_CLAUDE="+bin,
				"TMT_EXECUTABLE="+launcher))}})
	if err != nil {
		t.Fatal(err)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		_, err := os.Stat(filepath.Join(bin, "ready"))
		if os.IsNotExist(err) {
			return false, nil
		}
		return err == nil, err
	})
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	readStage := func(name string) string {
		t.Helper()
		server.Run("send-keys", "-t", pane.PaneID, "-l", name)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			raw, err := os.ReadFile(filepath.Join(bin, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			data = raw
			return err == nil, err
		})
		waitPrivateHookCaptures(t, ctx, root)
		return string(data)
	}
	var worker core.IdentityID
	waitForPrivateFake(t, ctx, func() (bool, error) {
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			identity, err := tx.Identities().FindByCanonicalName("worker")
			if err != nil || identity == nil {
				return err
			}
			binding, err := tx.Bindings().FindByIdentity(identity.ID)
			if err == nil && binding != nil && binding.Session.RuntimeState == "running" && binding.Session.ProviderSessionID == nil {
				worker = identity.ID
			}
			return err
		})
		return worker != "", err
	})
	// Hold the fake provider's real startup hook until foreground admission
	// has recorded its exact runtime with no provider session.
	// Native prints the verified SessionStart identity context (GO2-22).
	if raw, want := readStage("startup"), wantWorkerStartContext(t, worker, false); raw != want {
		t.Fatalf("startup output = %q, want %q", raw, want)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		var admitted bool
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			binding, err := tx.Bindings().FindByIdentity(worker)
			admitted = err == nil && binding != nil && binding.Session.RuntimeState == "running" &&
				binding.Session.ProviderSessionID != nil && *binding.Session.ProviderSessionID == "55555555-5555-4555-8555-555555555555"
			return err
		})
		return admitted, err
	})
	if rebind {
		defer func() {
			server.Run("send-keys", "-t", pane.PaneID, "-l", "exit")
			server.Run("send-keys", "-t", pane.PaneID, "Enter")
			waitForPrivateFake(t, ctx, func() (bool, error) {
				return strings.Contains(server.Run("capture-pane", "-p", "-t", pane.PaneID), "fixture-launch-exit=0"), nil
			})
		}()
		snapshot := func() *core.ResumeSnapshot {
			t.Helper()
			var current *core.ResumeSnapshot
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				current, err = tx.Bindings().ReadResume(worker)
				return err
			}); err != nil || current == nil || current.PriorBinding == nil || current.Selected == nil {
				t.Fatalf("Worker snapshot: %+v %v", current, err)
			}
			return current
		}
		before := snapshot().PriorBinding
		if got := readStage("manual-rebind"); got != "bound" {
			t.Fatal(got)
		}
		rebound := snapshot().PriorBinding
		if before.Session.LaunchOwner == nil || before.Session.Runtime == nil || rebound.ID == before.ID ||
			rebound.PaneID != before.PaneID || rebound.Session.LaunchOwner != nil ||
			rebound.Session.Runtime == nil || *rebound.Session.Runtime != *before.Session.Runtime ||
			rebound.Session.ProviderSessionID == nil || *rebound.Session.ProviderSessionID != *before.Session.ProviderSessionID {
			t.Fatalf("manual bind did not retain the verified process and session: %+v", rebound.Session)
		}
		check := func(phase core.DigestPhase) {
			t.Helper()
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				display, err := tx.Bindings().ReadRuntimeDisplay(worker)
				if err != nil {
					return err
				}
				if display == nil || display.Activity == nil || display.Activity.Runtime != *before.Session.Runtime ||
					display.Activity.Session != *before.Session.ProviderSessionID || display.Activity.Phase != phase {
					t.Errorf("wanted %s on the original process, got %+v", phase, display)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		readStage("context-foreign")
		if current := snapshot(); current.Selected.ProviderSession != "66666666-6666-4666-8666-666666666666" ||
			current.PriorBinding.ID != rebound.ID || current.PriorBinding.Session.LaunchOwner != nil {
			t.Fatal("verified prompt did not relearn the switched session on the rebound process")
		}
		readStage("context-prompt")
		check("working")
		readStage("rebound-stop")
		check("idle")
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var replies int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM recent_responses r JOIN capture_entries e ON e.response_sequence=r.sequence
			JOIN capture_batches b ON b.id=e.batch_id WHERE b.binding_id=? AND r.identity_id=? AND r.session_id=? AND r.text='after rebind'`,
			rebound.ID, worker, *before.Session.ProviderSessionID).Scan(&replies); err != nil || replies != 1 {
			t.Fatalf("rebound chat replies: %d %v", replies, err)
		}
		return
	}
	if raw := readStage("notice-current"); raw != "" {
		t.Fatalf("current Digest hook produced an advisory: %q", raw)
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "hook-notices")); !os.IsNotExist(err) {
		t.Fatalf("current Digest hook touched the advisory directory: %v", err)
	}
	const nativeNotice = `{"systemMessage":"tmt: This session was started by an older tmt. Restart it to use the current hooks."}`
	if raw := readStage("notice-legacy"); raw != nativeNotice {
		t.Fatalf("first legacy advisory = %q", raw)
	}
	if raw := readStage("notice-repeat"); raw != "" {
		t.Fatalf("legacy hook repeated its advisory: %q", raw)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	seedPrivateDigestItem(t, ctx, store, db, worker)
	seedAnsweredDigestItem(t, ctx, store, db, worker)
	result, err := db.ExecContext(ctx, `UPDATE launch_observations
		SET step='context',reason='budget_timeout',detail='digest_stop:worker_timeout'
		WHERE status='admitted' AND binding_id=(SELECT id FROM bindings WHERE identity_id=?)`, worker)
	if err != nil {
		t.Fatal(err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		t.Fatalf("seed managed launch refusal: %d rows, %v", affected, err)
	}

	raw := readStage("digest")
	var output struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(raw), &output); err != nil || output.Decision != "block" ||
		!strings.Contains(output.Reason, "Private pending Digest item") || strings.Contains(output.Reason, "Already answered") {
		t.Fatalf("provider handoff = %q, %v", raw, err)
	}
	var checklistID, state string
	var confirmed *uint64
	if err := db.QueryRowContext(ctx, "SELECT id,state,confirmed_at_ms FROM focus_checklists WHERE identity_id=?", worker).Scan(&checklistID, &state, &confirmed); err != nil || state != "delivered" || confirmed != nil {
		t.Fatalf("settlement = %q, confirmed = %v, %v", state, confirmed, err)
	}
	var diagnostic string
	if err := db.QueryRowContext(ctx, `SELECT json_array(step,reason,detail) FROM launch_observations
		WHERE status='admitted' AND binding_id=(SELECT id FROM bindings WHERE identity_id=?)`, worker).
		Scan(&diagnostic); err != nil || diagnostic != "[null,null,null]" {
		t.Fatalf("complete provider delivery left diagnostic %s: %v", diagnostic, err)
	}
	if raw := readStage("continued"); raw != "" {
		t.Fatalf("continued Stop produced recursive output %q", raw)
	}
	if err := db.QueryRowContext(ctx, "SELECT confirmed_at_ms FROM focus_checklists WHERE identity_id=? AND id=?", worker, checklistID).Scan(&confirmed); err != nil || confirmed == nil {
		t.Fatalf("continued Stop did not confirm the exact checklist: %v, %v", confirmed, err)
	}
	var before, after, checklists int
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(text='before digest'),0), COALESCE(SUM(text='after digest'),0), (SELECT COUNT(*) FROM focus_checklists WHERE identity_id=?1) FROM recent_responses WHERE identity_id=?1", worker).Scan(&before, &after, &checklists); err != nil || before != 1 || after != 1 || checklists != 1 {
		t.Fatalf("retained before=%d after=%d checklists=%d err=%v", before, after, checklists, err)
	}
	server.Run("send-keys", "-t", pane.PaneID, "-l", "exit")
	server.Run("send-keys", "-t", pane.PaneID, "Enter")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		var ended bool
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			binding, err := tx.Bindings().FindByIdentity(worker)
			ended = err == nil && binding != nil && binding.Session.RuntimeState == "ended" &&
				binding.Session.ProviderSessionID != nil && *binding.Session.ProviderSessionID == "55555555-5555-4555-8555-555555555555"
			return err
		})
		return ended, err
	})
	// Ended is committed before the launcher closes storage and finishes its
	// post-run workspace capture. A flusher also acknowledges before closing.
	waitForPrivateFake(t, ctx, func() (bool, error) {
		paneOutput := server.Run("capture-pane", "-p", "-t", pane.PaneID)
		if !strings.Contains(paneOutput, "fixture-launch-exit=0\n") {
			return false, nil
		}
		logs, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log"))
		return len(logs) == 0, err
	})
}

func TestManagedClaudeStartupStorageDiagnosticMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	goCore, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, goCore, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeclaude")
	t.Run("Go", func(t *testing.T) { checkClaudeStartupStorageDiagnostic(t, ctx, bin, fake, goCore) })
}

func checkClaudeStartupStorageDiagnostic(t *testing.T, ctx context.Context, bin, fake, executable string) {
	t.Helper()
	world, fixture := t.TempDir(), t.TempDir()
	nativeRoot, isolatedRoot := filepath.Join(world, "native"), filepath.Join(world, "go")
	dataRoot := isolatedRoot
	if flavor.NativeCompatible {
		dataRoot = nativeRoot
	}
	root := storagetest.Seed(t, dataRoot)
	server := tmuxtest.Start(t)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	exitFile := filepath.Join(fixture, "launcher-exit")
	env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "xdg"),
		"TMT_HOME="+nativeRoot, "TMT_GO_HOME="+isolatedRoot, "PATH="+bin+":"+clitest.ToolPath,
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude"), "TMT_EXECUTABLE="+executable,
		"TMT_FAKE_CLAUDE="+fixture, "TMT_FAKE_CLAUDE_MODEL=before-model", "TMT_HOOK_DEBUG=0")
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "claude-storage", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v claude)" = "$2" ] || exit 97
/bin/stty -echo || exit
"$1" run --save --no-channel Worker claude
printf '%s\n' "$?" > "$3.tmp" && /bin/mv "$3.tmp" "$3"
IFS= read -r keep
`, "fixture", executable, fake, exitFile, panePath}, Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	send := func(step string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", step)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
		if _, err := os.Stat(exitFile); os.IsNotExist(err) {
			send("exit")
		}
		waitPrivateLaunchSettled(t, exitFile, root)
	})
	read := func(stage string) []byte {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			data, err = os.ReadFile(filepath.Join(fixture, stage))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return data
	}
	read("ready")
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	execSQL := func(statement string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	execSQL("PRAGMA busy_timeout=5000")
	var identity string
	waitForPrivateFake(t, ctx, func() (bool, error) {
		err := db.QueryRowContext(ctx, `SELECT i.id FROM bindings b JOIN identities i ON i.id=b.identity_id
			WHERE i.name='Worker' AND b.runtime_state='running' AND b.runtime_pid IS NOT NULL
			AND b.launch_owner_pid IS NOT NULL AND b.observed_provider_session_id IS NULL`).Scan(&identity)
		if err == sql.ErrNoRows {
			return false, nil
		}
		return err == nil, err
	})
	send("startup")
	if got := string(read("startup")); !strings.Contains(got, identity) {
		t.Fatalf("initial admitted startup = %q", got)
	}
	snapshot := func() (binding, preference string) {
		t.Helper()
		err := db.QueryRowContext(ctx, `SELECT json_array(b.id,b.observed_provider_session_id,b.runtime_state,
			b.last_transition,b.runtime_pid,b.runtime_start_identity,b.launch_owner_pid,b.launch_owner_start_identity,
			b.runtime_start_refusal), json_array(p.remembered_harness,p.runtime_mode,p.provider_session_id,
			p.driver_state_version,p.driver_state) FROM bindings b JOIN identity_session_preferences p
			ON p.identity_id=b.identity_id WHERE b.identity_id=?`, identity).Scan(&binding, &preference)
		if err != nil {
			t.Fatal(err)
		}
		return binding, preference
	}
	beforeBinding, beforePreference := snapshot()
	if !strings.Contains(beforePreference, "before-model") {
		t.Fatalf("initial model was not recorded: %s", beforePreference)
	}
	execSQL(`CREATE TRIGGER deny_fixture_claude_start BEFORE UPDATE OF driver_state ON identity_session_preferences
		WHEN json_extract(NEW.driver_state,'$.model')='after-model'
		BEGIN SELECT RAISE(ABORT, 'private fixture denial'); END`)
	readResult := func(stage string) (stdout, stderr string) {
		t.Helper()
		var result struct {
			Status         int
			Stdout, Stderr string
		}
		if err := json.Unmarshal(read(stage), &result); err != nil || result.Status != 0 {
			t.Fatalf("%s result = %+v (%v)", stage, result, err)
		}
		return result.Stdout, result.Stderr
	}
	run := func(stage string) (stdout, stderr string) {
		t.Helper()
		send(stage)
		return readResult(stage)
	}
	warning := filepath.Base(executable) + ": lifecycle context unavailable; continuing without context.\n"
	const packet = "tmt: hook storage failure session-start-transaction - unknown 1811 unspent\n"
	for _, stage := range []struct{ name, stderr string }{
		{"startup-debug-denied", packet + warning},
		{"startup-quiet-denied", warning},
	} {
		if stdout, stderr := run(stage.name); stdout != "" || stderr != stage.stderr {
			t.Fatalf("%s stdout=%q stderr=%q, want only %q", stage.name, stdout, stderr, stage.stderr)
		}
		if binding, preference := snapshot(); binding != beforeBinding || preference != beforePreference {
			t.Fatalf("%s did not roll back the binding and preferences: %s %s", stage.name, binding, preference)
		}
	}
	execSQL("DROP TRIGGER deny_fixture_claude_start")
	// Both writers treat zero affected preferences rows as a refusal.
	execSQL(`CREATE TRIGGER refuse_fixture_claude_start BEFORE UPDATE OF driver_state ON identity_session_preferences
		WHEN json_extract(NEW.driver_state,'$.model')='after-model'
		BEGIN SELECT RAISE(IGNORE); END`)
	const refusalPacket = "tmt: hook storage failure session-start-transaction - refused - -\n"
	for _, stage := range []struct{ name, stderr string }{
		{"startup-debug-refused", refusalPacket + warning},
		{"startup-quiet-refused", warning},
	} {
		if stdout, stderr := run(stage.name); stdout != "" || stderr != stage.stderr {
			t.Fatalf("%s stdout=%q stderr=%q, want only %q", stage.name, stdout, stderr, stage.stderr)
		}
		if binding, preference := snapshot(); binding != beforeBinding || preference != beforePreference {
			t.Fatalf("%s changed the stored binding or preferences: %s %s", stage.name, binding, preference)
		}
	}
	execSQL("DROP TRIGGER refuse_fixture_claude_start")
	if stdout, stderr := run("startup-debug-success"); !strings.Contains(stdout, identity) || stderr != "" {
		t.Fatalf("debug success stdout=%q stderr=%q", stdout, stderr)
	}
	if binding, preference := snapshot(); binding != beforeBinding || !strings.Contains(preference, "after-model") {
		t.Fatalf("successful retry did not update only the model: %s %s", binding, preference)
	}

	// A WAL reader can see the admitted session while a flusher owns the
	// writer. Start measuring contention only once the hook holds a read
	// lock. F_GETLK ignores our own locks and never acquires a lock.
	file, err := os.Open(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	execSQL("BEGIN IMMEDIATE")
	const stage = "compact-contended"
	send(stage)
	var reading time.Time
	var reader int
	waitForPrivateFake(t, ctx, func() (bool, error) {
		if result, err := os.ReadFile(filepath.Join(fixture, stage)); err == nil {
			t.Fatalf("compaction returned under the writer lock: %s", result)
		} else if !os.IsNotExist(err) {
			return false, err
		}
		pid, err := process.OtherReaderPID(file)
		if err != nil {
			return false, err
		}
		if pid != reader {
			reader, reading = pid, time.Now()
		}
		// Cross the ordinary 500 ms writer cap inside the hook work budget.
		return reader > 0 && time.Since(reading) >= 650*time.Millisecond, nil
	})
	execSQL("ROLLBACK")
	stdout, stderr := readResult(stage)
	if stderr != "" {
		t.Fatalf("contended compaction stderr = %q", stderr)
	}
	if text := hookContext(t, stdout); !strings.Contains(text, identity) || !strings.Contains(text, "Context was compacted.") {
		t.Fatalf("contended compaction context = %q", text)
	}
	if binding, _ := snapshot(); !strings.Contains(binding, `"compacted"`) {
		t.Fatalf("compaction did not commit: %s", binding)
	}
}

func TestClaudeAwaitingDigestContinuation(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("requires the merged nativecompat build")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	goCore, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, goCore, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeclaude")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"same session", "new session", "reused runtime"} {
		t.Run(scenario, func(t *testing.T) {
			privateClaudeAwaitingRows(t, ctx, bin, fake, goCore, scenario)
		})
	}
}

func privateClaudeAwaitingRows(t *testing.T, ctx context.Context, bin, fake, executable, scenario string) {
	t.Helper()
	const session = "55555555-5555-4555-8555-555555555555"
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	fixture := filepath.Join(world, "fake-claude")
	if err := os.Mkdir(fixture, 0700); err != nil {
		t.Fatal(err)
	}
	server := tmuxtest.Start(t)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "xdg"),
		"TMT_HOME="+root.Dir, "TMT_GO_HOME="+filepath.Join(world, "unused-go-root"),
		"PATH="+bin+":"+clitest.ToolPath, "CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude"),
		"TMT_EXECUTABLE="+executable, "TMT_FAKE_CLAUDE="+fixture)
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	exitFile := filepath.Join(fixture, "launcher-exit")
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "claude-awaiting", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v claude)" = "$2" ] || exit 97
/bin/stty -echo || exit
"$1" run --save --no-channel Worker claude
printf '%s\n' "$?" > "$3.tmp" && /bin/mv "$3.tmp" "$3"
IFS= read -r keep
`, "fixture", executable, fake, exitFile, panePath}, Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	send := func(step string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", step)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
		if _, err := os.Stat(exitFile); os.IsNotExist(err) {
			send("exit")
		}
		waitPrivateLaunchSettled(t, exitFile, root)
	})
	waitForPrivateFake(t, ctx, func() (bool, error) {
		_, err := os.Stat(filepath.Join(fixture, "ready"))
		if os.IsNotExist(err) {
			return false, nil
		}
		return err == nil, err
	})
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var initial core.Binding
	waitForPrivateFake(t, ctx, func() (bool, error) {
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			identity, err := tx.Identities().FindByCanonicalName("worker")
			if err != nil || identity == nil {
				return err
			}
			binding, err := tx.Bindings().FindByIdentity(identity.ID)
			if err == nil && binding != nil && binding.Server.Socket == pane.Server && binding.PaneID == pane.PaneID &&
				binding.Session.RuntimeState == "running" && binding.Session.Runtime != nil && binding.Session.LaunchOwner != nil {
				initial = *binding
			}
			return err
		})
		return initial.ID != "", err
	})
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		t.Fatal(err)
	}
	old := session
	if scenario != "same session" {
		old = "77777777-7777-4777-8777-777777777777"
	}
	start := initial.Session.Runtime.StartIdentity
	if scenario == "reused runtime" {
		start = "ps-v1:Sun Jan 2 00:00:00 2000"
	}
	if _, err := db.ExecContext(ctx, `UPDATE bindings SET runtime_state='unknown',last_transition='cleared',
		observed_provider_session_id=?,runtime_start_identity=? WHERE id=?`, old, start, initial.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?,'claude','claude','default',?)
		ON CONFLICT(identity_id) DO UPDATE SET remembered_harness='claude',runtime_mode='default',provider_session_id=excluded.provider_session_id`,
		initial.IdentityID, old); err != nil {
		t.Fatal(err)
	}
	seedPrivateDigestItem(t, ctx, store, db, initial.IdentityID)
	send("notice-current")
	var output []byte
	waitForPrivateFake(t, ctx, func() (bool, error) {
		var err error
		output, err = os.ReadFile(filepath.Join(fixture, "notice-current"))
		if os.IsNotExist(err) {
			return false, nil
		}
		return err == nil, err
	})
	var rows string
	if err := db.QueryRowContext(ctx, `SELECT json_array(b.runtime_state,b.last_transition,b.observed_provider_session_id,
		p.remembered_harness,p.runtime_mode,p.provider_session_id,b.runtime_start_identity=?,b.launch_owner_start_identity=?,
		json((SELECT json_group_array(state) FROM focus_checklists WHERE identity_id=b.identity_id)))
		FROM bindings b JOIN identity_session_preferences p USING(identity_id) WHERE b.id=?`,
		start, initial.Session.LaunchOwner.StartIdentity, initial.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if scenario == "reused runtime" {
		want := `["unknown","cleared","` + old + `","claude","default","` + old + `",1,1,[]]`
		if len(output) != 0 || rows != want {
			t.Fatalf("refused continuation output=%q rows=%s, want empty output and %s", output, rows, want)
		}
		if _, err := db.ExecContext(ctx, "UPDATE bindings SET runtime_start_identity=? WHERE id=?",
			initial.Session.Runtime.StartIdentity, initial.ID); err != nil {
			t.Fatal(err)
		}
	} else {
		var wire struct{ Decision, Reason string }
		want := `["running","cleared","` + session + `","claude","default","` + session + `",1,1,["delivered"]]`
		if err := json.Unmarshal(output, &wire); err != nil || wire.Decision != "block" ||
			!strings.Contains(wire.Reason, "Private pending Digest item") || rows != want {
			t.Fatalf("continued session output=%q rows=%s, want block and %s", output, rows, want)
		}
	}
	send("exit")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		_, err := os.Stat(exitFile)
		if os.IsNotExist(err) {
			return false, nil
		}
		return err == nil, err
	})
}

func seedPrivateDigestItem(t *testing.T, ctx context.Context, store *storage.Storage, db *sql.DB, worker core.IdentityID) {
	t.Helper()
	seedPrivateDigestItemKind(t, ctx, store, db, worker, core.RequestKindRequest)
}

func seedPrivateDigestItemKind(t *testing.T, ctx context.Context, store *storage.Storage, db *sql.DB, worker core.IdentityID, kind core.RequestKind) {
	t.Helper()
	now := hookNowMs()
	sender := core.IdentityID("11111111-1111-4111-8111-111111111111")
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: sender, Name: "Sender", CanonicalName: "sender", Lifetime: core.LifetimeSaved}, now)
	}); err != nil {
		t.Fatal(err)
	}
	seedPrivateDigestRequest(t, ctx, store, db, worker, sender, kind, "req_22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333", "Private pending Digest item")
	if _, err := store.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: worker, OwnerID: sender, SetterID: sender, UntilMs: now + 60000, NowMs: now}); err != nil {
		t.Fatal(err)
	}
}

func seedAnsweredDigestItem(t *testing.T, ctx context.Context, store *storage.Storage, db *sql.DB, worker core.IdentityID) {
	t.Helper()
	const id = "req_44444444-4444-4444-8444-444444444444"
	receipt := seedPrivateDigestRequest(t, ctx, store, db, worker, "11111111-1111-4111-8111-111111111111",
		core.RequestKindRequest, id, "55555555-5555-4555-8555-555555555555", "Already answered")
	if _, err := storage.NewRequestService(store, wallClock{}).SubmitResponse(ctx, core.SubmitResponse{
		RequestID: id, Receipt: receipt, Body: "Already answered",
	}); err != nil {
		t.Fatal(err)
	}
}

func seedPrivateDigestRequest(t *testing.T, ctx context.Context, store *storage.Storage, db *sql.DB,
	worker, sender core.IdentityID, kind core.RequestKind, request core.RequestID, attempt core.AttemptID, message string,
) core.Receipt {
	t.Helper()
	now := hookNowMs()
	prepared, err := storage.NewRequestService(store, wallClock{}).Enqueue(ctx, core.PrepareRequest{
		RequestID: request, AttemptID: attempt, Kind: kind,
		Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &worker}, Recipient: &worker,
		Message: message, ExpiresAtMs: now + 60000, RetentionDays: 1, Wait: kind == core.RequestKindRequest,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(ctx, "INSERT INTO request_delivery_policies(request_id,urgent,kind,automatic,mode) VALUES (?,0,'review',1,'request')", request); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms,context_tokens_at_arrival,context_observed_at_ms,phase_at_arrival) VALUES (?,?,'review','incoming',?,0,?,'working')", worker, request, now, now); err != nil {
		t.Fatal(err)
	}
	return prepared.Receipt
}
