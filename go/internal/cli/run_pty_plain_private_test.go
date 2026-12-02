package cli

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var ptyPlainPane = regexp.MustCompile(`\((?:%[0-9]+|pty_[0-9a-f]{32})\)`)

// TestRunPTYPlainProgramMatchesNative pins native pty.rs start and run.rs's
// built-in startup_live for a command no driver claims (CLI-27): a plain
// program and a basic driver run in a member and are admitted, then ended
// when they exit; a program that exits within startup_exit's second reports
// COMMAND_EXITED with its status. Every member is released and its
// supervisor socket gone before the row is read.
func TestRunPTYPlainProgramMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-pb-")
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
	modes := []string{"plain", "basic", "early"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			results[rt.name][mode] = ptyPlainOutcome(t, ctx, rt.executable, rt.rootKey, mode)
			t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
		}
	}
	want := map[string][]string{
		"plain": {"run=0 ", "started Member on host pty (<pane>)", "during=running/started/plain=waiter/owned/pty",
			"final=ended/ended/plain=-/owned/pty"},
		"basic": {"run=0 ", "during=running/started/plain=-/owned/pty", "final=ended/ended/plain=-/owned/pty"},
		"early": {"run=3 ", "The requested command ended during startup (exit status 3)"},
	}
	for mode, parts := range want {
		for _, part := range parts {
			if !strings.Contains(results["go"][mode], part) {
				t.Fatalf("Go run --host pty %s = %s; missing %q", mode, results["go"][mode], part)
			}
		}
	}
	if native, ok := results["native"]; ok {
		for _, mode := range modes {
			if native[mode] != results["go"][mode] {
				t.Fatalf("run --host pty %s\nGo:     %s\nnative: %s", mode, results["go"][mode], native[mode])
			}
		}
	}
}

