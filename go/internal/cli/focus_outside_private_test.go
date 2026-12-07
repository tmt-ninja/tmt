//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestFocusFromOutsideThePaneMatchesNative runs focus on both arms from a
// process that is NOT inside the pane it names: only TMUX and TMUX_PANE say
// which pane invoked it, as for a tmux key-binding job or a hook. Native
// believes that claim once the pane is on the named server (tmux/caller.rs
// resolve :106-131, tmux/focus.rs invoker_client :114-169).
//
// Two scenarios, each on its own private tmux server per arm:
//   - order: with no client attached, a missing pane target is
//     PANE_NOT_FOUND, not the missing client (focus_command.rs run :131,
//     tmux/focus.rs focus_pane :174-189);
//   - focus: with a client on the caller's session, 'focus <name>' moves that
//     client to the member's pane; the whole document and the client's view
//     afterwards are compared.
func TestFocusFromOutsideThePaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	type runtimeCase struct{ name, executable string }
	runtimes := []runtimeCase{{"go", launcher}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native})
	}
	// The outcome quotes stdout (%q): the document's own quotes are escaped
	// in it.
	for _, scenario := range []struct{ name, want string }{
		{"order", `\"code\":\"PANE_NOT_FOUND\"`},
		{"focus", `\"focused\":{\"pane\":`},
	} {
		results := map[string]string{}
		for _, rt := range runtimes {
			results[rt.name] = focusFromOutsideOutcome(t, ctx, bin, rt.executable, scenario.name)
			t.Logf("%s, %s: %s", scenario.name, rt.name, results[rt.name])
		}
		if got := results["go"]; !strings.Contains(got, scenario.want) {
			t.Errorf("%s: Go = %s, want %s", scenario.name, got, scenario.want)
		}
		if native, ok := results["native"]; ok && native != results["go"] {
			t.Errorf("%s\nGo:     %s\nnative: %s", scenario.name, results["go"], native)
		}
	}
}

func focusFromOutsideOutcome(t *testing.T, ctx context.Context, bin, executable, scenario string) string {
	t.Helper()
	w := newFocusWorld(t)
	if _, err := os.Lstat(filepath.Join(bin, "tmux")); err != nil {
		if err := os.Symlink(w.tmux, filepath.Join(bin, "tmux")); err != nil {
			t.Fatal(err)
		}
	}
	caller := w.initialPane()
	member := w.newSession("crew")
	serverPID := w.tmuxText("display-message", "-p", "-t", caller, "#{pid}")
	session := strings.TrimPrefix(w.tmuxText("display-message", "-p", "-t", caller, "#{session_id}"), "$")
	nativeRoot, goRoot := filepath.Join(w.world, "unused-native"), w.state
	if flavor.NativeCompatible {
		nativeRoot, goRoot = w.state, filepath.Join(w.world, "unused-go")
	}
	// The process runs outside every pane; these two variables are its
	// whole claim to be the caller pane.
	run := func(args ...string) (int, string, string) {
		t.Helper()
		result, err := clitest.RunSpec(ctx, ports.ProcessSpec{
			Path: executable, Args: args, Dir: w.world, Timeout: 20 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096,
			Env: []string{"HOME=" + w.world, "XDG_CONFIG_HOME=" + filepath.Join(w.world, "config"),
				"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot, "PATH=" + bin + ":" + clitest.ToolPath,
				"TMUX=" + w.server.Socket + "," + serverPID + "," + session, "TMUX_PANE=" + caller},
		})
		if err != nil || result.Truncated {
			t.Fatalf("%s %v: %v", filepath.Base(executable), args, err)
		}
		return result.ExitCode, strings.TrimSpace(string(result.Stdout)), strings.TrimSpace(string(result.Stderr))
	}
	if code, out, diagnostic := run("add", member, "member", "--json"); code != 0 {
		t.Fatalf("%s add: exit %d %s %s", filepath.Base(executable), code, out, diagnostic)
	}
	if scenario == "order" {
		code, out, diagnostic := run("focus", "%9999", "--json")
		return fmt.Sprintf("status=%d stdout=%q stderr=%q clients=%d", code, out, diagnostic, len(w.views()))
	}
	client := w.attach("t")
	code, out, diagnostic := run("focus", "member", "--json")
	// The client's name is its private terminal, the one value masked.
	out = strings.ReplaceAll(out, client, "<client>")
	view := w.views()[client]
	return fmt.Sprintf("status=%d stdout=%q stderr=%q caller=%s member=%s view=%s", code, out, diagnostic, caller, member, view)
}
