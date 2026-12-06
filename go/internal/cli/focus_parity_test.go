//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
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
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	clientName := regexp.MustCompile(`"client":"[^"]*"`)

	for _, scenario := range []string{"left_swap", "popup_jump"} {
		t.Run(scenario, func(t *testing.T) {
			results := make(map[string]string)
			for _, arm := range []struct{ name, executable, rootKey string }{
				{"go", launcher, flavor.EnvHome},
				{"native", native, "TMT_HOME"},
			} {
				if arm.executable == "" || arm.name == "native" && !flavor.NativeCompatible {
					continue
				}
				t.Run(arm.name, func(t *testing.T) {
					world := t.TempDir()
					privateHome := filepath.Join(world, "home")
					if err := os.MkdirAll(privateHome, 0o700); err != nil {
						t.Fatal(err)
					}
					server := tmuxtest.Start(t)
					board := strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{pane_id}"))
					var left string
					if scenario == "left_swap" {
						left = strings.TrimSpace(server.Run("split-window", "-h", "-b", "-d", "-t", board, "-P", "-F", "#{pane_id}"))
						leftX := strings.TrimSpace(server.Run("display-message", "-p", "-t", left, "#{pane_left}"))
						boardX := strings.TrimSpace(server.Run("display-message", "-p", "-t", board, "#{pane_left}"))
						if left == board || leftX != "0" || boardX == "0" || boardX == "" {
							t.Fatalf("expected a real left neighbour, got left %q at %q and board %q at %q", left, leftX, board, boardX)
						}
					}
					member := strings.TrimSpace(server.Run("new-session", "-d", "-s", "crew", "-P", "-F", "#{pane_id}", "cat"))
					serverPID := strings.TrimSpace(server.Run("display-message", "-p", "-t", board, "#{pid}"))
					env := append(tmuxtest.GuardEnv(), "HOME="+privateHome, arm.rootKey+"="+filepath.Join(world, "state"),
						"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "PATH="+clitest.ToolPath)
					add := exec.CommandContext(ctx, arm.executable, "add", member, "auth-fix", "--json")
					add.Dir, add.Env = world, append(env, "TMUX="+server.Socket+","+serverPID+",0")
					if out, err := clitest.CombinedOutput(add); err != nil {
						t.Fatalf("add: %v %s", err, out)
					}

					attachBoardFocusClient(t, ctx, script, tmuxPath, server, env, scenario == "left_swap")
					client := strings.TrimSpace(server.Run("list-clients", "-F", "#{client_name}"))
					place := func() string {
						return strings.TrimSpace(server.Run("list-clients", "-F", "#{session_name}:#{pane_id}"))
					}
					if got := place(); got != "t:"+board {
						t.Fatalf("initial client place = %q, want the board %q", got, board)
					}
					before := boardFocusSlots(t, server)

					output, status := filepath.Join(world, "focus.json"), filepath.Join(world, "focus.status")
					words := []string{"env"}
					for _, value := range env {
						words = append(words, focusShellWord(value))
					}
					words = append(words, focusShellWord(arm.executable), "focus", "auth-fix", "--json")
					if scenario == "left_swap" {
						words = append(words, "--into", "left")
					}
					command := fmt.Sprintf("cd %s && %s > %s 2>&1; printf '%%s\\n' \"$?\" > %s",
						focusShellWord(world), strings.Join(words, " "), focusShellWord(output), focusShellWord(status))
					if scenario == "left_swap" {
						server.Run("respawn-pane", "-k", "-t", board, command+"; exec cat")
					} else {
						popup := "unset TMUX_PANE; test -n \"$TMUX\" || exit 96; " + command
						server.Run("display-popup", "-c", client, "-E", popup)
					}
					waitBoardFocus(t, ctx, func() bool {
						raw, err := os.ReadFile(status)
						return err == nil && len(raw) > 0
					}, "focus result")
					raw, err := os.ReadFile(output)
					if err != nil {
						t.Fatal(err)
					}
					exit, err := os.ReadFile(status)
					if err != nil || strings.TrimSpace(string(exit)) != "0" {
						t.Fatalf("focus exit = %q (%v), output: %s", exit, err, raw)
					}
					var reply map[string]json.RawMessage
					if err := json.Unmarshal(raw, &reply); err != nil {
						t.Fatalf("focus JSON: %v: %s", err, raw)
					}

					wantSlots := maps.Clone(before)
					wantPlace := "crew:" + member
					if scenario == "left_swap" {
						assertBoardFocusPane(t, reply["swapped"], member)
						assertBoardFocusPane(t, reply["with"], left)
						wantSlots[member], wantSlots[left] = before[left], before[member]
						wantPlace = "t:" + board
					} else {
						assertBoardFocusPane(t, reply["focused"], member)
					}
					if got := boardFocusSlots(t, server); !maps.Equal(got, wantSlots) {
						t.Fatalf("pane slots = %v, want %v", got, wantSlots)
					}
					if got := place(); got != wantPlace {
						t.Fatalf("client place = %q, want %q", got, wantPlace)
					}
					results[arm.name] = clientName.ReplaceAllString(strings.TrimSpace(string(raw)), `"client":"<client>"`)
				})
			}
			if nativeResult, ok := results["native"]; ok && results["go"] != nativeResult {
				t.Fatalf("focus answers differ\nGo: %s\nnative: %s", results["go"], nativeResult)
			}
		})
	}
}

