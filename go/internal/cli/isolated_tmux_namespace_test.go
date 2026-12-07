package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestIsolatedFlavorWritesOnlyItsOwnTmuxNamespace is what protects a tmux
// server that the isolated binary shares with native tmt: after it binds two
// panes, reports the caller and sends one talk, no user option in native's
// namespaces ("@tmt." and the retired "@tmux-team.") exists at server,
// global, session, window or pane level; its own "@tmt-go." ones do.
//
// The real binary runs as a child against a private tmux server. Hosted CI
// only: it drives tmux.
func TestIsolatedFlavorWritesOnlyItsOwnTmuxNamespace(t *testing.T) {
	if flavor.NativeCompatible {
		t.Skip("the merged build's namespace is native's")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted CI only: this row drives a tmux server")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	server := tmuxtest.Start(t)
	format := func(spec string) string { return strings.TrimSpace(server.Run("display-message", "-p", spec)) }
	caller, pid := format("#{pane_id}"), format("#{pid}")
	callerTarget := format("#{session_name}:#{window_index}.#{pane_index}")
	member := strings.TrimSpace(server.Run("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", caller))
	memberTarget := strings.TrimSpace(server.Run("display-message", "-p", "-t", member, "#{session_name}:#{window_index}.#{pane_index}"))

	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(world, "home"), 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
		"TMT_GO_HOME=" + filepath.Join(world, "root"), "TMT_HOME=" + filepath.Join(world, "unused-native"),
		"PATH=" + clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C",
		"TMUX=" + server.Socket + "," + pid + ",0", "TMUX_PANE=" + caller,
	}
	run := func(args ...string) (int, string) {
		t.Helper()
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: build.path, Args: args, Dir: world, Env: env, Timeout: 30 * time.Second, MaxOut: 64 << 10,
		})
		text := "stdout " + strings.TrimSpace(string(result.Stdout)) + " stderr " + strings.TrimSpace(string(result.Stderr))
		if err != nil || result.Truncated {
			t.Fatalf("%q did not complete: %v, %s", args, err, text)
		}
		t.Logf("ISOLATED_TMUX_NAMESPACE %q exit=%d %s", args, result.ExitCode, text)
		return result.ExitCode, text
	}
	for _, args := range [][]string{
		{"add", callerTarget, "Sender", "--json"},
		{"add", memberTarget, "Worker", "--json"},
		{"whoami", "--json"},
	} {
		if status, text := run(args...); status != 0 {
			t.Fatalf("%q: exit %d, %s", args, status, text)
		}
	}
	// The member is a plain shell, so the talk is refused before it types
	// (RECIPIENT_NOT_AGENT) unless the flavor delivers to it; either way it
	// has resolved the target and read the server, which is what may write.
	if status, text := run("talk", "Worker", "namespace row", "--identity", "Sender", "--detach", "--json"); status != 0 && !strings.Contains(text, "RECIPIENT_NOT_AGENT") {
		t.Fatalf("talk: exit %d, %s", status, text)
	}

	// Every user option at every level of the server.
	var options []string
	collect := func(level string, args ...string) {
		for line := range strings.Lines(server.Run(append([]string{"show-options"}, args...)...)) {
			if name, _, _ := strings.Cut(strings.TrimSpace(line), " "); strings.HasPrefix(name, "@") {
				options = append(options, level+" "+name)
			}
		}
	}
	collect("server", "-s")
	collect("global-session", "-g")
	collect("global-window", "-gw")
	for session := range strings.Lines(server.Run("list-sessions", "-F", "#{session_id}")) {
		collect("session", "-t", strings.TrimSpace(session))
	}
	for window := range strings.Lines(server.Run("list-windows", "-a", "-F", "#{window_id}")) {
		collect("window", "-w", "-t", strings.TrimSpace(window))
	}
	for pane := range strings.Lines(server.Run("list-panes", "-a", "-F", "#{pane_id}")) {
		collect("pane", "-p", "-t", strings.TrimSpace(pane))
	}
	t.Logf("ISOLATED_TMUX_NAMESPACE options=%q", options)
	own := 0
	for _, option := range options {
		_, name, _ := strings.Cut(option, " ")
		switch {
		case strings.HasPrefix(name, "@tmt-go."):
			own++
		case strings.HasPrefix(name, "@tmt.") || strings.HasPrefix(name, "@tmux-team."):
			t.Errorf("an option in native's namespace: %s", option)
		default:
			t.Errorf("a user option outside the flavor's namespace: %s", option)
		}
	}
	if own == 0 {
		t.Errorf("no option in the flavor's own namespace after two bindings: %q", options)
	}
}
