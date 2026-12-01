//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestAgyDigestEmptyResponseMatchesNative(t *testing.T) {
	goCore := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if goCore.err != nil {
		t.Fatal(goCore.err)
	}
	for _, binary := range []struct{ name, path string }{
		{"Go", goCore.path}, {"Rust", os.Getenv("TMT_GO_PARITY_NATIVE")},
	} {
		t.Run(binary.name, func(t *testing.T) {
			if binary.path == "" {
				t.Skip("native oracle not configured")
			}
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

func TestPrivateClaudeStopPublishesAndClosesExactContinuation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	server := tmuxtest.Start(t)
	world, config, bin := t.TempDir(), t.TempDir(), t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	launcher, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "claude")
	for _, build := range [][2]string{{launcher, "../../cmd/tmt-go"}, {fake, "../../test/fixtures/fakeclaude"}} {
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
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath, "CLAUDE_CONFIG_DIR="+config, "TMT_FAKE_CLAUDE="+bin))}})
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
		!strings.Contains(output.Reason, "Private pending Digest item") {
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

func seedPrivateDigestItem(t *testing.T, ctx context.Context, store *storage.Storage, db *sql.DB, worker core.IdentityID) {
	t.Helper()
	now := hookNowMs()
	sender := core.IdentityID("11111111-1111-4111-8111-111111111111")
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: sender, Name: "Sender", CanonicalName: "sender", Lifetime: core.LifetimeSaved}, now)
	}); err != nil {
		t.Fatal(err)
	}
	request := core.RequestID("req_22222222-2222-4222-8222-222222222222")
	service := storage.NewRequestService(store, wallClock{})
	_, err := service.Enqueue(ctx, core.PrepareRequest{
		RequestID: request, AttemptID: "33333333-3333-4333-8333-333333333333", Kind: core.RequestKindRequest,
		Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &worker}, Recipient: &worker,
		Message: "Private pending Digest item", ExpiresAtMs: now + 60000, RetentionDays: 1, Wait: true,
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
	if _, err := store.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: worker, OwnerID: sender, SetterID: sender, UntilMs: now + 60000, NowMs: now}); err != nil {
		t.Fatal(err)
	}

}
