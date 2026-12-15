package cli

import (
	"net"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var expectationShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// candidateOf is the discover --json candidate for pane.
func candidateOf(t *testing.T, scan map[string]any, pane string) map[string]any {
	t.Helper()
	for _, item := range scan["candidates"].([]any) {
		if candidate := item.(map[string]any); candidate["pane"] == pane {
			return candidate
		}
	}
	t.Fatalf("no candidate %s in %v", pane, scan)
	return nil
}

func (w *cliProcessWorld) serverID(server *tmuxtest.Server) string {
	return strings.TrimSpace(server.Run("display-message", "-p", "#{"+w.serverIDOption()+"}"))
}

// restartServer replaces server with a fresh one on the same socket, read
// with no configuration file. The old server must be gone first: a client
// that reaches its exiting listener fails with "server exited unexpectedly".
func (w *cliProcessWorld) restartServer(server *tmuxtest.Server) {
	w.t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(server.Run("display-message", "-p", "#{pid}")))
	if err != nil {
		w.t.Fatal(err)
	}
	server.Run("kill-server")
	waitForPrivateFake(w.t, w.t.Context(), func() (bool, error) {
		if w.processAlive(int64(pid)) {
			return false, nil
		}
		conn, err := net.Dial("unix", server.Socket)
		if err == nil {
			_ = conn.Close()
			return false, nil
		}
		return true, nil
	})
	server.Run("-f", "/dev/null", "new-session", "-d", "-s", "t", "-x", "120", "-y", "40", "/bin/sh", "-c", "exec cat")
}

// refusedAdd runs a guarded add expecting a refusal document.
func (w *cliProcessWorld) refusedAdd(status int, code string, args ...string) {
	w.t.Helper()
	result := w.run(append(args, "--json")...)
	doc := w.documentOf(result, nil)
	if result.ExitCode != status || len(result.Stderr) != 0 || doc["status"] != "refused" || field(doc, "error.code") != code {
		w.t.Fatalf("%q: exit %d %v, want %d %s", args, result.ExitCode, doc, status, code)
	}
}

