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

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestCheckOfAGonePaneMatchesNative pins native target.rs resolve_identity
// on both arms against a private tmux server: a member is bound in a pane,
// the pane is closed while the server lives, and 'check <name>' must then
// answer and store the same on both arms. A saved name is detached and "is
// not active"; a temporary one is retired and "was not found" (binding/
// observation.rs reconcile :142-149).
func TestCheckOfAGonePaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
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
	for _, scenario := range []struct{ name, save, message, stored string }{
		{"saved", "-s", "Identity 'Warm' is not active.", " after bindings=0 identities=1 retired=0"},
		{"temporary", "", "Identity 'Warm' was not found.", " after bindings=0 identities=1 retired=1"},
	} {
		results := map[string]string{}
		for _, rt := range runtimes {
			results[rt.name] = gonePaneCheckOutcome(t, ctx, bin, rt.executable, scenario.save, "pane gone")
			t.Logf("%s, %s: %s", scenario.name, rt.name, results[rt.name])
		}
		// The outcome quotes stdout (%q): the document's own quotes are
		// escaped in it.
		// The tmux commands of the check itself, counted on each arm: the
		// scoped list, then the server's own row for a pane that is not
		// listed (native tmux/mod.rs observe_snapshot :550-571).
		got := results["go"]
		if !strings.HasPrefix(got, "status=3 tmux=[list-panes display-message] ") || !strings.Contains(got, `\"code\":\"NAME_NOT_FOUND\"`) ||
			!strings.Contains(got, scenario.message) || !strings.Contains(got, " before bindings=1 ") ||
			!strings.HasSuffix(got, scenario.stored) {
			t.Errorf("%s: Go did not reconcile: %s", scenario.name, got)
		}
		if native, ok := results["native"]; ok && native != got {
			t.Errorf("%s\nGo:     %s\nnative: %s", scenario.name, got, native)
		}
	}
}

// TestCheckOfAnUnreachableServerMatchesNative is the same check when the
// member's tmux server cannot be asked: it has ended, its socket is hidden
// while its process lives, or its socket refuses this user. Each is one
// scoped list, which fails, and nothing after it on either arm; the failure
// is the classified tmux error or the socket denial, and nothing stored
// changes (native target.rs resolve_identity :147-153 to recipient_failure
// :167-196; no death probe on this path, tmux/binding.rs :279-285).
func TestCheckOfAnUnreachableServerMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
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
	for _, state := range []string{"dead server", "hidden socket", "denied socket"} {
		got := gonePaneCheckOutcome(t, ctx, bin, launcher, "-s", state)
		t.Logf("%s, go: %s", state, got)
		if !strings.HasPrefix(got, "status=1 tmux=[list-panes] ") || !strings.Contains(got, " before bindings=1 ") ||
			!strings.HasSuffix(got, " after bindings=1 identities=1 retired=0") {
			t.Errorf("%s: Go did not answer with one failed list and no write: %s", state, got)
		}
		// The denial has its own code; the other two are the classified
		// tmux failure.
		code := "RECONCILIATION_FAILED"
		if state == "denied socket" {
			code = "TMUX_PERMISSION_DENIED"
		}
		if !strings.Contains(got, `\"code\":\"`+code+`\"`) {
			t.Errorf("%s: Go's failure is not %s: %s", state, code, got)
		}
		if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
			want := gonePaneCheckOutcome(t, ctx, bin, native, "-s", state)
			t.Logf("%s, native: %s", state, want)
			if want != got {
				t.Errorf("%s\nGo:     %s\nnative: %s", state, got, want)
			}
		}
	}
}

