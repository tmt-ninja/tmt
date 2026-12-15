package cli

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func markPane(server *tmuxtest.Server, pane string) {
	server.Run("select-pane", "-t", pane, "-m")
}

func markedPane(server *tmuxtest.Server) string {
	return strings.TrimSpace(server.Run("list-panes", "-a", "-f", "#{pane_marked}", "-F", "#{pane_id}"))
}

// withoutPane is the caller on its server with no pane of its own.
func (w *cliProcessWorld) withoutPane() *cliProcessWorld {
	out := *w
	out.env = maps.Clone(w.env)
	delete(out.env, "TMUX_PANE")
	return &out
}

// metadataBarrier holds the traced caller's next agent-marker write.
type metadataBarrier struct {
	t   *testing.T
	dir string
}

func newMetadataBarrier(t *testing.T, traced *cliProcessWorld) *metadataBarrier {
	t.Helper()
	return newMetadataBarrierFor(t, traced, "before", "publish")
}

// newMetadataBarrierFor holds the traced caller's next agent-marker write of
// operation (publish or clear), before or after it runs (phase).
func newMetadataBarrierFor(t *testing.T, traced *cliProcessWorld, phase, operation string) *metadataBarrier {
	t.Helper()
	traced.env["TMT_TEST_METADATA_BARRIER_PHASE"], traced.env["TMT_TEST_METADATA_BARRIER_OPERATION"] = phase, operation
	dir := filepath.Join(t.TempDir(), "barrier")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	traced.env["TMT_TEST_METADATA_BARRIER"] = dir
	return &metadataBarrier{t: t, dir: dir}
}

func (b *metadataBarrier) entered() { b.t.Helper(); b.reached("entered") }

func (b *metadataBarrier) applied() { b.t.Helper(); b.reached("applied") }

func (b *metadataBarrier) reached(name string) {
	b.t.Helper()
	waitForPrivateFake(b.t, b.t.Context(), func() (bool, error) {
		_, err := os.Stat(filepath.Join(b.dir, name))
		return err == nil, nil
	})
}

func (b *metadataBarrier) release() { writeFixture(b.t, filepath.Join(b.dir, "release"), "") }