func attachBoardFocusClient(t *testing.T, ctx context.Context, script, tmuxPath string, server *tmuxtest.Server, env []string, control bool) {
	t.Helper()
	args := []string{tmuxPath, "-u"}
	if control {
		// The unchanged Ops E2E uses a piped control client, with no tty.
		args = append(args, "-C")
	}
	args = append(args, "-S", server.Socket, "attach-session", "-t", "=t:")
	env = append(append([]string(nil), env...), "TERM=xterm-256color")
	if err := tmuxtest.CheckCommand(args[1:], env); err != nil {
		t.Fatal(err)
	}
	var attached *exec.Cmd
	if control {
		attached = exec.CommandContext(ctx, tmuxPath, args[1:]...)
	} else if goruntime.GOOS == "darwin" {
		attached = exec.CommandContext(ctx, script, append([]string{"-q", "/dev/null"}, args...)...)
	} else {
		for i, arg := range args {
			args[i] = focusShellWord(arg)
		}
		attached = exec.CommandContext(ctx, script, "-q", "-c", strings.Join(args, " "), "/dev/null")
	}
	attached.Env = env
	input, err := attached.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	attached.Stdout, attached.Stderr = io.Discard, io.Discard
	if err := clitest.Start(attached); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = input.Close()
		_ = attached.Process.Kill() // Only the private client started above.
		_ = attached.Wait()
	})
	waitBoardFocus(t, ctx, func() bool {
		return strings.TrimSpace(server.Run("list-clients", "-F", "#{client_name}")) != ""
	}, "an attached client")
}

func boardFocusSlots(t *testing.T, server *tmuxtest.Server) map[string]string {
	t.Helper()
	slots := make(map[string]string)
	rows := server.Run("list-panes", "-a", "-F", "#{pane_id} #{session_name}:#{window_id}.#{pane_index}")
	for line := range strings.SplitSeq(strings.TrimSpace(rows), "\n") {
		id, slot, ok := strings.Cut(line, " ")
		if !ok || id == "" || slot == "" || slots[id] != "" {
			t.Fatalf("invalid pane slot row %q", line)
		}
		slots[id] = slot
	}
	return slots
}

func assertBoardFocusPane(t *testing.T, raw json.RawMessage, want string) {
	t.Helper()
	var pane focusPaneDocument
	if err := json.Unmarshal(raw, &pane); err != nil || pane.Pane != want {
		t.Fatalf("focus pane = %s (%v), want %q", raw, err, want)
	}
}

func waitBoardFocus(t *testing.T, ctx context.Context, ready func() bool, what string) {
	t.Helper()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("%s did not happen: %v", what, ctx.Err())
		case <-tick.C:
		}
	}
}

func focusShellWord(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
