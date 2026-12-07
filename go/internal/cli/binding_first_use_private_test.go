package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestTwoFirstBindsOnAFreshServerMatchNative pins native
// ensure_server_id_on (tmux/mod.rs:454-506) through the command: two binds
// released together in two panes of a private tmux server that has no
// server ID yet both succeed, on both arms, under one server ID. The loser
// of the set-only-if-unset race adopts the winner's ID; before this, Go's
// bind answered "Could not verify the identity binding." for it. The race
// itself is forced in adapters/tmux TestTwoFirstCommandsAgreeOnOneServerID;
// here each round only gives it the chance, and the outcome is required
// either way. Hosted witness: claude-channel.e2e 'a direct dispatch to an
// opted-in session uses the channel, or reports it unavailable, never paste'.
func TestTwoFirstBindsOnAFreshServerMatchNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable string }
	runtimes := []runtimeCase{{"go", launcher}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native})
	}
	const want = "Left=0 Right=0 bindings=2 servers=1"
	for _, rt := range runtimes {
		for round := range 4 {
			if got := firstUseBindOutcome(t, ctx, bin, rt.executable); got != want {
				t.Errorf("%s, round %d: %s, want %s", rt.name, round, got, want)
			}
		}
	}
}

func firstUseBindOutcome(t *testing.T, ctx context.Context, bin, executable string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath)
	if flavor.NativeCompatible {
		env = append(env, "TMT_HOME="+root.Dir)
	}
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"Left", "Right"}
	panes := map[string]string{}
	for _, name := range names {
		pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: name, Dir: world,
			Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
: > "$2.$4.ready"
until [ -e "$2.go" ]; do :; done
"$1" name "$4" -s > "$2.$4.out" 2>&1; printf '%s\n' "$?" > "$2.$4.status.tmp"
mv "$2.$4.status.tmp" "$2.$4.status"
IFS= read -r keep
`, "fixture", executable, steps, panePath, name},
				Env: clitest.RequireEnvironment(t, env)}})
		if err != nil {
			t.Fatal(err)
		}
		panes[name] = pane.PaneID
	}
	wait := func(path, what string) string {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for {
			if data, err := os.ReadFile(path); err == nil {
				return strings.TrimSpace(string(data))
			}
			if ctx.Err() != nil || time.Now().After(deadline) {
				t.Fatalf("%s: %s never happened: Left %q Right %q", filepath.Base(executable), what,
					server.Run("capture-pane", "-p", "-t", panes["Left"]), server.Run("capture-pane", "-p", "-t", panes["Right"]))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	for _, name := range names {
		wait(steps+"."+name+".ready", name+"'s pane")
	}
	// The premise: nothing has given this server an ID yet.
	if id := strings.TrimSpace(server.Run("show-options", "-s", "-q", "-v", tmux.ServerIDOption)); id != "" {
		t.Fatalf("the fresh server already has an ID: %q", id)
	}
	// Both panes spin on this file, so both binds start together. Each
	// publishes its status by rename, so a poll never reads it half written.
	if err := os.WriteFile(steps+".go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, name := range names {
		status := wait(steps+"."+name+".status", name+"'s bind")
		if status != "0" {
			out, _ := os.ReadFile(steps + "." + name + ".out")
			t.Logf("%s %s: %s", filepath.Base(executable), name, strings.TrimSpace(string(out)))
		}
		statuses = append(statuses, name+"="+status)
	}
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(root.Database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var bindings, servers int
	if err := db.QueryRowContext(ctx, `SELECT count(*), count(DISTINCT server_id) FROM bindings`).Scan(&bindings, &servers); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s bindings=%d servers=%d", strings.Join(statuses, " "), bindings, servers)
}
