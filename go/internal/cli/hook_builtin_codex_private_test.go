package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestCodexBuiltinHooksMatchNative pins native provider_hook_command
// observed_hook_pane for Codex callbacks inside a built-in member:
// Host::for_verified_caller resolves the member (host::pty::caller) when
// TMT_PTY_PANE and TMT_PTY_SOCKET are set, so the embedded Codex lifecycle
// admits, ends, resumes and refuses a stale end on the member's binding as
// on tmux. The provider is the private fake Codex hook fixture.
func TestCodexBuiltinHooksMatchNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-cb-")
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
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = builtinCodexHooksOutcome(t, ctx, rt.name, rt.executable, rt.rootKey, bin)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	for _, part := range []string{"start=running/started/1", "end=unknown/ended/1", "resume=running/resumed/2",
		"stale-end=running/resumed/2", "final=ended"} {
		if !strings.Contains(results["go"], part) {
			t.Fatalf("Go Codex callbacks inside the built-in member = %s; missing %q", results["go"], part)
		}
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("Codex built-in hooks\nGo:     %s\nnative: %s", results["go"], native)
	}
}

func builtinCodexHooksOutcome(t *testing.T, ctx context.Context, runtimeName, executable, rootKey, bin string) string {
	t.Helper()
	world, err := os.MkdirTemp("/tmp", "g2-hx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
	providerHome := filepath.Join(world, "codex-home")
	if err := os.Mkdir(providerHome, 0o700); err != nil {
		t.Fatal(err)
	}
	// As on tmux, the provider home already owns a Stop hook, so the launch
	// adds only the Digest Stop callback (native digest.rs compose).
	installPrivateCodexStop(t, providerHome, executable)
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
	env := clitest.RequireEnvironment(t, invoke.OverlayEnv(tmuxtest.GuardEnv(), []string{
		"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
		rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir,
		"PATH=" + bin + ":" + clitest.ToolPath, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=", "TMT_EXECUTABLE=" + executable,
		"CODEX_HOME=" + providerHome, "TMT_GO_CODEX_HOOK_FIXTURE=" + world,
	}))
	socketGone := func() bool {
		entries, _ := os.ReadDir(filepath.Join(root.Dir, "pty"))
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".sock") {
				return false
			}
		}
		return true
	}
	query := func(ctx context.Context, sqlText string, dest ...any) {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			return
		}
		defer db.Close()
		_ = db.QueryRowContext(ctx, sqlText).Scan(dest...)
	}
	send := func(ctx context.Context, text string) {
		var paneID string
		query(ctx, `SELECT pane_id FROM bindings`, &paneID)
		if pane, err := pty.ObservePane(ctx, root, paneID); err == nil {
			_, _ = pty.DeliverPane(ctx, root, pane, text, 50*time.Millisecond)
		}
	}
	// row is the member's runtime state, last transition, provider thread
	// (1 or 2 for the fixture's two threads) and any recorded start refusal
	// (native record_start_refusal).
	row := func(ctx context.Context) string {
		var state, transition, session, refusal sql.NullString
		query(ctx, `SELECT runtime_state, last_transition, observed_provider_session_id, runtime_start_refusal FROM bindings`,
			&state, &transition, &session, &refusal)
		thread := "none"
		switch session.String {
		case "60000000-0000-4000-8000-000000000001":
			thread = "1"
		case "60000000-0000-4000-8000-000000000002":
			thread = "2"
		}
		text := state.String + "/" + transition.String + "/" + thread
		if refusal.Valid {
			text += "/refused:" + builtinHookMask.ReplaceAllString(refusal.String, "<id>")
		}
		return text
	}
	supervisor := 0
	closeMember := func(ctx context.Context) {
		cmd := exec.CommandContext(ctx, executable, "rm", "Worker", "--force")
		cmd.Dir, cmd.Env = world, env
		_, _ = clitest.CombinedOutput(cmd)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		gone := func() bool {
			if supervisor <= 0 {
				return true
			}
			observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(cleanup, supervisor)
			return err == nil && observed.State == runtime.Gone
		}
		for (!socketGone() || !gone()) && cleanup.Err() == nil {
			if !socketGone() {
				send(cleanup, "quit")
				closeMember(cleanup)
			}
			select {
			case <-cleanup.Done():
			case <-time.After(50 * time.Millisecond):
			}
		}
		if !socketGone() || !gone() {
			t.Errorf("%s: LEAK: member supervisor pid %d (socket gone %v) in %s", runtimeName, supervisor, socketGone(), root.Dir)
		}
	})
	cmd := exec.CommandContext(ctx, executable, "run", "--host", "pty", "--save", "--", "Worker", "codex")
	cmd.Dir, cmd.Env = world, env
	out, err := clitest.CombinedOutput(cmd)
	t.Logf("%s run: %v %s", runtimeName, err, out)
	query(ctx, `SELECT server_pid FROM bindings`, &supervisor)
	wait := func(name string) []byte {
		t.Helper()
		path := filepath.Join(world, name)
		deadline, stop := context.WithTimeout(ctx, 15*time.Second)
		defer stop()
		for deadline.Err() == nil {
			if data, err := os.ReadFile(path); err == nil {
				return data
			}
			select {
			case <-deadline.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		t.Fatalf("%s: fake Codex never reported %s (binding %s)", runtimeName, name, row(ctx))
		return nil
	}
	wait("provider-ready")
	mask := func(data []byte) string {
		text := strings.Join(strings.Fields(string(data)), " ")
		text = strings.ReplaceAll(text, world, "<world>")
		return builtinHookMask.ReplaceAllString(text, "<id>")
	}
	var b strings.Builder
	for _, stage := range []string{"start", "end", "resume", "stale-end"} {
		send(ctx, stage)
		output := wait(stage)
		b.WriteString(stage + "=" + row(ctx) + " [" + mask(output) + "] ")
		// PROBE (not for merge): the launch learning row after each stage.
		var status, step, reason, detail, transition sql.NullString
		query(ctx, `SELECT status, step, reason, detail, provider_transition FROM launch_observations`,
			&status, &step, &reason, &detail, &transition)
		t.Logf("%s probe %s: launch_observations status=%s step=%s reason=%s detail=%s transition=%s",
			runtimeName, stage, status.String, step.String, reason.String, detail.String, transition.String)
		var ownerPID, runtimePID, launchOwnerPID sql.NullInt64
		query(ctx, `SELECT owner_pid FROM launch_observations`, &ownerPID)
		query(ctx, `SELECT runtime_pid, launch_owner_pid FROM bindings`, &runtimePID, &launchOwnerPID)
		chain := ""
		for pid := runtimePID.Int64; pid > 1 && len(chain) < 600; {
			out, _ := exec.CommandContext(ctx, "/bin/ps", "-o", "ppid=,comm=", "-p", fmt.Sprint(pid)).Output()
			fields := strings.Fields(string(out))
			if len(fields) < 2 {
				chain += fmt.Sprintf(" %d:gone", pid)
				break
			}
			chain += fmt.Sprintf(" %d:%s", pid, filepath.Base(fields[1]))
			next, _ := strconv.ParseInt(fields[0], 10, 64)
			pid = next
		}
		ownerAlive := exec.CommandContext(ctx, "/bin/kill", "-0", fmt.Sprint(ownerPID.Int64)).Run() == nil
		t.Logf("%s probe %s: owner=%d alive=%v binding launch_owner=%d runtime=%d chain:%s",
			runtimeName, stage, ownerPID.Int64, ownerAlive, launchOwnerPID.Int64, runtimePID.Int64, chain)
	}
	send(ctx, "quit")
	final := "unknown"
	ended, stop := context.WithTimeout(ctx, 15*time.Second)
	for ended.Err() == nil {
		var state string
		query(ended, `SELECT runtime_state FROM bindings`, &state)
		if state == "ended" {
			final = state
			break
		}
		select {
		case <-ended.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	stop()
	return b.String() + "final=" + final
}
