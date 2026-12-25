//go:build darwin || linux

package cli

import (
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func (w *cliProcessWorld) globalIdentityMarker(server *tmuxtest.Server, pane string) map[string]any {
	w.t.Helper()
	identity, _ := w.markerObject(server, pane)["globalIdentity"].(map[string]any)
	if identity == nil {
		w.t.Fatalf("no globalIdentity on %s", pane)
	}
	return identity
}

// runeIndex is the character index of the first sub in columns, or -1.
func runeIndex(columns []rune, sub string) int {
	if at := strings.Index(string(columns), sub); at >= 0 {
		return len([]rune(string(columns)[:at]))
	}
	return -1
}

func mkdirFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func (w *cliProcessWorld) panePIDAlive(server *tmuxtest.Server, pane string) bool {
	w.t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}")))
	return err == nil && w.processAlive(int64(pid))
}

// Ported: binding publication, reconciliation and presentation
// (binding-reconciliation.e2e). Its barrier self-test stays in TypeScript.
func TestBindingReconciliationProcess(t *testing.T) {
	t.Parallel()
	// Ported: aligns human list columns for live Unicode identities and long
	// pane paths without changing JSON.
	t.Run("human list columns", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			const wideName, longName = "Ａｌｉｃｅ", "long-reviewer-agent"
			workspace := filepath.Join(w.sandbox, "long-repository-folder-for-column-alignment")
			mkdirFixture(t, workspace)
			peer := w.mockAgentIn(workspace, base, self.server, nil)
			wide := caller.jsonCommand("name", wideName)
			long := caller.jsonCommand("add", peer.pane, longName)
			before := listedIdentities(t, caller)
			cwd := func(pane string) string {
				return strings.TrimSpace(self.server.Run("display-message", "-p", "-t", pane, "#{pane_current_path}"))
			}
			if len(before) != 2 {
				t.Fatalf("list %v", before)
			}
			requireSubset(t, before[0], map[string]any{"id": wide["id"], "name": wideName, "cwd": cwd(self.pane), "pane": self.pane})
			requireSubset(t, before[1], map[string]any{"id": long["id"], "name": longName, "cwd": cwd(peer.pane), "pane": peer.pane})
			human := caller.run("ls")
			out := string(human.Stdout)
			if human.ExitCode != 0 || len(human.Stderr) != 0 || strings.Contains(out, "\t") {
				t.Fatalf("ls %+v", human)
			}
			lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
			// Agent-first: one TEMPORARY section, no header row, rows by name.
			if len(lines) != 3 || lines[0] != "TEMPORARY 2" {
				t.Fatalf("ls lines %q", lines)
			}
			starts := map[string]bool{}
			for index, row := range before {
				line := lines[index+1]
				if line != strings.TrimRight(line, " ") {
					t.Fatalf("trailing space in %q", line)
				}
				// The five fullwidth characters occupy ten columns; substitution
				// is an independent oracle, not a second renderer. Columns are
				// counted in characters, as the e2e test did.
				columns := []rune(strings.Replace(line, wideName, "1234567890", 1))
				name := row["name"].(string)
				if name == wideName {
					name = "1234567890"
				}
				if string(columns[5:5+len(name)]) != name {
					t.Fatalf("name column in %q", string(columns))
				}
				address := runeIndex(columns, "tmux:"+row["pane"].(string))
				if address <= 5 {
					t.Fatalf("address in %q", string(columns))
				}
				after := address + len("tmux:"+row["pane"].(string))
				start := after
				for start < len(columns) && columns[start] == ' ' {
					start++
				}
				// Both mock panes run a shell, so each row ends with its shell
				// action, in one aligned column.
				folder := regexp.MustCompile("^" + regexp.QuoteMeta(row["cwd"].(string)) + `( +)shell$`).FindStringSubmatch(string(columns[start:]))
				if folder == nil {
					t.Fatalf("folder column in %q", string(columns))
				}
				action := start + len([]rune(row["cwd"].(string))) + len(folder[1])
				starts[strconv.Itoa(address)+":"+strconv.Itoa(start)+":"+strconv.Itoa(action)] = true
			}
			if len(starts) != 1 {
				t.Fatalf("rows do not share one layout: %v", starts)
			}
			requireJSONEqual(t, "json unchanged", listedIdentities(t, caller), before)
			var owners []string
			for _, row := range w.rows("SELECT identity_id FROM bindings") {
				owners = append(owners, row["identity_id"].(string))
			}
			want := []string{wide["id"].(string), long["id"].(string)}
			slices.Sort(owners)
			slices.Sort(want)
			requireJSONEqual(t, "bindings", owners, want)
		})
	})

	// Ported: shows a reserved identity offline during publication and
	// active after activation.
	t.Run("reserved identity offline until activation", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(nil)
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrierFor(t, traced, "after", "publish")
			binder := traced.startCLI("--json", "name", "Concurrent")
			barrier.applied()
			if len(w.rows("SELECT id FROM bindings")) != 0 || w.globalIdentityMarker(self.server, self.pane)["name"] != "Concurrent" {
				t.Fatal("binding committed before activation, or marker missing")
			}
			// Global observation needs no caller pane, and reaches no tmux
			// while the only identity is unpublished.
			observer, trace := traceTmux(t, caller.outside())
			pending := observer.jsonCommand("ls")["identities"].([]any)
			if len(pending) != 1 {
				t.Fatalf("pending %v", pending)
			}
			requireSubset(t, pending[0].(map[string]any), map[string]any{"name": "Concurrent", "presence": "offline", "pane": nil})
			if calls := trace.invocations(); len(calls) != 0 || len(w.rows("SELECT id FROM bindings")) != 0 {
				t.Fatalf("observer ran tmux %q", calls)
			}
			barrier.release()
			bound := succeeded(t, binder)
			live := caller.jsonCommand("ls")["identities"].([]any)
			if len(live) != 1 {
				t.Fatalf("live %v", live)
			}
			requireSubset(t, live[0].(map[string]any), map[string]any{"id": bound["id"], "presence": "active", "pane": self.pane})
			if rows := w.rows("SELECT identity_id FROM bindings"); len(rows) != 1 || rows[0]["identity_id"] != bound["id"] {
				t.Fatalf("bindings %v", rows)
			}
		})
	})

	// Ported: fails closed on a copied server UUID instead of confusing equal
	// pane IDs across sockets.
	t.Run("copied server UUID", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			first, firstServer := w.paneCaller()
			second, secondServer := w.paneCaller()
			alice := first.jsonCommand("name", "Alice")
			marker := w.paneMarker(firstServer, first.env["TMUX_PANE"])
			secondServer.Run("set-option", "-s", w.serverIDOption(), w.globalIdentityMarker(firstServer, first.env["TMUX_PANE"])["serverId"].(string))
			if second.env["TMUX_PANE"] != first.env["TMUX_PANE"] {
				t.Fatalf("pane IDs differ: %s %s", first.env["TMUX_PANE"], second.env["TMUX_PANE"])
			}
			second.preflightError(1, "RECONCILIATION_FAILED", "name", "Bob")
			if w.paneMarker(firstServer, first.env["TMUX_PANE"]) != marker || w.paneMarker(secondServer, second.env["TMUX_PANE"]) != "" {
				t.Fatal("a marker changed")
			}
			bindings := w.rows("SELECT identity_id, socket_path FROM bindings")
			if len(bindings) != 1 || bindings[0]["identity_id"] != alice["id"] || bindings[0]["socket_path"] != firstServer.Socket {
				t.Fatalf("bindings %v", bindings)
			}
			var rows [][]any
			for _, row := range listedIdentities(t, second) {
				rows = append(rows, []any{row["name"], row["presence"]})
			}
			requireJSONEqual(t, "list", rows, [][]any{{"Alice", "active"}, {"Bob", "offline"}})
		})
	})

	// Ported: preserves unknown evidence even under force and only detaches
	// marker-mismatched temporary rows.
	t.Run("unknown evidence and mismatched markers", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.paneCaller()
			pane := caller.env["TMUX_PANE"]
			initial := caller.jsonCommand("name", "Uncertain")
			original := w.paneMarker(server, pane)
			serverID := w.globalIdentityMarker(server, pane)["serverId"].(string)
			before := w.durableIdentityState()
			server.Run("set-option", "-s", w.serverIDOption(), "123e4567-e89b-42d3-a456-426614174111")
			unknown := offlineRow(initial["id"].(string), "Uncertain", "temporary")
			unknown["presence"] = "unknown"
			requireJSONEqual(t, "list", listedIdentities(t, caller), []map[string]any{unknown})
			// An unobserved host never proves the agent ended.
			message := caller.preflightError(5, "AGENT_RUNNING", "rm", "Uncertain", "--force")
			if !strings.Contains(message, "does not answer, so TMT cannot tell whether its agent ended") {
				t.Fatalf("message %q", message)
			}
			requireJSONEqual(t, "state", w.durableIdentityState(), before)
			if w.paneMarker(server, pane) != original {
				t.Fatal("forced rm changed the marker")
			}
			server.Run("set-option", "-s", w.serverIDOption(), serverID)
			mismatched := w.markerObject(server, pane)
			mismatched["globalIdentity"].(map[string]any)["bindingId"] = "different-binding"
			encoded, _ := json.Marshal(mismatched)
			server.Run("set-option", "-p", "-t", pane, w.agentOption(), string(encoded))
			requireSubset(t, caller.jsonCommand("ls", "Uncertain"), map[string]any{"presence": "unknown", "pane": nil,
				"conflict": map[string]any{"pane": pane, "nextStep": filepath.Base(w.executable) + " name Uncertain"}})
			requireJSONEqual(t, "state", w.durableIdentityState(), before)
			// The pane may belong to somebody else: a talk types nothing there. By
			// name the request waits for the member; a pane has no inbox.
			w.createIdentity("Sender")
			screen := server.Run("capture-pane", "-p", "-t", pane)
			queued := caller.jsonCommand("talk", "--identity", "Sender", "Uncertain", "hello", "--detach")
			requireSubset(t, queued, map[string]any{"status": "queued", "offline": true, "recipientIdentityId": initial["id"],
				"notification": "not_attempted", "waitingFor": "recipient_inbox_pull"})
			if why, _ := queued["suggestion"].(string); !strings.Contains(why, "Pane "+pane+" no longer carries the mark of Uncertain") ||
				!strings.Contains(why, " inbox --identity Uncertain --json") || !strings.Contains(why, " name Uncertain") || !strings.Contains(why, " unbind") {
				t.Fatalf("a waiting request does not say why: %q", why)
			}
			if message := caller.preflightError(1, "RECONCILIATION_FAILED", "talk", "--identity", "Sender", pane, "hello"); !strings.Contains(message, "Nothing was sent") {
				t.Fatalf("talk to %s: %q", pane, message)
			}
			human := caller.run("talk", "--identity", "Sender", "Uncertain", "hello again", "--detach")
			if human.ExitCode != 0 || !strings.Contains(string(human.Stdout), "Nothing was typed for Uncertain; the request is kept in Inbox (req_") {
				t.Fatalf("talk by name: exit %d %s%s", human.ExitCode, human.Stdout, human.Stderr)
			}
			inbox, _ := caller.jsonCommand("inbox", "--identity", "Uncertain")["items"].([]any)
			if len(inbox) != 2 {
				t.Fatalf("inbox of a contested member = %v, want both requests", inbox)
			}
			if after := server.Run("capture-pane", "-p", "-t", pane); after != screen {
				t.Fatalf("a talk typed into a contested pane: %q", after)
			}
			requireJSONEqual(t, "marker", w.markerObject(server, pane), mismatched)
		})
	})

	// Ported: keeps scoped reads constant and batches global discovery in a
	// mostly unbound server.
	t.Run("scoped reads and batched discovery", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			owner := caller.jsonCommand("name", "Owner")
			traced, trace := traceTmux(t, caller)
			w.humanWhoami(traced)
			small := len(trace.invocations())
			for index := range 40 {
				self.server.Run("new-window", "-d", "-t", "t:", "-n", "idle-"+strconv.Itoa(index), "/bin/sh", "-c", "exec cat")
			}
			peer := w.mockAgent(base, self.server, nil)
			second := caller.jsonCommand("add", peer.pane, "Second")
			trace.clear()
			code, doc := w.humanWhoami(traced)
			want := map[string]any{"interfaceKind": "container", "sessionState": "unknown"}
			for key, value := range owner {
				want[key] = value
			}
			requireJSONEqual(t, "whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": want})
			if calls := trace.invocations(); len(calls) != small {
				t.Fatalf("scoped whoami ran %d tmux calls, %d before: %q", len(calls), small, calls)
			}
			for _, line := range trace.invocations() {
				if strings.Contains(line, "list-panes") && (!strings.Contains(line, " -f ") || !strings.Contains(line, self.pane)) {
					t.Fatalf("unscoped pane query %q", line)
				}
			}
			trace.clear()
			var ids []any
			for _, row := range listedIdentities(t, traced) {
				ids = append(ids, row["id"])
			}
			requireJSONEqual(t, "ids", ids, []any{owner["id"], second["id"]})
			var queries []string
			for _, line := range trace.invocations() {
				if strings.Contains(line, "list-panes") {
					queries = append(queries, line)
				}
			}
			if len(queries) != 1 || !strings.Contains(queries[0], " -f ") || !strings.Contains(queries[0], self.pane) || !strings.Contains(queries[0], peer.pane) {
				t.Fatalf("global discovery queries %q", queries)
			}
			if n := len(w.rows("SELECT id FROM identities")); n != 2 {
				t.Fatalf("identities %d", n)
			}
		})
	})

	// Ported: uses global names, promotes the same UUID, and keeps saved
	// identities offline.
	t.Run("global names and promotion", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.paneCaller()
			pane := caller.env["TMUX_PANE"]
			initial := caller.jsonCommand("name", "Alice")
			requireJSONEqual(t, "name", initial, map[string]any{"bound": true, "session": map[string]any{"unbound": nil},
				"id": initial["id"], "name": "Alice", "pane": pane, "lifetime": "temporary"})
			if w.globalIdentityMarker(server, pane)["identityId"] != initial["id"] {
				t.Fatal("marker identity differs")
			}
			other := filepath.Join(w.sandbox, "other-folder")
			mkdirFixture(t, other)
			code, saved := caller.in(other, "this", "ALICE", "-s")
			want := map[string]any{}
			for key, value := range initial {
				want[key] = value
			}
			want["lifetime"] = "saved"
			if code != 0 {
				t.Fatalf("this exit %d %v", code, saved)
			}
			requireJSONEqual(t, "saved", saved, want)
			requireJSONEqual(t, "repeat name", caller.jsonCommand("name", "alice"), saved)
			whoamiCode, doc := w.humanWhoami(caller)
			withKind := map[string]any{"interfaceKind": "container", "sessionState": "unknown"}
			for key, value := range saved {
				withKind[key] = value
			}
			requireJSONEqual(t, "whoami", map[string]any{"code": whoamiCode, "doc": doc}, map[string]any{"code": 0, "doc": withKind})
			code, listing := caller.in(other, "ls")
			var live []map[string]any
			for _, raw := range listing["identities"].([]any) {
				row := raw.(map[string]any)
				delete(row, "address")
				delete(row, "driver")
				delete(row, "location")
				live = append(live, row)
			}
			if code != 0 || len(live) != 1 {
				t.Fatalf("ls %d %v", code, listing)
			}
			if _, ok := live[0]["command"].(string); !ok {
				t.Fatalf("command %v", live[0]["command"])
			}
			requireJSONEqual(t, "live", live, []map[string]any{{"id": initial["id"], "name": "Alice", "canonicalName": "alice",
				"lifetime": "saved", "presence": "active", "pane": pane, "command": live[0]["command"],
				"session": map[string]any{"activity": unknownActivity, "unbound": nil, "learning": nil, "startRefusal": nil},
				"target":  paneTarget(server, pane),
				"cwd":     strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_current_path}"))}})
			requireJSONEqual(t, "unbind", caller.jsonCommand("unbind"), map[string]any{"unbound": true, "id": initial["id"],
				"name": "Alice", "pane": pane, "lifetime": "saved", "retired": false})
			if w.paneMarker(server, pane) != "" {
				t.Fatal("unbind kept the marker")
			}
			id := initial["id"].(string)
			requireJSONEqual(t, "offline", listedIdentities(t, w), []map[string]any{offlineRow(id, "Alice", "saved")})
			w.preflightError(5, "CONFIRMATION_REQUIRED", "rm", "Alice")
			requireJSONEqual(t, "remove", w.jsonCommand("remove", "Alice", "--force"), map[string]any{"removed": true,
				"identity": map[string]any{"id": id, "name": "Alice", "canonicalName": "alice", "lifetime": "saved"}})
			if rows := listedIdentities(t, w); len(rows) != 0 {
				t.Fatalf("list after remove %v", rows)
			}
			rows := w.rows("SELECT id, retired_at_ms FROM identities")
			if len(rows) != 1 || rows[0]["id"] != id || rows[0]["retired_at_ms"] == nil {
				t.Fatalf("identities %v", rows)
			}
			w.requireNoTmux()
		})
	})

	// Ported: resolves pane selectors, preserves movement, retires dead
	// temporary names, and never kills on rm.
	t.Run("selectors movement and rm", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			peer := w.mockAgent(base, server, nil)
			named := caller.jsonCommand("add", paneTarget(server, peer.pane), "Worker")
			target := paneTarget(server, peer.pane)
			server.Run("move-window", "-s", target[:strings.LastIndex(target, ".")], "-t", "t:8")
			moved := listedIdentities(t, caller)
			if len(moved) != 1 {
				t.Fatalf("list %v", moved)
			}
			requireSubset(t, moved[0], map[string]any{"id": named["id"], "pane": peer.pane, "target": paneTarget(server, peer.pane),
				"lifetime": "temporary", "presence": "active"})
			server.Run("kill-pane", "-t", peer.pane)
			w.waitPaneGone(server, peer.pane)
			if rows := listedIdentities(t, caller); len(rows) != 0 {
				t.Fatalf("dead pane listed %v", rows)
			}
			fresh := caller.jsonCommand("add", self.pane, "worker")
			if fresh["id"] == named["id"] {
				t.Fatal("a dead temporary identity was reused")
			}
			if removed := caller.jsonCommand("rm", "worker"); removed["removed"] != true {
				t.Fatalf("rm %v", removed)
			}
			if !w.panePIDAlive(server, self.pane) || w.paneMarker(server, self.pane) != "" {
				t.Fatal("rm killed the agent or kept the marker")
			}
			code, doc := w.humanWhoami(caller)
			requireJSONEqual(t, "whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": map[string]any{
				"bound": false, "pane": self.pane, "interfaceKind": "container", "sessionState": "unknown"}})
			rows := w.rows("SELECT retired_at_ms FROM identities")
			if len(rows) != 2 || rows[0]["retired_at_ms"] == nil || rows[1]["retired_at_ms"] == nil {
				t.Fatalf("identities %v", rows)
			}
		})
	})

	// Ported: retires the identity a refused bind created on an occupied pane
	// and lets the name be reused.
	t.Run("refused bind retires its identity", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			owner := caller.jsonCommand("name", "Owner")
			caller.preflightError(5, "PANE_ALREADY_BOUND", "name", "Retry")
			refused := w.rows("SELECT id, lifetime, retired_at_ms FROM identities WHERE canonical_name = 'retry'")
			// The creation committed separately; the refusal retired it at once.
			if len(refused) != 1 || refused[0]["lifetime"] != "temporary" || refused[0]["retired_at_ms"] == nil {
				t.Fatalf("refused %v", refused)
			}
			if rows := w.rows("SELECT identity_id FROM bindings"); len(rows) != 1 || rows[0]["identity_id"] != owner["id"] {
				t.Fatalf("bindings %v", rows)
			}
			var names []any
			for _, row := range listedIdentities(t, caller) {
				names = append(names, row["name"])
			}
			requireJSONEqual(t, "names", names, []any{"Owner"})
			peer := w.mockAgent(base, self.server, nil)
			rebound := caller.jsonCommand("add", peer.pane, "retry")
			if rebound["id"] == refused[0]["id"] || rebound["lifetime"] != "temporary" || rebound["pane"] != peer.pane {
				t.Fatalf("rebound %v", rebound)
			}
		})
	})

	// Ported: binds a real descendant with complete, no-pane, no-tmux and
	// neither context without guessing the selected pane.
	for _, strip := range []string{"", "pane", "tmux", "both"} {
		t.Run("real descendant strip "+strip, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				base, server := w.defaultCatCaller()
				real := w.realCLIPane(base, server, "t", map[string]string{"REAL_CLI_STRIP": strip}, "--json", "name", "Descendant")
				server.Run("select-pane", "-t", base.env["TMUX_PANE"])
				code, doc, stderr := real.run()
				if code != 0 || stderr != "" {
					t.Fatalf("exit %d %v %q", code, doc, stderr)
				}
				requireSubset(t, doc, map[string]any{"bound": true, "session.unbound": nil, "name": "Descendant", "pane": real.pane, "lifetime": "temporary"})
				if w.globalIdentityMarker(server, real.pane)["identityId"] != doc["id"] || w.paneMarker(server, base.env["TMUX_PANE"]) != "" {
					t.Fatal("marker on the wrong pane")
				}
				var panes []any
				for _, row := range listedIdentities(t, base) {
					panes = append(panes, row["pane"])
				}
				requireJSONEqual(t, "panes", panes, []any{real.pane})
			})
		})
	}

	// Ported: keeps one identity and the attached presentation for grouped
	// and linked windows.
	for _, mode := range []string{"grouped", "linked"} {
		t.Run(mode+" presentation", func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				base, server := w.catCaller()
				pane := base.env["TMUX_PANE"]
				identity := base.jsonCommand("name", "Grouped")
				if mode == "grouped" {
					server.Run("new-session", "-d", "-t", "t", "-s", "attached")
				} else {
					server.Run("new-session", "-d", "-s", "attached", "/bin/sh", "-c", "exec cat")
					target := paneTarget(server, pane)
					server.Run("link-window", "-s", target[:strings.LastIndex(target, ".")], "-t", "attached:")
				}
				attachClient(t, server, "attached")
				live := listedIdentities(t, base)
				if len(live) != 1 {
					t.Fatalf("live %v", live)
				}
				requireSubset(t, live[0], map[string]any{"id": identity["id"], "pane": pane, "presence": "active"})
				target, _ := live[0]["target"].(string)
				match := regexp.MustCompile(`^attached:(\d+)\.`).FindStringSubmatch(target)
				if match == nil {
					t.Fatalf("target %q", target)
				}
				scoped := base.jsonCommand("ls", pane)
				requireSubset(t, scoped, map[string]any{"pane.id": pane, "pane.target": target})
				// Core publishes the host's own session and window beside the
				// displayed target.
				raw := base.jsonCommand("ls")["identities"].([]any)[0].(map[string]any)
				location := map[string]any{"host": "tmux", "session": "attached", "window": match[1]}
				requireJSONEqual(t, "location", raw["location"], location)
				requireJSONEqual(t, "scoped location", field(scoped, "pane.location"), location)
				if n := len(w.rows("SELECT id FROM bindings")); n != 1 {
					t.Fatalf("bindings %d", n)
				}
			})
		})
	}

	// Ported: rolls back a failed post-publication verification and recovers
	// an orphan marker on retry.
	t.Run("orphan marker recovery", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(nil)
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrierFor(t, traced, "after", "publish")
			binder := traced.startCLI("--json", "name", "Retry")
			barrier.applied()
			orphan := w.globalIdentityMarker(self.server, self.pane)
			if len(w.rows("SELECT id FROM bindings")) != 0 {
				t.Fatal("binding committed before verification")
			}
			if rows := w.rows("SELECT id, retired_at_ms FROM identities"); len(rows) != 1 || rows[0]["id"] != orphan["identityId"] || rows[0]["retired_at_ms"] != nil {
				t.Fatalf("identities %v", rows)
			}
			// Kill only this CLI while its marker is visible but uncommitted.
			if err := binder.cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			<-binder.done
			if binder.cmd.ProcessState.ExitCode() == 0 {
				t.Fatal("killed binder succeeded")
			}
			barrier.release()
			if len(w.rows("SELECT id FROM bindings")) != 0 {
				t.Fatal("killed binder committed")
			}
			offline := listedIdentities(t, caller)
			if len(offline) != 1 {
				t.Fatalf("offline %v", offline)
			}
			requireSubset(t, offline[0], map[string]any{"id": orphan["identityId"], "presence": "offline", "pane": nil})
			requireJSONEqual(t, "orphan marker", w.globalIdentityMarker(self.server, self.pane), orphan)
			retry := caller.jsonCommand("name", "Retry")
			marker := w.globalIdentityMarker(self.server, self.pane)
			if retry["id"] != orphan["identityId"] || marker["bindingId"] == orphan["bindingId"] {
				t.Fatalf("retry %v marker %v", retry, marker)
			}
			if rows := w.rows("SELECT id, identity_id FROM bindings"); len(rows) != 1 || rows[0]["id"] != marker["bindingId"] || rows[0]["identity_id"] != retry["id"] {
				t.Fatalf("bindings %v", rows)
			}
		})
	})

	// Ported: does not publish success when the pane disappears during
	// publication.
	t.Run("pane disappears during publication", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			peer := w.mockAgent(base, self.server, nil)
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrier(t, traced)
			adding := traced.startCLI("--json", "add", peer.pane, "Vanished")
			barrier.entered()
			self.server.Run("kill-pane", "-t", peer.pane)
			barrier.release()
			<-adding.done
			if code := adding.cmd.ProcessState.ExitCode(); code != 1 || strings.Contains(adding.stdout.String(), `"bound":true`) ||
				field(jsonValue(t, adding.stdout.Bytes()).(map[string]any), "error.code") != "RECONCILIATION_FAILED" {
				t.Fatalf("exit %d %q", code, adding.stdout.String())
			}
			if len(w.rows("SELECT id FROM bindings")) != 0 {
				t.Fatal("binding committed")
			}
			if rows := w.rows("SELECT canonical_name, retired_at_ms FROM identities"); len(rows) != 1 || rows[0]["canonical_name"] != "vanished" || rows[0]["retired_at_ms"] != nil {
				t.Fatalf("identities %v", rows)
			}
			if w.paneMarker(self.server, self.pane) != "" {
				t.Fatal("caller pane was marked")
			}
		})
	})

	// Ported: routes foreign removal by its recorded socket without touching
	// an equal local pane ID.
	t.Run("foreign removal by recorded socket", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			first, firstServer := w.paneCaller()
			second, secondServer := w.paneCaller()
			pane := first.env["TMUX_PANE"]
			alice := first.jsonCommand("name", "Alice", "-s")
			bob := second.jsonCommand("name", "Bob")
			if second.env["TMUX_PANE"] != pane {
				t.Fatalf("pane IDs differ: %s %s", pane, second.env["TMUX_PANE"])
			}
			var rows [][]any
			for _, row := range listedIdentities(t, second) {
				rows = append(rows, []any{row["id"], row["presence"]})
			}
			requireJSONEqual(t, "list", rows, [][]any{{alice["id"], "active"}, {bob["id"], "active"}})
			second.jsonCommand("rm", "Alice", "--force")
			if w.paneMarker(firstServer, pane) != "" || w.globalIdentityMarker(secondServer, pane)["identityId"] != bob["id"] {
				t.Fatal("removal touched the wrong pane")
			}
			if !w.panePIDAlive(firstServer, pane) || !w.panePIDAlive(secondServer, pane) {
				t.Fatal("rm killed a pane process")
			}
			// The second server ends, as the e2e fixture did; global
			// visibility then reconciles conclusive foreign death too.
			secondServer.Run("kill-server")
			if err := os.RemoveAll(filepath.Dir(secondServer.Socket)); err != nil {
				t.Fatal(err)
			}
			if rows := listedIdentities(t, first); len(rows) != 0 {
				t.Fatalf("list after foreign death %v", rows)
			}
			for _, row := range w.rows("SELECT retired_at_ms FROM identities") {
				if row["retired_at_ms"] == nil {
					t.Fatal("an identity was not retired")
				}
			}
		})
	})

	// A bare kill-server can leave its socket behind. A socket that refuses
	// connections, with the recorded server process gone, is conclusive
	// foreign loss like a missing socket (#7841).
	t.Run("foreign loss behind a refusing socket", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			observer, _ := w.paneCaller()
			temporary, server := w.paneCaller()
			bob := temporary.jsonCommand("name", "Bob")
			saved := *temporary
			saved.env = maps.Clone(temporary.env)
			saved.env["TMUX_PANE"] = strings.TrimSpace(server.Run("split-window", "-d", "-P", "-F", "#{pane_id}"))
			carol := saved.jsonCommand("name", "Carol", "-s")
			pid, err := strconv.Atoi(strings.TrimSpace(server.Run("display-message", "-p", "#{pid}")))
			if err != nil {
				t.Fatal(err)
			}
			// Killing this server is allowed only because this test started
			// it, on a private socket tmuxtest asserted is not the host's.
			server.Run("kill-server")
			waitForPrivateFake(t, t.Context(), func() (bool, error) {
				found, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), pid)
				return err == nil && found.State == runtime.Gone, nil
			})
			// tmux may unlink its socket on a clean exit; leave one behind
			// as an abrupt exit does, without a listener.
			if _, err := os.Lstat(server.Socket); errors.Is(err, os.ErrNotExist) {
				listener, err := net.Listen("unix", server.Socket)
				if err != nil {
					t.Fatal(err)
				}
				listener.(*net.UnixListener).SetUnlinkOnClose(false)
				if err := listener.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if info, err := os.Lstat(server.Socket); err != nil || info.Mode()&os.ModeSocket == 0 {
				t.Fatalf("stale socket %v %v", info, err)
			}
			if conn, err := net.Dial("unix", server.Socket); err == nil || !strings.Contains(err.Error(), "connection refused") {
				if conn != nil {
					_ = conn.Close()
				}
				t.Fatalf("stale socket does not refuse: %v", err)
			}
			requireJSONEqual(t, "list after foreign loss", listedIdentities(t, observer),
				[]map[string]any{offlineRow(carol["id"].(string), "Carol", "saved")})
			retired := map[any]bool{}
			for _, row := range w.rows("SELECT id, retired_at_ms FROM identities") {
				retired[row["id"]] = row["retired_at_ms"] != nil
			}
			if len(retired) != 2 || !retired[bob["id"]] || retired[carol["id"]] {
				t.Fatalf("retired %v", retired)
			}
		})
	})
}
