package cli

import (
	"bytes"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// A talk to a named member decides and resolves its recipient at
// preparation (native talk_command/preparation.rs :53-97). Each arm runs the
// same four cases against its own private servers, with every tmux command
// it issues traced:
//
//   - ready: the pane is there. The talk is interrupted in its --delay, so
//     the row ends after preparation; resolution has touched the binding.
//   - pane gone: the request is queued for the inbox.
//   - server unreachable: its socket is hidden while its process lives.
//     recipient_failure (target.rs :171-197), and nothing is stored.
//   - dead server, stale socket file: a recorded divergence (PORTING, talk
//     preparation status (3)). Native's probe is Dead on ESRCH alone and the
//     talk is queued like a gone pane; Go's listing keeps the tmux error
//     while the socket file exists and refuses, storing nothing. A change to
//     absentRecordedServer turns this row equal.
//
// Three more rows are about order (native settles the recipient before the
// sender and before room membership): an unknown sender or a room the
// recipient is not in, each with the unreachable server, and an unknown
// sender with a healthy recipient, whose row also carries what was written.
//
// The documents of every case but the dead server are compared across the arms. The
// tmux command lists are logged for each arm and held to the three read-only
// commands; their exact per-arm lists follow this run (PORTING: named talk
// tmux calls).
func TestNamedTalkPreparationMatchesNative(t *testing.T) {
	launcher := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if launcher.err != nil {
		t.Fatal(launcher.err)
	}
	identifier := regexp.MustCompile(`req_[0-9a-f-]{36}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	documents := map[string]map[string]string{}
	lists := map[string]map[string]string{}
	for _, implementation := range []struct{ name, path string }{
		{"Go", launcher.path}, {"Rust", os.Getenv("TMT_GO_PARITY_NATIVE")},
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
			dir := filepath.Join(world, "bin")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			trace := tmuxtest.TraceWrapper(t, dir)
			path := dir + string(os.PathListSeparator) + clitest.ToolPath
			// The caller's server, the members' server and one that dies.
			home, remote, dead := tmuxtest.Start(t), tmuxtest.Start(t), tmuxtest.Start(t)
			newPane := func(server *tmuxtest.Server) string {
				return strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
					"/bin/sh", "-c", `printf 'named-talk-fixture\n'; read -r ignored`))
			}
			environment := func(server *tmuxtest.Server, caller string) []string {
				pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", caller, "#{pid}"))
				return []string{
					"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
					"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot, "PATH=" + path,
					"TMUX=" + server.Socket + "," + pid + ",0", "TMUX_PANE=" + caller,
				}
			}
			run := func(executable string, server *tmuxtest.Server, caller string, args ...string) ports.Bounded {
				t.Helper()
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: executable, Args: args, Dir: world, Timeout: 20 * time.Second,
					MaxOut: 16 << 10, MaxStderr: 4096, Env: environment(server, caller),
				})
				if err != nil || result.Truncated {
					t.Fatalf("%v exit=%d stdout=%q stderr=%q (%v)", args, result.ExitCode, result.Stdout, result.Stderr, err)
				}
				return result
			}
			caller := newPane(home)
			// The traced talks are not the first CLI commands to name the
			// home server as their caller's: this one is, so a first-use
			// write of that server's identity is not in any traced row.
			run(launcher.path, home, caller, "whoami", "--json")
			bind := func(server *tmuxtest.Server, name string) string {
				t.Helper()
				pane := newPane(server)
				if added := run(launcher.path, server, pane, "add", pane, name, "--save", "--json"); added.ExitCode != 0 {
					t.Fatalf("add %s: %q %q", name, added.Stdout, added.Stderr)
				}
				return pane
			}
			// Names no sentence contains, and the same pane ID for the two
			// members whose documents are compared with each other.
			able := bind(remote, "Able")
			gone := bind(remote, "Quill")
			recorded := bind(remote, "Vale")
			// Two members whose pane stays but stops being theirs.
			unmarked, foreign := bind(remote, "Moss"), bind(remote, "Fern")
			newPane(dead)
			if stale := bind(dead, "Rook"); stale != gone {
				t.Fatalf("fixture needs the same pane ID for Quill and Rook: %q, %q", gone, stale)
			}
			// A room the recipient is not a member of, for the double-fault row.
			if made := run(launcher.path, home, caller, "room", "create", "Squad", "--json"); made.ExitCode != 0 {
				t.Fatalf("room create: %q %q", made.Stdout, made.Stderr)
			}
			db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=rw&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			scalar := func(query string, args ...any) (value string) {
				t.Helper()
				if err := db.QueryRowContext(t.Context(), query, args...).Scan(&value); err != nil {
					t.Fatal(err)
				}
				return value
			}
			// Vale's binding records a running runtime: its pane's own shell,
			// which stays alive. No provider is launched for it. This is a
			// forged state no real bind produces: it gives recovery and the
			// second status read something to check, not a real provider.
			// The start identity is the one Go's observer computes, written
			// for both arms.
			var shell int
			if _, err := fmt.Sscanf(strings.TrimSpace(remote.Run("display-message", "-p", "-t", recorded, "#{pane_pid}")), "%d", &shell); err != nil {
				t.Fatal(err)
			}
			alive, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), shell)
			if err != nil || alive.State != runtime.Alive {
				t.Fatalf("recorded runtime %d: %+v, %v", shell, alive, err)
			}
			if result, err := db.ExecContext(t.Context(), `UPDATE bindings SET runtime_state='running', last_transition='started',
				runtime_pid=?, runtime_start_identity=? WHERE identity_id=(SELECT id FROM identities WHERE canonical_name='vale')`,
				shell, alive.Incarnation.Start); err != nil {
				t.Fatal(err)
			} else if changed, _ := result.RowsAffected(); changed != 1 {
				t.Fatalf("recorded runtime written to %d bindings", changed)
			}
			attempts := func() string { return scalar("SELECT COUNT(*) FROM request_attempts") }
			verified := func(name string) string {
				return scalar(`SELECT b.last_verified_at FROM identities i JOIN bindings b ON b.identity_id=i.id
					WHERE i.canonical_name=?`, name)
			}
			// One row: the document with this arm's own names taken out, and
			// the tmux commands the CLI issued for it.
			sockets := strings.NewReplacer(remote.Socket, "<remote>", dead.Socket, "<dead>", home.Socket, "<home>")
			document := func(status int, stdout, stderr []byte) string {
				return fmt.Sprintf("status=%d stdout=%s stderr=%s", status,
					identifier.ReplaceAllString(sockets.Replace(string(stdout)), "<id>"), sockets.Replace(string(stderr)))
			}
			begin := func() {
				t.Helper()
				if err := os.WriteFile(trace, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			commands := func(row string) {
				t.Helper()
				data, err := os.ReadFile(trace)
				if err != nil {
					t.Fatal(err)
				}
				issued := tmuxtest.TraceCommands(data)
				t.Logf("%s %s tmux commands (%d): %s\n%s", implementation.name, row, len(issued), strings.Join(issued, " "), data)
				// Each command with the server it went to. A filtered
				// list-panes reads one pane; an unfiltered one is the
				// workspace capture of the server the command runs in.
				var reads []string
				lines := strings.Split(strings.TrimSpace(string(data)), "\n")
				if len(data) == 0 {
					lines = nil
				}
				if len(lines) != len(issued) {
					t.Fatalf("%s: %d traced lines name %d commands", row, len(lines), len(issued))
				}
				roles := map[string]string{home.Socket: "caller", remote.Socket: "recipient", dead.Socket: "dead"}
				for i, line := range lines {
					words := strings.Fields(line)
					// The wrapper lets a call without -S through only for
					// the server TMUX names, which is the caller's.
					server := "caller"
					for j, word := range words[:len(words)-1] {
						if word == "-S" {
							if server = roles[words[j+1]]; server == "" {
								server = "another server"
							}
							break
						}
					}
					kind := issued[i]
					if kind == "list-panes" {
						kind = "capture"
						if slices.Contains(words, "-f") {
							kind = "pane"
						}
					}
					reads = append(reads, server+":"+kind)
				}
				lists[implementation.name][row] = strings.Join(reads, " ")
				for _, command := range issued {
					if !slices.Contains([]string{"list-panes", "display-message", "show-options"}, command) {
						t.Errorf("%s: tmux %s is not a read of the recipient or the caller", row, command)
					}
				}
			}
			talk := func(row string, args ...string) string {
				t.Helper()
				begin()
				result := run(implementation.path, home, caller, append([]string{"talk"}, args...)...)
				commands(row)
				return document(result.ExitCode, result.Stdout, result.Stderr)
			}
			rows := map[string]string{}
			documents[implementation.name] = rows
			lists[implementation.name] = map[string]string{}

			// Ready. Resolution touches the active binding before the delay;
			// that write is the row's signal that preparation is done.
			ready := func(row, name string) {
				t.Helper()
				if _, err := db.ExecContext(t.Context(), "UPDATE bindings SET last_verified_at='2100'"); err != nil {
					t.Fatal(err)
				}
				begin()
				var stdout, stderr bytes.Buffer
				// A process the test signals cannot use clitest.RunSpec;
				// clitest.Start is the guarded form for one (tick_entry_test.go).
				waiting := exec.CommandContext(t.Context(), implementation.path, "talk", name, "ready row", "--delay", "30s", "--json")
				waiting.Dir, waiting.Env, waiting.Stdout, waiting.Stderr = world, environment(home, caller), &stdout, &stderr
				waiting.WaitDelay = 5 * time.Second
				if err := clitest.Start(waiting); err != nil {
					t.Fatal(err)
				}
				exited := false
				defer func() {
					if !exited {
						_ = waiting.Process.Kill()
						_ = waiting.Wait()
					}
				}()
				// The touch proves resolution ran, not that the process waits in
				// its delay. No event marks the delay, so the signal is sent once
				// the process has also issued no tmux command for a while: the
				// trace has kept its size across 25 polls after the touch.
				size, quiet := int64(-1), 0
				waitForPrivateFake(t, t.Context(), func() (bool, error) {
					if verified(strings.ToLower(name)) == "2100" {
						return false, nil
					}
					info, err := os.Stat(trace)
					if err != nil {
						return false, err
					}
					if info.Size() != size {
						size, quiet = info.Size(), 0
						return false, nil
					}
					quiet++
					return quiet >= 25, nil
				})
				if err := waiting.Process.Signal(os.Interrupt); err != nil {
					t.Fatal(err)
				}
				err := waiting.Wait()
				exited = true
				status := waiting.ProcessState.ExitCode()
				if err != nil && status < 0 {
					t.Fatalf("interrupted talk: %v stdout=%q stderr=%q", err, stdout.Bytes(), stderr.Bytes())
				}
				commands(row)
				rows[row] = document(status, stdout.Bytes(), stderr.Bytes())
				if stored := attempts(); stored != "0" {
					t.Errorf("%s: a talk interrupted in its delay stored %s attempts", row, stored)
				}
			}
			ready("ready", "Able")
			// The same with a recorded runtime that is alive: the path where
			// recovery and the second status read have something to check.
			ready("ready, recorded runtime", "Vale")

			// A pane that is there but not the member's any more. Native
			// reconciles resolution's snapshot whatever it shows
			// (target.rs resolve_identity :135-168): the binding is detached
			// and the name refused before anything is stored. The row
			// carries what the refusal wrote: the row counts of every table
			// that changed, and whether the member still has a binding.
			tables := func() map[string]string {
				t.Helper()
				counts := map[string]string{}
				names, err := db.QueryContext(t.Context(), "SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
				if err != nil {
					t.Fatal(err)
				}
				var listed []string
				for names.Next() {
					var name string
					if err := names.Scan(&name); err != nil {
						t.Fatal(err)
					}
					listed = append(listed, name)
				}
				if err := names.Close(); err != nil {
					t.Fatal(err)
				}
				for _, name := range listed {
					counts[name] = scalar("SELECT COUNT(*) FROM \"" + name + "\"")
				}
				return counts
			}
			notActive := func(row, name, pane string, change func()) {
				t.Helper()
				change()
				before := tables()
				begin()
				result := run(implementation.path, home, caller, "talk", name, "not active row", "--detach", "--json")
				// Logged, not held to the read-only list: whether a detach
				// also clears a marker on either arm is what this shows.
				data, err := os.ReadFile(trace)
				if err != nil {
					t.Fatal(err)
				}
				lists[implementation.name][row] = strings.Join(tmuxtest.TraceCommands(data), " ")
				var changed []string
				after := tables()
				for _, table := range slices.Sorted(maps.Keys(after)) {
					if after[table] != before[table] {
						changed = append(changed, fmt.Sprintf("%s %s->%s", table, before[table], after[table]))
					}
				}
				bound := scalar(`SELECT COUNT(*) FROM bindings WHERE identity_id=(SELECT id FROM identities WHERE canonical_name=?)`, strings.ToLower(name))
				known := scalar("SELECT COUNT(*) FROM identities WHERE canonical_name=?", strings.ToLower(name))
				marker := strings.TrimSpace(remote.Run("show-options", "-p", "-v", "-q", "-t", pane, tmux.AgentOption)) != ""
				rows[row] = fmt.Sprintf("%s | stored: bindings of the member=%s identity rows=%s pane keeps a marker=%t",
					document(result.ExitCode, result.Stdout, result.Stderr), bound, known, marker)
				// Every table whose row count moved, per arm: logged beside
				// the compared row, since an arm may record more than the
				// binding (an event, a server row) and that is read, not
				// assumed equal.
				t.Logf("%s %s: tables changed %v; tmux commands: %s", implementation.name, row, changed, lists[implementation.name][row])
			}
			notActive("marker unset", "Moss", unmarked, func() {
				remote.Run("set-option", "-p", "-u", "-t", unmarked, tmux.AgentOption)
			})
			notActive("another binding's marker", "Fern", foreign, func() {
				remote.Run("set-option", "-p", "-t", foreign, tmux.AgentOption,
					strings.TrimSpace(remote.Run("show-options", "-p", "-v", "-t", able, tmux.AgentOption)))
			})

			// Pane gone: only this member's pane, on this test's own server.
			remote.Run("kill-pane", "-t", gone)
			rows["pane gone"] = talk("pane gone", "Quill", "gone row", "--detach", "--json")

			// Server unreachable: the socket is hidden, the process lives.
			hidden := remote.Socket + ".hidden"
			if err := os.Rename(remote.Socket, hidden); err != nil {
				t.Fatal(err)
			}
			restored := false
			restore := func() {
				if !restored {
					restored = true
					if err := os.Rename(hidden, remote.Socket); err != nil {
						t.Error(err)
						// Never leave this test's own server running out
						// of the cleanup's reach.
						tmuxtest.Existing(t, hidden).Run("kill-server")
					}
				}
			}
			defer restore()
			before := attempts()
			rows["server unreachable"] = talk("server unreachable", "Able", "unreachable row", "--detach", "--json")
			// Two things wrong at once. Native settles the recipient before
			// it reads the sender (preparation.rs :144-157) or checks room
			// membership (:177-190), so the unreachable server is what both
			// arms should report; the rows observe it. In the room row the
			// sender is no member either: room create adds nobody and this
			// caller has no identity, so the row does not isolate membership.
			rows["unknown sender, server unreachable"] = talk("unknown sender, server unreachable",
				"Able", "double fault", "--identity", "Nobody", "--detach", "--json")
			rows["not a room member, server unreachable"] = talk("not a room member, server unreachable",
				"Able", "double fault", "--room", "Squad", "--detach", "--json")
			if after := attempts(); after != before {
				t.Errorf("server unreachable: attempts went from %s to %s", before, after)
			}
			restore()

			// A sender that cannot be resolved, a healthy recipient. The
			// refusal comes after the recipient was reconciled, so the row
			// carries the state with the document: whether the binding was
			// touched, and that no attempt was stored.
			if _, err := db.ExecContext(t.Context(), "UPDATE bindings SET last_verified_at='2100'"); err != nil {
				t.Fatal(err)
			}
			before = attempts()
			refused := talk("unknown sender, healthy recipient", "Able", "caller refused", "--identity", "Nobody", "--detach", "--json")
			rows["unknown sender, healthy recipient"] = fmt.Sprintf("%s recipient touched=%t attempts stored=%t",
				refused, verified("able") != "2100", attempts() != before)

			// Dead server with a stale socket file. The server is this
			// test's own; its process is proved gone before the file is put
			// back in place of the socket tmux removed.
			serverPID := strings.TrimSpace(dead.Run("display-message", "-p", "#{pid}"))
			var pid int
			if _, err := fmt.Sscanf(serverPID, "%d", &pid); err != nil || pid <= 0 {
				t.Fatalf("dead server pid %q: %v", serverPID, err)
			}
			// Killing this server is allowed only because this test started
			// it, on a private socket tmuxtest asserted is not the host's.
			dead.Run("kill-server")
			waitForPrivateFake(t, t.Context(), func() (bool, error) {
				found, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), pid)
				return err == nil && found.State == runtime.Gone, nil
			})
			// The stale file is the socket inode tmux leaves behind when
			// its server is killed (observed on Linux, run 47811977815); a
			// plain file stands in only where tmux removed it.
			if _, err := os.Lstat(dead.Socket); os.IsNotExist(err) {
				if err := os.WriteFile(dead.Socket, nil, 0600); err != nil {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			before = attempts()
			rows["dead server, stale socket"] = talk("dead server, stale socket", "Rook", "stale row", "--detach", "--json")
			stored := attempts() != before
			if native {
				// Queued exactly like a gone pane.
				want := strings.NewReplacer("Quill", "Rook", "quill", "rook", "<remote>", "<dead>").Replace(rows["pane gone"])
				if rows["dead server, stale socket"] != want || !stored {
					t.Errorf("native dead server (stored %t):\n%s\nwant its gone-pane document:\n%s", stored, rows["dead server, stale socket"], want)
				}
			} else {
				want := `status=1 stdout={"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (tmux exit 1).",` +
					`"suggestion":"Restore access to the tmux server at '<dead>' and retry this command."}}` + "\n stderr="
				if rows["dead server, stale socket"] != want || stored {
					t.Errorf("Go dead server (stored %t):\n%s\nwant\n%s", stored, rows["dead server, stale socket"], want)
				}
			}
			for _, row := range []string{"ready", "ready, recorded runtime", "marker unset", "another binding's marker", "pane gone", "server unreachable", "unknown sender, server unreachable",
				"not a room member, server unreachable", "unknown sender, healthy recipient", "dead server, stale socket"} {
				t.Logf("%s %s: %s\nreads: %s", implementation.name, row, rows[row], lists[implementation.name][row])
			}
		})
	}
	// The reads of each row, by server. Native's are the oracle and both
	// arms are held to them, except the dead server's row, whose answers
	// differ (PORTING, absent recorded server).
	const callerReads = " caller:display-message caller:show-options caller:pane caller:capture"
	wantReads := map[string]string{
		"ready":                                 "recipient:pane recipient:pane recipient:pane" + callerReads,
		"ready, recorded runtime":               "recipient:pane recipient:pane recipient:pane" + callerReads,
		"pane gone":                             "recipient:pane recipient:display-message" + callerReads,
		"server unreachable":                    "recipient:pane recipient:pane caller:capture",
		"unknown sender, server unreachable":    "recipient:pane recipient:pane caller:capture",
		"not a room member, server unreachable": "recipient:pane recipient:pane caller:capture",
		"unknown sender, healthy recipient":     "recipient:pane recipient:pane recipient:pane caller:capture",
	}
	deadReads := map[string]string{
		"Rust": "dead:pane" + callerReads,
		"Go":   "dead:pane dead:pane caller:capture",
	}
	for arm, rows := range lists {
		for row, want := range wantReads {
			if rows[row] != want {
				t.Errorf("%s %s read\n%s\nwant\n%s", arm, row, rows[row], want)
			}
		}
		if row := "dead server, stale socket"; rows[row] != deadReads[arm] {
			t.Errorf("%s %s read\n%s\nwant\n%s", arm, row, rows[row], deadReads[arm])
		}
	}
	oracle, ok := documents["Rust"]
	if !ok {
		return
	}
	for _, row := range []string{"ready", "ready, recorded runtime", "marker unset", "another binding's marker", "pane gone", "server unreachable", "unknown sender, server unreachable",
		"not a room member, server unreachable", "unknown sender, healthy recipient"} {
		if documents["Go"][row] != oracle[row] {
			t.Errorf("%s\nGo:\n%s\nnative:\n%s", row, documents["Go"][row], oracle[row])
		}
	}
}
