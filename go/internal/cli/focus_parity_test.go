//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// The Ops board's host actions, run as the board runs them: from a pane inside the member's
// private tmux server, with a real attached client. The swap is `focus <name> --into left
// --json` (tmt-ops effects.rs swap) and the jump is `focus <name> --json` (back.rs jump).
// The ops.e2e cases "dispatches authored j through real Core swaps" and "closes a --popup
// board after its jump" pass on native and time out on Go. This test compares the two
// runtimes' answers and the resulting pane slots, on the same private world for each.
func TestBoardFocusFromAPaneMatchesNative(t *testing.T) {
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script is required to provide an isolated terminal client")
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	client := regexp.MustCompile(`"client":"[^"]*"`)
	results := map[string]string{}
	for _, tc := range []struct{ name, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.executable == "" || (tc.name == "native" && !flavor.NativeCompatible) {
			continue
		}
		private := filepath.Join(world, tc.name)
		home := filepath.Join(private, "home")
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(private, "state")
		server := tmuxtest.Start(t) // asserts its socket is not the host default
		board := strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{pane_id}"))
		server.Run("split-window", "-h", "-d", "-t", board)
		member := strings.TrimSpace(server.Run("new-session", "-d", "-s", "crew", "-P", "-F", "#{pane_id}", "cat"))
		serverPID := strings.TrimSpace(server.Run("display-message", "-p", "-t", board, "#{pid}"))
		env := append(tmuxtest.GuardEnv(), "HOME="+home, tc.rootKey+"="+root,
			"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath)
		// `add` names the member's pane from outside it, as the e2e fixture's runJsonCli does.
		add := exec.CommandContext(ctx, tc.executable, "add", member, "auth-fix", "--json")
		add.Dir, add.Env = private, append(env, "TMUX="+server.Socket+","+serverPID+",0")
		if out, err := clitest.CombinedOutput(add); err != nil {
			t.Fatalf("%s add: %v %s", tc.name, err, out)
		}

		// The board pane runs both host actions and writes each answer and exit status.
		out := filepath.Join(private, "focus")
		words := []string{"env"}
		for _, value := range env {
			words = append(words, focusShellWord(value))
		}
		exe := strings.Join(append(words, focusShellWord(tc.executable)), " ")
		run := fmt.Sprintf(`cd %[1]s; %[2]s focus auth-fix --into left --json > %[3]s.swap 2>&1; echo "exit=$?" >> %[3]s.swap; `+
			`%[2]s focus auth-fix --json > %[3]s.jump 2>&1; echo "exit=$?" >> %[3]s.jump; touch %[3]s.done; exec cat`,
			focusShellWord(private), exe, focusShellWord(out))

		clientArgs := []string{tmuxPath, "-u", "-S", server.Socket, "attach-session", "-t", "=t:"}
		clientEnv := append(tmuxtest.Env(), "TERM=xterm-256color")
		if err := tmuxtest.CheckCommand(clientArgs[1:], clientEnv); err != nil {
			t.Fatal(err)
		}
		var attached *exec.Cmd
		if goruntime.GOOS == "darwin" {
			attached = exec.CommandContext(ctx, script, append([]string{"-q", "/dev/null"}, clientArgs...)...)
		} else {
			quoted := make([]string, len(clientArgs))
			for i, arg := range clientArgs {
				quoted[i] = focusShellWord(arg)
			}
			attached = exec.CommandContext(ctx, script, "-q", "-c", strings.Join(quoted, " "), "/dev/null")
		}
		attached.Env = clientEnv
		input, err := attached.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		attached.Stdout, attached.Stderr = io.Discard, io.Discard
		if err := attached.Start(); err != nil {
			t.Fatal(err)
		}
		waitFor := func(what string, ready func() bool) {
			t.Helper()
			tick := time.NewTicker(25 * time.Millisecond)
			defer tick.Stop()
			for !ready() {
				select {
				case <-ctx.Done():
					t.Fatalf("%s: %s did not happen: %s", tc.name, what, server.Run("capture-pane", "-p", "-t", board))
				case <-tick.C:
				}
			}
		}
		waitFor("an attached client", func() bool {
			return strings.TrimSpace(server.Run("list-clients", "-F", "#{client_name}")) != ""
		})
		server.Run("respawn-pane", "-k", "-t", board, run)
		waitFor("both host actions", func() bool {
			_, err := os.Stat(out + ".done")
			return err == nil
		})
		swap, err := os.ReadFile(out + ".swap")
		if err != nil {
			t.Fatal(err)
		}
		jump, err := os.ReadFile(out + ".jump")
		if err != nil {
			t.Fatal(err)
		}
		slots := server.Run("list-panes", "-a", "-F", "#{session_name}:#{window_index}.#{pane_index}=#{pane_id}")
		place := server.Run("list-clients", "-F", "#{session_name}:#{pane_id}")
		results[tc.name] = client.ReplaceAllString(fmt.Sprintf("swap: %s\njump: %s\nslots: %s\nclient: %s",
			strings.TrimSpace(string(swap)), strings.TrimSpace(string(jump)), strings.TrimSpace(slots), strings.TrimSpace(place)),
			`"client":"<client>"`)
		t.Logf("%s\n%s", tc.name, results[tc.name])
		_ = input.Close()
		_ = attached.Process.Kill() // the client is ours; the server goes at cleanup
		_ = attached.Wait()
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("board host actions differ\nGo:\n%s\nnative:\n%s", results["go"], native)
	}
}

func focusShellWord(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