// gonePaneCheckOutcome binds Warm in a pane of its own private server, ends
// the pane or makes the whole server unreachable (state), runs the check, and
// returns its status, the tmux commands it issued, its output with the
// server's socket masked, and what is stored before and after.
func gonePaneCheckOutcome(t *testing.T, ctx context.Context, bin, executable, save, state string) string {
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
	// The status is published by rename, so the poll never reads it half
	// written. $4 is empty for a temporary name.
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "bound", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
"$1" name Warm $4 > "$2.name" 2>&1; printf '%s\n' "$?" > "$2.name.status.tmp"
mv "$2.name.status.tmp" "$2.name.status"
IFS= read -r keep
`, "fixture", executable, steps, panePath, save},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		if data, err := os.ReadFile(steps + ".name.status"); err == nil {
			if status := strings.TrimSpace(string(data)); status != "0" {
				out, _ := os.ReadFile(steps + ".name")
				t.Fatalf("%s: bind status %s: %s", filepath.Base(executable), status, out)
			}
			break
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			t.Fatalf("%s: the bind never finished: %q", filepath.Base(executable),
				server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
		time.Sleep(25 * time.Millisecond)
	}
	stored := func() string {
		t.Helper()
		db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(root.Database))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		// A retired identity keeps its row; the mark is the durable state.
		var bindings, identities, retired int
		if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM bindings), (SELECT count(*) FROM identities),
			(SELECT count(*) FROM identities WHERE retired_at_ms IS NOT NULL)`).
			Scan(&bindings, &identities, &retired); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("bindings=%d identities=%d retired=%d", bindings, identities, retired)
	}
	before := stored()
	switch state {
	case "dead server":
		// End this test's own server, the one it started above.
		server.Run("kill-server")
		waitForPrivateFake(t, ctx, func() (bool, error) { return !server.Alive(), nil })
	case "hidden socket":
		// The server lives; its socket is moved aside for the check and
		// put back, so the server stays within this test's cleanup.
		hidden := server.Socket + ".hidden"
		if err := os.Rename(server.Socket, hidden); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Rename(hidden, server.Socket); err != nil {
				t.Error(err)
				// Never leave this test's own server out of reach.
				tmuxtest.Existing(t, hidden).Run("kill-server")
			}
		}()
	case "denied socket":
		// The server lives; its socket refuses every user for the check.
		if err := os.Chmod(server.Socket, 0); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Chmod(server.Socket, 0600); err != nil {
				t.Error(err)
			}
		}()
	default:
		// Close the bound pane on this test's own server; the session's
		// first window keeps the server alive.
		server.Run("kill-pane", "-t", pane.PaneID)
		if listed := server.Run("list-panes", "-a", "-F", "#{pane_id}"); strings.Contains(listed+"\n", pane.PaneID+"\n") || strings.TrimSpace(listed) == "" {
			t.Fatalf("the pane was not closed on a live server: %q", listed)
		}
	}
	// Only the check runs through the tracing tmux, so the trace is the
	// check's own commands.
	traced := filepath.Join(world, "traced")
	if err := os.Mkdir(traced, 0700); err != nil {
		t.Fatal(err)
	}
	trace := tmuxtest.TraceWrapper(t, traced)
	checkEnv := []string{"PATH=" + traced + ":" + clitest.ToolPath}
	for _, entry := range env {
		if !strings.HasPrefix(entry, "PATH=") {
			checkEnv = append(checkEnv, entry)
		}
	}
	result, err := clitest.RunSpec(ctx, ports.ProcessSpec{
		Path: executable, Args: []string{"check", "Warm", "--capture-only", "--json"}, Dir: world,
		Timeout: 20 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096, Env: clitest.RequireEnvironment(t, checkEnv),
	})
	if err != nil || result.Truncated {
		t.Fatalf("%s check: %v", filepath.Base(executable), err)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s tmux trace:\n%s", filepath.Base(executable), data)
	mask := strings.NewReplacer(server.Socket, "<socket>", world, "<world>")
	return fmt.Sprintf("status=%d tmux=%v stdout=%q stderr=%q before %s after %s", result.ExitCode,
		tmuxtest.TraceCommands(data), mask.Replace(strings.TrimSpace(string(result.Stdout))),
		mask.Replace(strings.TrimSpace(string(result.Stderr))), before, stored())
}
