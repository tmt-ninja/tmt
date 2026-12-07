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
			results[rt.name] = gonePaneCheckOutcome(t, ctx, bin, rt.executable, scenario.save)
			t.Logf("%s, %s: %s", scenario.name, rt.name, results[rt.name])
		}
		// The outcome quotes stdout (%q): the document's own quotes are
		// escaped in it.
		got := results["go"]
		if !strings.HasPrefix(got, "status=3 ") || !strings.Contains(got, `\"code\":\"NAME_NOT_FOUND\"`) ||
			!strings.Contains(got, scenario.message) || !strings.Contains(got, " before bindings=1 ") ||
			!strings.HasSuffix(got, scenario.stored) {
			t.Errorf("%s: Go did not reconcile: %s", scenario.name, got)
		}
		if native, ok := results["native"]; ok && native != got {
			t.Errorf("%s\nGo:     %s\nnative: %s", scenario.name, got, native)
		}
	}
}

func gonePaneCheckOutcome(t *testing.T, ctx context.Context, bin, executable, save string) string {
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
	// Close the bound pane on this test's own server; the session's first
	// window keeps the server alive.
	server.Run("kill-pane", "-t", pane.PaneID)
	if listed := server.Run("list-panes", "-a", "-F", "#{pane_id}"); strings.Contains(listed+"\n", pane.PaneID+"\n") || strings.TrimSpace(listed) == "" {
		t.Fatalf("the pane was not closed on a live server: %q", listed)
	}
	result, err := clitest.RunSpec(ctx, ports.ProcessSpec{
		Path: executable, Args: []string{"check", "Warm", "--capture-only", "--json"}, Dir: world,
		Timeout: 20 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096, Env: clitest.RequireEnvironment(t, env),
	})
	if err != nil || result.Truncated {
		t.Fatalf("%s check: %v", filepath.Base(executable), err)
	}
	return fmt.Sprintf("status=%d stdout=%q stderr=%q before %s after %s", result.ExitCode,
		strings.TrimSpace(string(result.Stdout)), strings.TrimSpace(string(result.Stderr)), before, stored())
}
