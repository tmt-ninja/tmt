//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestFocusTmuxCommandsAgainstNative counts the tmux commands one focus
// issues on each arm. Native's tmux command counts are the contract, and
// focus is a DECLARED DIVERGENCE from it: the Go adapter keeps guards native
// does not have, and each is paid for in tmux commands. Both lists are
// literal, one per arm, so a change on either side fails here; nothing in
// this test accepts either list for the other arm.
//
// Each arm runs on its own private tmux server with every tmux call of the
// CLI traced (tmuxtest.TraceWrapper). The caller is outside the pane it
// names, as a key-binding job is: that is also the shape of the Ops return
// key, which shells out to 'tmt focus <board pane>' (extensions/tmt-ops
// effects.rs :487-497); Ops itself is not driven here.
//
// Native, read from source: the invoker is built from TMUX and TMUX_PANE
// alone (tmux/focus.rs from_environment :27-44); focus_pane :174-207 reads
// the target (display-message), the invoker's session (display-message) and
// the clients (list-clients), then issues one switch-client. A bound member
// is first resolved by one scoped list-panes (target.rs resolve_identity)
// and proved present by one more (host/driver.rs focus :346-368, status
// :232-261).
//
// Go, read from adapters/tmux/focus.go and cli/focus.go. Every command
// beyond native's belongs to a guard:
//   - linked or ambiguous row: paneSnapshot reads the invoking pane's row
//     and the target's (Discover, a display-message each);
//   - client process and second viewer: readClient and verifyUnsharedFocus
//     each list the clients;
//   - re-read before the action: checkFocus repeats the invoker's client
//     and the target's row, and cli/focus.go reads the client twice;
//   - conditional action: runPaneAction wraps the switch in if-shell;
//   - exact client after the action: clientAfter lists the clients again.
func TestFocusTmuxCommandsAgainstNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	launcher := cachedFixtureBuild(ctx, "../../cmd/tmt-go")
	if launcher.err != nil {
		t.Fatal(launcher.err)
	}
	type lists struct{ member, pane []string }
	arms := []struct {
		name, executable string
		want             lists
	}{{name: "Go", executable: launcher.path, want: lists{
		member: []string{
			// The invoking client, before storage (cli/focus.go focusClient).
			"display-message", "display-message", "list-clients",
			// The target's row (focusTarget).
			"display-message",
			// The invoking client again (focusTmux).
			"display-message", "display-message", "list-clients",
			// Re-read before the action (checkFocus): client, then target.
			"display-message", "display-message", "list-clients", "display-message",
			// Second viewer, the conditional action, the client after it.
			"list-clients", "if-shell", "list-clients",
		},
		pane: []string{
			"display-message", "display-message", "list-clients",
			// The pane target is resolved, then its row is read.
			"display-message", "display-message",
			"display-message", "display-message", "list-clients",
			"display-message", "display-message", "list-clients", "display-message",
			"list-clients", "if-shell", "list-clients",
		},
	}}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		arms = append(arms, struct {
			name, executable string
			want             lists
		}{name: "Rust", executable: native, want: lists{
			member: []string{"list-panes", "list-panes", "display-message", "display-message", "list-clients", "switch-client"},
			pane:   []string{"display-message", "list-panes", "display-message", "display-message", "list-clients", "switch-client"},
		}})
	}
	for _, arm := range arms {
		t.Run(arm.name, func(t *testing.T) {
			w := newFocusWorld(t)
			bin := filepath.Join(w.world, "traced-bin")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			trace := tmuxtest.TraceWrapper(t, bin)
			caller := w.initialPane()
			member := w.newSession("crew")
			spare := w.newSession("spare")
			serverPID := w.tmuxText("display-message", "-p", "-t", caller, "#{pid}")
			session := strings.TrimPrefix(w.tmuxText("display-message", "-p", "-t", caller, "#{session_id}"), "$")
			nativeRoot, goRoot := filepath.Join(w.world, "unused-native"), w.state
			if flavor.NativeCompatible {
				nativeRoot, goRoot = w.state, filepath.Join(w.world, "unused-go")
			}
			run := func(args ...string) string {
				t.Helper()
				result, err := clitest.RunSpec(ctx, ports.ProcessSpec{
					Path: arm.executable, Args: args, Dir: w.world, Timeout: 20 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096,
					Env: []string{"HOME=" + w.world, "XDG_CONFIG_HOME=" + filepath.Join(w.world, "config"),
						"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot, "PATH=" + bin + ":" + clitest.ToolPath,
						"TMUX=" + w.server.Socket + "," + serverPID + "," + session, "TMUX_PANE=" + caller},
				})
				if err != nil || result.Truncated || result.ExitCode != 0 {
					t.Fatalf("%s %v: exit %d, %v\n%s\n%s", arm.name, args, result.ExitCode, err, result.Stdout, result.Stderr)
				}
				return string(result.Stdout)
			}
			// Untraced: the member, which is also this arm's first use of the
			// server, so its one-time writes are in no traced row.
			run("add", member, "member", "--json")
			client := w.attach("t")
			traced := func(row string, want []string, args ...string) {
				t.Helper()
				if err := os.WriteFile(trace, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				out := run(args...)
				data, err := os.ReadFile(trace)
				if err != nil {
					t.Fatal(err)
				}
				issued := tmuxtest.TraceCommands(data)
				// The whole lists, verbatim, also when they are as expected.
				fmt.Fprintf(os.Stdout, "FOCUS_TMUX_COMMANDS %s %s (%d): %s\n", arm.name, row, len(issued), strings.Join(issued, " "))
				if !slices.Equal(issued, want) {
					t.Errorf("%s %s issued %d tmux commands:\n%s\nwant %d:\n%s\ntrace:\n%s\ndocument: %s", arm.name, row,
						len(issued), strings.Join(issued, " "), len(want), strings.Join(want, " "), data, out)
				}
			}
			traced("bound member", arm.want.member, "focus", "member", "--json")
			if view := w.views()[client]; !strings.Contains(view, member) {
				t.Errorf("%s: the client did not move to the member's pane %s: %s", arm.name, member, view)
			}
			// The client goes back to the caller's session: the invoker's
			// client is the one showing that session.
			w.tmuxText("switch-client", "-c", client, "-t", "=t:")
			traced("unbound pane", arm.want.pane, "focus", spare, "--json")
			if view := w.views()[client]; !strings.Contains(view, spare) {
				t.Errorf("%s: the client did not move to the pane %s: %s", arm.name, spare, view)
			}
		})
	}
}
