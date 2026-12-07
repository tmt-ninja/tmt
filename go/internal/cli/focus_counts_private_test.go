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
// Both lists were observed in run 47839975072 and are pinned as observed.
//
// Native (tmux/focus.rs focus_pane :174-207; the invoker is built from TMUX
// and TMUX_PANE alone, from_environment :27-44, so no command checks the
// claim): the target is read (display-message), the invoker's session is
// read (display-message), the clients are listed, and one switch-client
// follows. Before that a bound member is resolved by one scoped list-panes
// and proved present by one more (target.rs resolve_identity, host/driver.rs
// focus :346-368); an unbound pane is resolved by a display-message, the
// server ID is read (show-options) and the pane's row is listed.
//
// Go (adapters/tmux/focus.go, cli/focus.go) issues five more for each row.
// Its target and session reads stand where native's do; every other
// command belongs to a guard native does not have:
//   - linked or ambiguous row, and the claimed server PID: the invoking
//     pane's own row is listed (paneSnapshot through invokerPane);
//   - re-read before the action (checkFocus): the session, the invoking
//     pane's row, the clients and the target's row are read again;
//   - second viewer (verifyUnsharedFocus): the clients are listed again;
//   - conditional action (runPaneAction): the switch runs inside if-shell,
//     in place of native's bare switch-client, no extra command;
//   - exact client after the action (clientAfter): one more list-clients.
//
// The client-process guard reads the kernel, not tmux.
//
// For a pane target both arms find or initialize the server's ID before the
// pane's row is listed (native tmux/mod.rs ensure_server_id_on :454-510; Go
// Client.EnsureServerID): one show-options on a server that has its ID, and
// on a server never used before a set-option and a second show-options. The
// "first use" row is that case; its lists are written from source and not
// yet observed.
func TestFocusTmuxCommandsAgainstNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	launcher := cachedFixtureBuild(ctx, "../../cmd/tmt-go")
	if launcher.err != nil {
		t.Fatal(launcher.err)
	}
	type lists struct{ member, pane, first []string }
	arms := []struct {
		name, executable string
		want             lists
	}{{name: "Go", executable: launcher.path, want: lists{
		member: []string{
			"list-panes",      // the target's row
			"display-message", // the invoker's session
			"list-panes",      // Go only: the invoking pane's row (linked row, claimed server PID)
			"list-clients",    // the invoking client
			"display-message", // Go only: re-read, the session
			"list-panes",      // Go only: re-read, the invoking pane's row
			"list-clients",    // Go only: re-read, the client
			"list-panes",      // re-read, the target's row (native's second list is its presence probe)
			"list-clients",    // Go only: second viewer
			"if-shell",        // the action, conditional (native: switch-client)
			"list-clients",    // Go only: the exact client after
		},
		pane: []string{
			"display-message", // the pane target is resolved
			"show-options",    // the server's ID
			"list-panes",      // the target's row
			"display-message", // the invoker's session
			"list-panes",      // Go only: the invoking pane's row
			"list-clients",    // the invoking client
			"display-message", // Go only: re-read, the session
			"list-panes",      // Go only: re-read, the invoking pane's row
			"list-clients",    // Go only: re-read, the client
			"list-panes",      // Go only: re-read, the target's row
			"list-clients",    // Go only: second viewer
			"if-shell",        // the action, conditional
			"list-clients",    // Go only: the exact client after
		},
		// The pane row with the server's first use: no ID, set, read back.
		first: []string{"display-message", "show-options", "set-option", "show-options", "list-panes", "display-message",
			"list-panes", "list-clients", "display-message", "list-panes", "list-clients", "list-panes", "list-clients",
			"if-shell", "list-clients"},
	}}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		arms = append(arms, struct {
			name, executable string
			want             lists
		}{name: "Rust", executable: native, want: lists{
			// Resolve, presence probe, target, session, clients, action.
			member: []string{"list-panes", "list-panes", "display-message", "display-message", "list-clients", "switch-client"},
			// Resolve, server ID, the pane's row, target, session, clients, action.
			pane: []string{"display-message", "show-options", "list-panes", "display-message", "display-message", "list-clients", "switch-client"},
			first: []string{"display-message", "show-options", "set-option", "show-options", "list-panes", "display-message",
				"display-message", "list-clients", "switch-client"},
		}})
	}
	for _, arm := range arms {
		for _, firstUse := range []bool{false, true} {
			name := arm.name
			if firstUse {
				name += " first use"
			}
			t.Run(name, func(t *testing.T) {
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
				if !firstUse {
					run("add", member, "member", "--json")
				}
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
				if firstUse {
					// No command of this arm has reached the server yet.
					traced("unbound pane, first use", arm.want.first, "focus", spare, "--json")
					if view := w.views()[client]; !strings.Contains(view, spare) {
						t.Errorf("%s: the client did not move to the pane %s: %s", arm.name, spare, view)
					}
					return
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
}
