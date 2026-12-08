package cli

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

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
// The last two hold a DIVERGENCE for the final gap review (Ben decides;
// PORTING, check and talk endpoint text, (d)), and their rows say so. Native
// resolves the raw pane through binding::pane_presence, which reconciles
// first, and then routes a pane with no active binding as unbound whatever
// marker it carries (talk_command.rs target resolve, observation.rs
// pane_presence, preparation.rs): it stores the request and types the frame
// (seat run 47968080149 for the stale marker). Go refuses a marked pane that
// has no active binding with its own sentence before anything is stored
// (cli/talk_direct.go resolveDirectTalkPane). Each arm's own outcome is
// pinned; whether Go should type into a pane whose marker says it belonged
// to an identity is the owner's decision, not this test's.
//
// The fake answers one frame and exits, so a pane that received a frame is
// given a new process before it is used again.
//
// The panes run the shared compiled fake provider, which answers a pasted
// frame through the CLI: a completed result is the proof that a frame
// reached the pane.
func TestTalkToAMarkedUnboundPaneMatchesNative(t *testing.T) {
	identifier := regexp.MustCompile(`req_[0-9a-f-]{36}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|v2_[A-Za-z0-9_-]+|\b1[0-9]{12}\b`)
	const refusal = "Could not verify the recipient's tmux endpoint."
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
			var words []string
			for _, word := range []string{"/usr/bin/env", "TMT_EXECUTABLE=" + launcher, "SHELL=/bin/sh", "/bin/sh", "-c",
				`/bin/stty -echo; exec "$1"`, "fixture", codex} {
				words = append(words, core.CommandWord(word))
			}
			provider := strings.Join(words, " ")
			ready := func(pane string) {
				t.Helper()
				waitForPrivateFake(t, t.Context(), func() (bool, error) {
					return strings.Contains(server.Run("capture-pane", "-p", "-t", pane), "Ask Codex to do anything"), nil
				})
			}
			newPane := func(command string) string {
				return strings.TrimSpace(server.Run(append(append([]string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:"},
					paneEnv...), command)...))
			}
			caller := newPane(`/bin/sh -c 'printf "caller-fixture\n"; read -r ignored'`)
			pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", caller, "#{pid}"))
			run := func(path string, args ...string) ports.Bounded {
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
			run(launcher, "whoami", "--json")
			db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=ro&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			count := func(query string, args ...any) (n int) {
				t.Helper()
				if err := db.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			mask := strings.NewReplacer(server.Socket, "<socket>", world, "<world>")
			// talk runs one row and returns its line: the document, what was
			// stored, and whether the pane answered a frame.
			talk := func(row, pane, text string) string {
				t.Helper()
				before, replies := count("SELECT COUNT(*) FROM request_attempts"), count("SELECT COUNT(*) FROM request_responses")
				result := run(executable, "talk", pane, text, "--detach", "--no-preamble", "--json")
				stored := count("SELECT COUNT(*) FROM request_attempts") - before
				answered := false
				if stored > 0 {
					// The fake's reply is a separate process: wait for it, bounded.
					deadline := time.Now().Add(10 * time.Second)
					for !answered && time.Now().Before(deadline) {
						if answered = count("SELECT COUNT(*) FROM request_responses") > replies; !answered {
							select {
							case <-t.Context().Done():
								t.Fatal(t.Context().Err())
							case <-time.After(100 * time.Millisecond):
							}
						}
					}
				}
				line := fmt.Sprintf("status=%d stdout=%s stderr=%s stored=%d answered=%t", result.ExitCode,
					identifier.ReplaceAllString(mask.Replace(string(result.Stdout)), "<id>"),
					identifier.ReplaceAllString(mask.Replace(string(result.Stderr)), "<id>"), stored, answered)
				t.Logf("%s %s: %s; bindings stored: %d", implementation.name, row, line, count("SELECT COUNT(*) FROM bindings"))
				return line
			}
			lines := map[string]string{}
			rows[implementation.name] = lines

			unmarked := newPane(provider)
			ready(unmarked)
			lines["unmarked"] = talk("unmarked", unmarked, "unmarked row")

			// Bound while it runs a plain shell, then given another process:
			// the pane keeps its marker and the binding names a process that
			// is gone.
			marked := newPane(`/bin/sh -c 'printf "member-fixture\n"; read -r ignored'`)
			if added := run(launcher, "add", marked, "Quill", "--save", "--json"); added.ExitCode != 0 {
				t.Fatalf("add: %q %q", added.Stdout, added.Stderr)
			}
			if bound := count("SELECT COUNT(*) FROM bindings"); bound != 1 {
				t.Fatalf("the fixture's bind stored %d bindings", bound)
			}
			const stale, markerOnly = "stale marker (divergence: native delivers, Go refuses)",
				"marker without a binding (divergence: native delivers, Go refuses)"
			respawn := func() {
				t.Helper()
				server.Run(append(append([]string{"respawn-pane", "-k", "-t", marked}, paneEnv...), provider)...)
				ready(marked)
			}
			respawn()
			lines[stale] = talk(stale, marked, "stale marker row")
			// The pane's own state for the third row on both arms: native's
			// provider has answered and exited, Go's has not been reached.
			respawn()
			lines[markerOnly] = talk(markerOnly, marked, "marker only row")

			// Both arms accept and deliver to a pane that was never bound.
			if line := lines["unmarked"]; !strings.HasPrefix(line, "status=0 ") || !strings.HasSuffix(line, " stored=1 answered=true") {
				t.Errorf("%s unmarked: %s", implementation.name, line)
			}
			for _, row := range []string{stale, markerOnly} {
				line := lines[row]
				if native {
					// Native routes the pane as unbound: accepted, stored,
					// and the frame answered by the pane.
					if !strings.HasPrefix(line, "status=0 ") || !strings.HasSuffix(line, " stored=1 answered=true") {
						t.Errorf("Rust %s: %s\nwant the request accepted, stored and answered (PORTING, endpoint text (d))", row, line)
					}
					continue
				}
				// Go refuses the marked pane before anything is stored.
				if !strings.HasPrefix(line, "status=1 ") || !strings.Contains(line, refusal) || !strings.HasSuffix(line, " stored=0 answered=false") {
					t.Errorf("Go %s: %s\nwant Go's refusal %q with nothing stored", row, line, refusal)
				}
			}
		})
	}
	if rows["Rust"] == nil {
		return
	}
	if rows["Go"]["unmarked"] != rows["Rust"]["unmarked"] {
		t.Errorf("unmarked pane differs\n  Go: %s\nRust: %s", rows["Go"]["unmarked"], rows["Rust"]["unmarked"])
	}
}