// Ported: explicit marked-pane binding (marked-binding.e2e).
func TestMarkedBindingProcess(t *testing.T) {
	t.Parallel()
	// Ported: binds the marked pane without caller discovery and preserves
	// repeat, save, conflicts, and the mark.
	t.Run("binds the marked pane", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			peer := w.mockAgent(base, server, nil)
			markPane(server, peer.pane)
			if markedPane(server) != peer.pane {
				t.Fatalf("marked %q", markedPane(server))
			}
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			badge := func(pane string) string {
				return strings.TrimSpace(server.Run("show-options", "-p", "-qv", "-t", pane, w.badgeOption()))
			}
			initial := pinnedOutside(t, caller, server).jsonCommand("marked", "Reviewer")
			requireSubset(t, initial, map[string]any{"bound": true, "name": "Reviewer", "pane": peer.pane, "lifetime": "temporary"})
			if markedPane(server) != peer.pane || w.paneMarker(server, self.pane) != "" || badge(peer.pane) != "Reviewer (tmt)" {
				t.Fatalf("after bind: marked %q, self marker %q, badge %q", markedPane(server), w.paneMarker(server, self.pane), badge(peer.pane))
			}
			saved := caller.withoutPane().jsonCommand("marked", "Reviewer", "--save")
			requireSubset(t, saved, map[string]any{"id": initial["id"], "pane": peer.pane, "lifetime": "saved"})
			caller.preflightError(5, "PANE_ALREADY_BOUND", "marked", "Other")
			if markedPane(server) != peer.pane || badge(peer.pane) != "Reviewer (tmt)" {
				t.Fatal("conflict changed the mark or badge")
			}
			markPane(server, self.pane)
			caller.preflightError(5, "NAME_ALREADY_ACTIVE", "marked", "Reviewer")
			if markedPane(server) != self.pane || w.paneMarker(server, self.pane) != "" || badge(self.pane) != "" {
				t.Fatal("active-name refusal changed the marked pane")
			}
		})
	})

	// Ported: fails clearly for no mark, invalid names, and inaccessible
	// selected servers without fallback.
	t.Run("failures without fallback", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(nil)
			server := self.server
			missing := caller.run("marked", "Missing", "--json")
			if missing.ExitCode != 3 {
				t.Fatalf("missing %+v", missing)
			}
			requireJSONEqual(t, "no mark", w.documentOf(missing, nil)["error"], map[string]any{"code": "MARKED_PANE_NOT_FOUND",
				"message": "No marked pane was found on the selected tmux server.", "suggestion": "Mark the intended pane in tmux, then retry."})
			w.requireNoDatabase()
			markPane(server, self.pane)
			caller.preflightError(1, "INVALID_NAME", "marked", "bad\x7f")
			after := w.durableIdentityState()
			if len(after["identities"].([]map[string]any)) != 0 || len(after["bindings"].([]map[string]any)) != 0 || markedPane(server) != self.pane {
				t.Fatalf("invalid name stored %v", after)
			}
			inaccessible := caller.withoutPane()
			pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
			inaccessible.env["TMUX"] = server.Socket + ".missing," + pid + ",0"
			inaccessible.preflightError(1, "RECONCILIATION_FAILED", "marked", "Elsewhere")
			requireJSONEqual(t, "state", w.durableIdentityState(), after)
			if w.paneMarker(server, self.pane) != "" {
				t.Fatal("fallback bound the caller's pane")
			}
		})
	})

	// Ported: uses only the invocation-selected server when two private
	// servers have marks.
	t.Run("only the selected server", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			first, firstSelf, firstBase := w.agentWorld(nil)
			_, secondSelf, secondBase := w.agentWorld(nil)
			firstPeer := w.mockAgent(firstBase, firstSelf.server, nil)
			secondPeer := w.mockAgent(secondBase, secondSelf.server, nil)
			markPane(firstSelf.server, firstPeer.pane)
			markPane(secondSelf.server, secondPeer.pane)
			local := first.withoutPane().jsonCommand("marked", "Local")
			if local["pane"] != firstPeer.pane || w.paneMarker(firstSelf.server, firstPeer.pane) == "" ||
				w.paneMarker(secondSelf.server, secondPeer.pane) != "" ||
				markedPane(firstSelf.server) != firstPeer.pane || markedPane(secondSelf.server) != secondPeer.pane {
				t.Fatalf("local %v", local)
			}
		})
	})

	// Ported: freezes the resolved target across mark changes and fails if
	// that target disappears.
	t.Run("frozen target", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			first := w.mockAgent(base, server, nil)
			second := w.mockAgent(base, server, nil)
			markPane(server, first.pane)
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrier(t, traced)
			binding := traced.startCLI("--json", "marked", "Frozen")
			barrier.entered()
			markPane(server, second.pane)
			barrier.release()
			if code, doc := binding.wait(); code != 0 || doc["pane"] != first.pane {
				t.Fatalf("frozen exit %d %v", code, doc)
			}
			if markedPane(server) != second.pane || w.paneMarker(server, first.pane) == "" || w.paneMarker(server, second.pane) != "" {
				t.Fatal("binding did not stay on the resolved pane")
			}
			traced, _ = traceTmux(t, caller)
			barrier = newMetadataBarrier(t, traced)
			vanishing := traced.startCLI("--json", "marked", "Vanished")
			barrier.entered()
			server.Run("kill-pane", "-t", second.pane)
			barrier.release()
			<-vanishing.done
			if code := vanishing.cmd.ProcessState.ExitCode(); code != 1 || strings.Contains(vanishing.stdout.String(), `"bound":true`) ||
				field(jsonValue(t, vanishing.stdout.Bytes()).(map[string]any), "error.code") != "RECONCILIATION_FAILED" {
				t.Fatalf("vanished exit %d %q %q", code, vanishing.stdout.String(), vanishing.stderr.String())
			}
			state := w.durableIdentityState()
			if len(state["bindings"].([]map[string]any)) != 1 {
				t.Fatalf("bindings %v", state["bindings"])
			}
			rows := w.rows("SELECT retired_at_ms FROM identities WHERE canonical_name = 'vanished'")
			if len(rows) != 1 || rows[0]["retired_at_ms"] != nil {
				t.Fatalf("vanished identity %v", rows)
			}
		})
	})
}