// Ported: read-only candidate inventory and guarded add (discovery.e2e).
func TestDiscoveryInventoryProcess(t *testing.T) {
	t.Parallel()
	// Ported: adopts two unmarked panes in sequence with their expectations
	// from one scan.
	t.Run("two adoptions from one scan", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.catCaller()
			outside := caller.outside()
			first := strings.TrimSpace(server.Run("display-message", "-p", "-t", "t:0", "#{pane_id}"))
			second := caller.env["TMUX_PANE"]
			if w.serverID(server) != "" {
				t.Fatal("server already has an ID")
			}
			scan := outside.jsonCommand("discover", "--socket", server.Socket)
			if len(scan["candidates"].([]any)) != 2 || w.serverID(server) != "" {
				t.Fatalf("scan %v", scan)
			}
			var ids []string
			for index, pane := range []string{first, second} {
				candidate := candidateOf(t, scan, pane)
				expect, _ := candidate["expect"].(string)
				if candidate["adoptable"] != true || !expectationShape.MatchString(expect) {
					t.Fatalf("candidate %v", candidate)
				}
				bound := outside.jsonCommand("add", pane, "batch worker "+string(rune('0'+index)), "--socket", server.Socket, "--expect", expect, "-s")
				if bound["status"] != "bound" || w.serverID(server) == "" {
					t.Fatalf("add %v", bound)
				}
				ids = append(ids, bound["id"].(string))
			}
			if ids[0] == ids[1] {
				t.Fatal("one identity for both panes")
			}
			bindings := w.rows("SELECT identity_id, pane_id FROM bindings ORDER BY pane_id")
			if len(w.rows("SELECT id FROM identities")) != 2 || len(bindings) != 2 ||
				bindings[0]["identity_id"] != ids[0] || bindings[0]["pane_id"] != first ||
				bindings[1]["identity_id"] != ids[1] || bindings[1]["pane_id"] != second {
				t.Fatalf("bindings %v ids %v", bindings, ids)
			}
		})
	})

	// Ported: refuses an old expectation after an unmarked server is
	// replaced, then accepts a fresh one.
	t.Run("replaced server fences the old expectation", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.paneCaller()
			outside := caller.outside()
			pane := caller.env["TMUX_PANE"]
			original := candidateOf(t, outside.jsonCommand("discover", "--socket", server.Socket), pane)
			oldExpect, _ := original["expect"].(string)
			if original["adoptable"] != true || !expectationShape.MatchString(oldExpect) || w.serverID(server) != "" {
				t.Fatalf("original %v", original)
			}
			oldPID := server.Run("display-message", "-p", "#{pid}")
			// Replace the server on the same socket: the address exists again,
			// so the refusal must fence replacement, not absence.
			w.restartServer(server)
			if server.Run("display-message", "-p", "#{pid}") == oldPID ||
				strings.TrimSpace(server.Run("display-message", "-p", "-t", "t:0", "#{pane_id}")) != pane || w.serverID(server) != "" {
				t.Fatal("replacement server differs in address or kept the old one")
			}
			fresh := candidateOf(t, outside.jsonCommand("discover", "--socket", server.Socket), pane)
			freshExpect, _ := fresh["expect"].(string)
			if fresh["adoptable"] != true || !expectationShape.MatchString(freshExpect) || freshExpect == oldExpect {
				t.Fatalf("fresh %v", fresh)
			}
			outside.refusedAdd(3, "PANE_CHANGED", "add", pane, "replacement worker", "--socket", server.Socket, "--expect", oldExpect, "-s")
			if w.serverID(server) != "" || w.paneMarker(server, pane) != "" {
				t.Fatal("refused add touched the server")
			}
			bound := outside.jsonCommand("add", pane, "replacement worker", "--socket", server.Socket, "--expect", freshExpect, "-s")
			bindings := w.rows("SELECT identity_id, pane_id FROM bindings")
			if bound["status"] != "bound" || len(bindings) != 1 || bindings[0]["identity_id"] != bound["id"] || bindings[0]["pane_id"] != pane {
				t.Fatalf("bound %v bindings %v", bound, bindings)
			}
		})
	})

	// Ported: discovers an unmarked server, retains literal titles, and
	// binds only an explicitly guarded pane.
	t.Run("literal titles and guarded bind", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.paneCaller()
			outside := caller.outside()
			pane := caller.env["TMUX_PANE"]
			// select-pane -T expands formats and rejects real LF/TAB; expanding
			// an option once supplies literal format-like text and escapes.
			server.Run("set-option", "-p", "-t", pane, "@discovery-title", `literal #{run-shell:never} $(never)\nnew row\tstill one title`)
			server.Run("select-pane", "-t", pane, "-T", "#{@discovery-title}")
			server.Run("set-option", "-p", "-t", pane, "-u", "@discovery-title")
			title := strings.TrimSuffix(paneTitle(server, pane), "\n")
			if !strings.Contains(title, "literal #{run-shell:never} $(never)") || !regexp.MustCompile(`\\+nnew row\\+tstill one title$`).MatchString(title) {
				t.Fatalf("title %q", title)
			}
			scan := outside.jsonCommand("discover", "--socket", server.Socket)
			candidate := candidateOf(t, scan, pane)
			expect, _ := candidate["expect"].(string)
			if scan["truncated"] != false || field(candidate, "display.title") != title || candidate["identity"] != nil ||
				candidate["adoptable"] != true || !expectationShape.MatchString(expect) || w.serverID(server) != "" {
				t.Fatalf("scan %v", candidate)
			}
			if strings.TrimSuffix(paneTitle(server, pane), "\n") != title {
				t.Fatal("discover changed the title")
			}
			w.requireNoDatabase()
			outside.refusedAdd(3, "PANE_CHANGED", "add", pane, "new identity", "--socket", server.Socket, "--expect", strings.Repeat("0", 64), "-s")
			if w.serverID(server) != "" {
				t.Fatal("refused add wrote the server ID")
			}
			w.requireNoDatabase()
			bound := outside.jsonCommand("add", pane, "new identity", "--socket", server.Socket, "--expect", expect, "-s")
			if bound["status"] != "bound" || bound["lifetime"] != "saved" || w.serverID(server) == "" {
				t.Fatalf("bound %v", bound)
			}
			before := w.durableIdentityState()
			known := candidateOf(t, outside.jsonCommand("discover", "--socket", server.Socket), pane)
			requireJSONEqual(t, "state after rescan", w.durableIdentityState(), before)
			if known["state"] != "known" || field(known, "identity.id") != bound["id"] {
				t.Fatalf("known %v", known)
			}
			repeat := outside.jsonCommand("add", pane, "--identity", bound["id"].(string), "--socket", server.Socket, "--expect", known["expect"].(string))
			if repeat["status"] != "already_bound" || repeat["id"] != bound["id"] || len(w.rows("SELECT id FROM bindings")) != 1 {
				t.Fatalf("repeat %v", repeat)
			}
		})
	})

	// Ported: links by UUID across rename and refuses old expectations and
	// canonical-name reuse without effects.
	t.Run("links by UUID across rename", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.paneCaller()
			outside := caller.outside()
			pane := caller.env["TMUX_PANE"]
			id := w.jsonCommand("identity", "create", "old name")["identity"].(map[string]any)["id"].(string)
			w.jsonCommand("mv", "old name", "new name")
			expect := candidateOf(t, outside.jsonCommand("discover", "--socket", server.Socket), pane)["expect"].(string)
			before := w.durableIdentityState()
			outside.refusedAdd(5, "NAME_ALREADY_ACTIVE", "add", pane, "NEW NAME", "--socket", server.Socket, "--expect", expect)
			requireJSONEqual(t, "state after name refusal", w.durableIdentityState(), before)
			linked := outside.jsonCommand("add", pane, "--identity", id, "--socket", server.Socket, "--expect", expect)
			if linked["id"] != id || linked["name"] != "new name" {
				t.Fatalf("linked %v", linked)
			}
			after := w.durableIdentityState()
			outside.refusedAdd(3, "PANE_CHANGED", "add", pane, "--identity", id, "--socket", server.Socket, "--expect", expect)
			requireJSONEqual(t, "state after stale refusal", w.durableIdentityState(), after)
		})
	})
}
