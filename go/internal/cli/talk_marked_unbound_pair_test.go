package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestTalkToAMarkedUnboundPaneMatchesNative pairs a talk to a raw pane of the
// caller's own tmux server in three states of that pane:
//
//   - unmarked: never bound. Both arms take the Pane route: the request is
//     stored and the frame pasted.
//   - a stale marker: the pane was bound, then its process was replaced
//     (respawn-pane), so the binding no longer names the pane's process and
//     the pane still carries the binding's marker.
//   - a marker without a binding: the same pane, given a fresh process once
//     more after the first talk has reconciled that binding away.
//
// Native reconciles before choosing the route (binding/observation.rs:
// pane_presence). Both arms must store and deliver a raw-pane request
// once no binding remains, including when an old marker still exists.
//
// // The fake answers one frame and exits, so a pane that received a frame is
// given a new process before it is used again.
//
// The panes run the shared compiled fake provider, which answers a pasted
// frame through the CLI: a completed result is the proof that a frame
// reached the pane.
func TestTalkToAMarkedUnboundPaneMatchesNative(t *testing.T) {
	identifier := regexp.MustCompile(`req_[0-9a-f-]{36}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|v2_[A-Za-z0-9_-]+|\b1[0-9]{12}\b`)
	rows := map[string]map[string]string{}
	for _, implementation := range []struct{ name, path string }{
		{"Go", ""}, {"Rust", os.Getenv("TMT_GO_PARITY_NATIVE")},
	} {
		t.Run(implementation.name, func(t *testing.T) {
			native := implementation.name == "Rust"
			if native && (implementation.path == "" || !flavor.NativeCompatible) {
				t.Skip("nativecompat oracle not configured")
			}
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			nativeRoot, goRoot := filepath.Join(world, "unused-native"), root.Dir
			if flavor.NativeCompatible {
				nativeRoot, goRoot = root.Dir, filepath.Join(world, "unused-go")
			}
			bin := filepath.Join(world, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			launcher, codex := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
			for _, build := range [][2]string{{launcher, "../../cmd/tmt-go"}, {codex, "../../test/fixtures/fakeprovider"}} {
				buildPrivateFixture(t, t.Context(), build[0], build[1])
			}
			executable := launcher
			if native {
				executable = implementation.path
			}
			server := tmuxtest.Start(t)
			base := []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
				"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot}
			paneEnv := clitest.PaneEnvironment(t, append(append(tmuxtest.GuardEnv(), base...), "PATH="+bin+":/usr/bin:/bin"))
			// The fake answers through the Go CLI on both arms: the arms share
			// the store's format, and the fake accepts only that binary's name.
			// provider is a pane command that names its generation and then
			// runs the fake, so a pane given a new process is known to show
			// the new one's prompt.
			provider := func(generation string) string {
				var words []string
				for _, word := range []string{"/usr/bin/env", "TMT_EXECUTABLE=" + launcher, "SHELL=/bin/sh", "/bin/sh", "-c",
					`printf 'pane-generation-%s\n' "$2"; /bin/stty -echo; exec "$1"`, "fixture", codex, generation} {
					words = append(words, core.CommandWord(word))
				}
				return strings.Join(words, " ")
			}
			// Every helper below takes the row's own *testing.T, so a row
			// whose setup fails stops alone.
			ready := func(t *testing.T, pane, generation string) {
				t.Helper()
				waitForPrivateFake(t, t.Context(), func() (bool, error) {
					screen := server.Run("capture-pane", "-p", "-t", pane)
					started := strings.LastIndex(screen, "pane-generation-"+generation)
					return started >= 0 && strings.Contains(screen[started:], "Ask Codex to do anything"), nil
				})
			}
			newPane := func(command string) string {
				return strings.TrimSpace(server.Run(append(append([]string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:"},
					paneEnv...), command)...))
			}
			caller := newPane(`/bin/sh -c 'printf "caller-fixture\n"; read -r ignored'`)
			pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", caller, "#{pid}"))
			run := func(t *testing.T, path string, args ...string) ports.Bounded {
				t.Helper()
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: path, Args: args, Dir: world, Timeout: 20 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096,
					Env: append(append([]string{}, base...), "PATH="+clitest.ToolPath,
						"TMUX="+server.Socket+","+pid+",0", "TMUX_PANE="+caller),
				})
				if err != nil || result.Truncated {
					t.Fatalf("%v exit=%d stdout=%q stderr=%q (%v)", args, result.ExitCode, result.Stdout, result.Stderr, err)
				}
				return result
			}
			// The first command to name this server as its caller's writes
			// the server's identity; no row carries that write.
			run(t, launcher, "whoami", "--json")
			db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=ro&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			count := func(t *testing.T, query string) (n int) {
				t.Helper()
				if err := db.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			mask := strings.NewReplacer(server.Socket, "<socket>", world, "<world>")
			talk := func(t *testing.T, pane, text string) string {
				t.Helper()
				before := count(t, "SELECT COUNT(*) FROM request_attempts")
				result := run(t, executable, "talk", pane, text, "--detach", "--no-preamble", "--json")
				var sent talkReport
				if err := json.Unmarshal(result.Stdout, &sent); err != nil || result.ExitCode != 0 ||
					sent.Status != "sent" || sent.RequestID == "" || sent.Pane != pane {
					t.Fatalf("talk exit=%d stdout=%q stderr=%q (%v)", result.ExitCode, result.Stdout, result.Stderr, err)
				}
				if stored := count(t, "SELECT COUNT(*) FROM request_attempts") - before; stored != 1 {
					t.Fatalf("talk stored %d requests, want 1", stored)
				}
				var route, storedPane, message string
				err := db.QueryRowContext(t.Context(), "SELECT route_kind, pane_id, message_text FROM request_attempts WHERE request_id = ?", sent.RequestID).
					Scan(&route, &storedPane, &message)
				if err != nil || route != "pane" || storedPane != pane || message != text {
					t.Fatalf("durable request %s: route=%q pane=%q prompt=%q (%v)", sent.RequestID, route, storedPane, message, err)
				}
				var answer string
				waitForPrivateFake(t, t.Context(), func() (bool, error) {
					err := db.QueryRowContext(t.Context(), "SELECT body FROM request_responses WHERE request_id = ?", sent.RequestID).Scan(&answer)
					if err == sql.ErrNoRows {
						return false, nil
					}
					return err == nil, err
				})
				if want := "ack: " + text; answer != want {
					t.Fatalf("pane answered %q, want %q", answer, want)
				}
				return fmt.Sprintf("status=%d stdout=%s stderr=%s", result.ExitCode,
					identifier.ReplaceAllString(mask.Replace(string(result.Stdout)), "<id>"),
					identifier.ReplaceAllString(mask.Replace(string(result.Stderr)), "<id>"))
			}
			lines := map[string]string{}
			rows[implementation.name] = lines

			// Both arms accept and deliver to a pane that was never bound.
			t.Run("unmarked", func(t *testing.T) {
				unmarked := newPane(provider("unmarked"))
				ready(t, unmarked, "unmarked")
				lines["unmarked"] = talk(t, unmarked, "unmarked row")
			})

			// Bound while it runs a plain shell, then given another process:
			// the pane keeps its marker and the binding names a process that
			// is gone. The window keeps a pane whose command has exited, so
			// the pane, with its marker, is still there to be given a new
			// process after the fake has answered a frame and exited. This
			// is a window option on the server this test started.
			marked := newPane(`/bin/sh -c 'printf "member-fixture\n"; read -r ignored'`)
			server.Run("set-option", "-w", "-t", marked, "remain-on-exit", "on")
			if added := run(t, launcher, "add", marked, "Quill", "--save", "--json"); added.ExitCode != 0 {
				t.Fatalf("add: %q %q", added.Stdout, added.Stderr)
			}
			if bound := count(t, "SELECT COUNT(*) FROM bindings"); bound != 1 {
				t.Fatalf("the fixture's bind stored %d bindings", bound)
			}
			// respawn gives the marked pane a new provider. Before it, the
			// pane must be there, and dead exactly when a frame reached it:
			// otherwise the row fails with the server's own listing.
			respawn := func(t *testing.T, generation string, wantDead bool) {
				t.Helper()
				want := marked + " dead=0 "
				if wantDead {
					want = marked + " dead=1 "
				}
				// The fake exits just after its answer is stored, so the
				// state is waited for, bounded.
				var listing string
				found := false
				for deadline := time.Now().Add(5 * time.Second); !found; {
					listing = server.Run("list-panes", "-a", "-F", "#{pane_id} dead=#{pane_dead} pid=#{pane_pid}")
					for _, pane := range strings.Split(listing, "\n") {
						found = found || strings.HasPrefix(pane, want)
					}
					if found || time.Now().After(deadline) {
						break
					}
					select {
					case <-t.Context().Done():
						t.Fatal(t.Context().Err())
					case <-time.After(50 * time.Millisecond):
					}
				}
				if !found {
					t.Fatalf("%s: before the respawn the marked pane should be listed as %q; the server lists:\n%s",
						implementation.name, strings.TrimSpace(want), listing)
				}
				server.Run(append(append([]string{"respawn-pane", "-k", "-t", marked}, paneEnv...), provider(generation))...)
				ready(t, marked, generation)
			}
			readMarker := func() string {
				return strings.TrimSpace(server.Run("show-options", "-p", "-t", marked, "-v", tmux.AgentOption))
			}
			originalMarker := readMarker()
			if originalMarker == "" {
				t.Fatal("the fixture's binding did not write a marker")
			}
			t.Run("stale marker", func(t *testing.T) {
				respawn(t, "stale", false)
				if got := readMarker(); got != originalMarker {
					t.Fatal("the replaced pane did not retain its original marker")
				}
				lines["stale marker"] = talk(t, marked, "stale marker row")
				if bound := count(t, "SELECT COUNT(*) FROM bindings"); bound != 0 {
					t.Fatalf("the stale binding was not cleared: %d bindings remain", bound)
				}
			})
			t.Run("marker without a binding", func(t *testing.T) {
				respawn(t, "marker-only", true)
				if got := readMarker(); got != originalMarker {
					t.Fatal("the unbound pane did not retain the stale marker")
				}
				if bound := count(t, "SELECT COUNT(*) FROM bindings"); bound != 0 {
					t.Fatalf("the marker-only fixture has %d bindings", bound)
				}
				lines["marker without a binding"] = talk(t, marked, "marker only row")
				if bound := count(t, "SELECT COUNT(*) FROM bindings"); bound != 0 {
					t.Fatalf("raw-pane talk created %d bindings", bound)
				}
			})
		})
	}
	if rows["Rust"] == nil {
		return
	}
	for _, name := range []string{"unmarked", "stale marker", "marker without a binding"} {
		if rows["Go"][name] != rows["Rust"][name] {
			t.Errorf("%s differs\n  Go: %s\nRust: %s", name, rows["Go"][name], rows["Rust"][name])
		}
	}
}