func ptyPlainOutcome(t *testing.T, ctx context.Context, executable, rootKey, mode string) string {
	t.Helper()
	world, err := os.MkdirTemp("/tmp", "g2-pp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
	if err := os.Mkdir(filepath.Join(world, "alt"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(world, "waiter"), filepath.Join(world, "alt", "opencode")} {
		if err := os.WriteFile(path, []byte(plainWaiter), 0o700); err != nil {
			t.Fatal(err)
		}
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
	signal := filepath.Join(world, "p")
	program := map[string][]string{
		"plain": {filepath.Join(world, "waiter"), signal},
		"basic": {filepath.Join(world, "alt", "opencode"), signal},
		"early": {"/bin/sh", "-c", "exit 3"},
	}[mode]
	cmd := exec.CommandContext(ctx, executable, append([]string{"run", "--host", "pty", "--save", "--", "Member"}, program...)...)
	cmd.Dir = world
	env := clitest.RequireEnvironment(t, invoke.OverlayEnv(tmuxtest.GuardEnv(), []string{
		"HOME=" + filepath.Join(world, "home"), rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir,
		"PATH=" + clitest.ToolPath, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=",
	}))
	cmd.Env = env
	// Registered after the world's removal, so it runs first: a failed row
	// still releases its program and waits for the supervisor socket to go.
	socketsGone := func() (bool, error) {
		entries, err := os.ReadDir(filepath.Join(root.Dir, "pty"))
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".sock") {
				return false, nil
			}
		}
		return true, nil
	}
	// A supervisor keeps its ended terminal for a relaunch until Core closes
	// it (native supervisor.rs Control::Close), so each row removes its own.
	closeMember := func(ctx context.Context) {
		if !pathExists(root.Database) {
			return
		}
		// Native closes a kept member terminal with rm --force; stop --close
		// refuses an ended plain member (no recorded agent session).
		remove := exec.CommandContext(ctx, executable, "rm", "Member", "--force")
		remove.Dir, remove.Env = world, env
		if out, err := clitest.CombinedOutput(remove); err != nil {
			t.Logf("%s rm Member --force: %v %s", filepath.Base(executable), err, out)
		}
	}
	t.Cleanup(func() {
		_ = os.WriteFile(signal+".go", nil, 0o600)
		release, stop := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer stop()
		for gone, _ := socketsGone(); !gone && release.Err() == nil; gone, _ = socketsGone() {
			closeMember(release)
			select {
			case <-release.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		if gone, _ := socketsGone(); !gone {
			t.Errorf("%s %s: a member supervisor socket remains in %s", filepath.Base(executable), mode, root.Dir)
		}
	})
	out, err := clitest.CombinedOutput(cmd)
	t.Logf("%s %s outer: %s", filepath.Base(executable), mode, out)
	status := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		status = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	during := ""
	if mode != "early" {
		ready, stop := context.WithTimeout(ctx, 10*time.Second)
		for !pathExists(signal+".ready") && ready.Err() == nil {
			select {
			case <-ready.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		stop()
		if !pathExists(signal + ".ready") {
			entries, _ := os.ReadDir(filepath.Join(root.Dir, "pty"))
			for _, entry := range entries {
				data, _ := os.ReadFile(filepath.Join(root.Dir, "pty", entry.Name()))
				if !strings.HasSuffix(entry.Name(), ".sock") {
					t.Logf("pty/%s: %q", entry.Name(), data)
				}
			}
			t.Fatalf("%s %s: the program never ran; session %s", filepath.Base(executable), mode, plainSessionRow(t, ctx, root))
		}
		during = plainSessionRow(t, ctx, root) + "/" + ptyPlainTransport(t, ctx, root)
		if err := os.WriteFile(signal+".go", nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The program ends and its row is read, then its member is removed and
	// its supervisor gone.
	final := "none"
	if mode == "early" && pathExists(root.Database) {
		final = plainSessionRow(t, ctx, root) + "/" + ptyPlainTransport(t, ctx, root)
	}
	if mode != "early" {
		ended, stop := context.WithTimeout(ctx, 10*time.Second)
		row := plainSessionRow(t, ctx, root)
		for !strings.HasPrefix(row, "ended/") && ended.Err() == nil {
			select {
			case <-ended.Done():
			case <-time.After(25 * time.Millisecond):
			}
			row = plainSessionRow(t, ctx, root)
		}
		stop()
		if !strings.HasPrefix(row, "ended/") {
			t.Fatalf("%s %s: the released program's session did not end: %s (during %s)", filepath.Base(executable), mode, row, during)
		}
		final = row + "/" + ptyPlainTransport(t, ctx, root)
		// The session row can end before the supervisor records the
		// program's exit; until then both runtimes observe the member as
		// unknown (native snapshot_from verify_pair) and rm refuses. Wait
		// for the host to report the end, as TestRemoveKeptBuiltinMemberMatchesNative does.
		waitPTYMemberEnded(t, ctx, root, filepath.Base(executable)+" "+mode)
		closeMember(ctx)
	}
	waitForPrivateFake(t, ctx, socketsGone)
	text := strings.Join(strings.Fields(string(out)), " ")
	text = strings.ReplaceAll(text, filepath.Base(executable)+":", "<tmt>:")
	text = ptyPlainPane.ReplaceAllString(text, "(<pane>)")
	return "run=" + strconv.Itoa(status) + " " + text + " during=" + during + " final=" + final
}

// waitPTYMemberEnded waits, bounded, until the member's supervisor reports
// its program ended.
func waitPTYMemberEnded(t *testing.T, ctx context.Context, root home.Root, label string) {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	var paneID string
	err = db.QueryRowContext(ctx, `SELECT pane_id FROM bindings`).Scan(&paneID)
	_ = db.Close()
	if err != nil {
		t.Fatalf("%s: no member binding: %v", label, err)
	}
	host, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	for {
		pane, err := pty.ObservePane(host, root, paneID)
		if err == nil && !pane.Running {
			return
		}
		if host.Err() != nil {
			t.Fatalf("%s: the host never reported the ended member: running %t, %v", label, pane.Running, err)
		}
		select {
		case <-host.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func ptyPlainTransport(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var transport string
	if err := db.QueryRowContext(ctx, `SELECT transport FROM bindings`).Scan(&transport); err != nil {
		return "none"
	}
	return transport
}
