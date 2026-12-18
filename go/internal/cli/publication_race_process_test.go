package cli

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func (w *cliProcessWorld) durableCounts() map[string]int64 {
	w.t.Helper()
	counts := map[string]int64{}
	for key, table := range map[string]string{"identities": "identities", "bindings": "bindings", "profiles": "role_profiles"} {
		counts[key] = w.rows("SELECT COUNT(*) AS n FROM " + table)[0]["n"].(int64)
	}
	return counts
}

func (w *cliProcessWorld) pendingReservations(canonical string) int64 {
	w.t.Helper()
	return w.rows(`SELECT COUNT(*) AS n FROM binding_reservations r JOIN identities i ON i.id = r.identity_id
		WHERE i.canonical_name = '` + canonical + `'`)[0]["n"].(int64)
}

func (w *cliProcessWorld) identityRowNamed(canonical string) map[string]any {
	w.t.Helper()
	rows := w.rows("SELECT id, name, canonical_name FROM identities WHERE canonical_name = '" + canonical + "'")
	if len(rows) != 1 {
		w.t.Fatalf("identity %s: %v", canonical, rows)
	}
	return rows[0]
}

func (w *cliProcessWorld) profileRow(id string) []map[string]any {
	w.t.Helper()
	return w.rows("SELECT identity_id, content FROM role_profiles WHERE identity_id = '" + id + "'")
}

// writerIsLocked reports whether another process holds the write lock.
func (w *cliProcessWorld) writerIsLocked() bool {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.database+"?_pragma=busy_timeout(0)")
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(w.ctx, "BEGIN IMMEDIATE"); err != nil {
		if text := strings.ToLower(err.Error()); strings.Contains(text, "busy") || strings.Contains(text, "locked") {
			return true
		}
		w.t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.WithoutCancel(w.ctx), "ROLLBACK"); err != nil {
		w.t.Fatal(err)
	}
	return false
}

func requireCounts(t *testing.T, w *cliProcessWorld, want map[string]int64) {
	t.Helper()
	got := w.durableCounts()
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("counts %v, want %v", got, want)
		}
	}
}

// assertPublished checks that name is bound to the agent's pane in whoami
// and list, and that a talk reaches that pane.
func assertPublished(t *testing.T, caller *cliProcessWorld, self *mockAgent, name string) {
	t.Helper()
	requireSubset(t, caller.jsonCommand("whoami"), map[string]any{"bound": true, "name": name})
	found := false
	for _, row := range listedIdentities(t, caller) {
		found = found || (row["name"] == name && row["pane"] == self.pane)
	}
	if !found {
		t.Fatalf("%s is not listed on %s", name, self.pane)
	}
	message := "publication-" + name
	talk := caller.jsonCommand("talk", name, message, "--timeout", "5")
	if response, _ := talk["response"].(string); talk["status"] != "completed" || !strings.Contains(response, "mock-agent response: "+message) {
		t.Fatalf("talk %v", talk)
	}
	self.waitEvent("submitted", talk["requestId"].(string))
}

// succeeded waits for a running CLI and returns its document after a
// successful exit.
func succeeded(t *testing.T, run *runningCLI) map[string]any {
	t.Helper()
	code, doc := run.wait()
	if code != 0 {
		t.Fatalf("exit %d %v", code, doc)
	}
	return doc
}

// Ported: crash-safe identity publication (publication-race.e2e). Its
// harness self-test ("cleans a paused CLI process when a scenario throws")
// stays in TypeScript.
func TestPublicationRaceProcess(t *testing.T) {
	t.Parallel()
	// Ported: keeps an unpublished binding offline while an observer and
	// writer proceed.
	t.Run("unpublished binding stays offline", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(nil)
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrier(t, traced)
			// The held binder outlasts the 1 s tmux budget while list runs;
			// its go build raises that budget (tmuxbudgetfixture).
			held := *traced
			held.executable = budgetFixture(t, w)
			binder := held.startCLI("--json", "name", "Published")
			barrier.entered()
			requireCounts(t, w, map[string]int64{"identities": 1, "bindings": 0, "profiles": 0})
			if w.pendingReservations("published") != 1 || w.writerIsLocked() {
				t.Fatal("reservation missing or writer locked during publication")
			}
			listed := false
			for _, row := range caller.jsonCommand("list")["identities"].([]any) {
				item := row.(map[string]any)
				listed = listed || (item["name"] == "Published" && item["presence"] == "offline" && item["pane"] == nil)
			}
			if !listed || w.writerIsLocked() {
				t.Fatal("unpublished identity not listed offline, or writer locked")
			}
			requireCounts(t, w, map[string]int64{"bindings": 0})
			barrier.release()
			succeeded(t, binder)
			if w.pendingReservations("published") != 0 {
				t.Fatal("reservation kept after publication")
			}
			requireCounts(t, w, map[string]int64{"identities": 1, "bindings": 1})
			assertPublished(t, caller, self, "Published")
		})
	})

	// Ported: serializes each contender without deleting the winner.
	for _, step := range []struct {
		label         string
		args          func(peer string) []string
		code          string
		exit          int
		retired       bool
		bindings, ids int64
	}{
		{"same name on another pane", func(peer string) []string { return []string{"--json", "add", peer, "Anchor"} }, "RECONCILIATION_FAILED", 1, false, 1, 1},
		{"different name on the same pane", func(string) []string { return []string{"--json", "name", "Challenger"} }, "PANE_ALREADY_BOUND", 5, true, 1, 2},
		{"same canonical name on the same pane", func(string) []string { return []string{"--json", "name", "ａｎｃｈｏｒ"} }, "PANE_ALREADY_BOUND", 5, false, 1, 1},
		{"different name on another pane", func(peer string) []string { return []string{"--json", "add", peer, "Challenger"} }, "", 0, false, 2, 2},
	} {
		t.Run("serializes "+step.label, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				caller, self, base := w.agentWorld(nil)
				peer := w.mockAgent(base, self.server, nil)
				traced, _ := traceTmux(t, caller)
				barrier := newMetadataBarrier(t, traced)
				// Each process held at the barrier outlasts the 1 s tmux budget
				// while the other runs; its go build raises that budget. That is
				// the binder, and a contender that publishes on its own pane.
				held := *traced
				held.executable = budgetFixture(t, w)
				binder := held.startCLI("--json", "name", "Anchor")
				barrier.entered()
				if w.writerIsLocked() {
					t.Fatal("writer locked during publication")
				}
				var contender *runningCLI
				if step.code != "" {
					contender = traced.startCLI(step.args(peer.pane)...)
					code, doc := contender.wait()
					if code != step.exit || field(doc, "error.code") != step.code {
						t.Fatalf("contender exit %d %v", code, doc)
					}
					if w.writerIsLocked() {
						t.Fatal("writer locked after contender refusal")
					}
				} else {
					contender = held.startCLI(step.args(peer.pane)...)
					// A reader can see the reservation before BEGIN IMMEDIATE
					// succeeds. Never retry a lost anchor while waiting for both.
					waitForPrivateFake(t, t.Context(), func() (bool, error) {
						if n := w.pendingReservations("anchor"); n != 1 {
							t.Fatalf("anchor reservations while waiting for challenger = %d, want 1", n)
						}
						return w.pendingReservations("challenger") == 1 && !w.writerIsLocked(), nil
					})
				}
				if n := w.pendingReservations("anchor"); n != 1 {
					t.Fatalf("anchor reservations before publication = %d, want 1", n)
				}
				barrier.release()
				winner := succeeded(t, binder)
				if step.code == "" {
					succeeded(t, contender)
				}
				requireCounts(t, w, map[string]int64{"identities": step.ids, "bindings": step.bindings})
				if w.identityRowNamed("anchor")["id"] != winner["id"] {
					t.Fatal("the winner's identity was replaced")
				}
				// A refused contender's separately committed creation is retired.
				if step.retired && !w.durableRetired("challenger") {
					t.Fatal("refused challenger is not retired")
				}
				assertPublished(t, caller, self, "Anchor")
			})
		})
	}

	// Ported: rolls back a killed post-metadata publication while retaining
	// profile state for rebind.
	t.Run("killed post-metadata publication", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(nil)
			caller.jsonCommand("name", "Preserved", "-s")
			caller.jsonCommand("role", "set", "Keep this profile")
			caller.jsonCommand("unbind")
			identity := w.identityRowNamed("preserved")
			id := identity["id"].(string)
			profile := w.profileRow(id)
			if len(profile) != 1 || profile[0]["content"] != "Keep this profile" {
				t.Fatalf("profile %v", profile)
			}
			requireCounts(t, w, map[string]int64{"identities": 1, "bindings": 0, "profiles": 1})
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrierFor(t, traced, "after", "publish")
			killed := traced.startCLI("--json", "name", "Preserved")
			barrier.applied()
			if !strings.Contains(w.paneMarker(self.server, self.pane), "Preserved") {
				t.Fatal("marker not applied")
			}
			requireCounts(t, w, map[string]int64{"identities": 1, "bindings": 0, "profiles": 1})
			if err := killed.cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			<-killed.done
			if killed.cmd.ProcessState.ExitCode() == 0 {
				t.Fatal("killed binder succeeded")
			}
			barrier.release()
			code, doc := w.humanWhoami(caller)
			requireJSONEqual(t, "whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": map[string]any{
				"bound": false, "pane": self.pane, "interfaceKind": "container", "sessionState": "unknown"}})
			requireJSONEqual(t, "list", listedIdentities(t, caller), []map[string]any{offlineRow(id, "Preserved", "saved")})
			requireCounts(t, w, map[string]int64{"identities": 1, "bindings": 0, "profiles": 1})
			requireJSONEqual(t, "identity", w.identityRowNamed("preserved"), identity)
			requireJSONEqual(t, "profile", w.profileRow(id), profile)
			caller.jsonCommand("name", "Preserved")
			if got := field(caller.jsonCommand("role", "show", "--identity", "Preserved"), "role.content"); got != "Keep this profile" {
				t.Fatalf("restored profile %v", got)
			}
			requireJSONEqual(t, "identity after rebind", w.identityRowNamed("preserved"), identity)
			requireJSONEqual(t, "profile after rebind", w.profileRow(id), profile)
			requireCounts(t, w, map[string]int64{"identities": 1, "bindings": 1, "profiles": 1})
		})
	})

	// Ported: keeps a replacement marker when an earlier unbind clear resumes.
	t.Run("replacement survives a resumed clear", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(nil)
			caller.jsonCommand("name", "OldIdentity")
			caller.jsonCommand("role", "set", "Retain during replacement")
			identity := w.identityRowNamed("oldidentity")
			profile := w.profileRow(identity["id"].(string))
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrierFor(t, traced, "before", "clear")
			unbinder := traced.startCLI("--json", "unbind")
			barrier.entered()
			if !strings.Contains(w.paneMarker(self.server, self.pane), "OldIdentity") || w.writerIsLocked() {
				t.Fatal("marker cleared early or writer locked")
			}
			requireCounts(t, w, map[string]int64{"bindings": 0, "profiles": 1})
			succeeded(t, caller.startCLI("--json", "name", "NewIdentity"))
			requireCounts(t, w, map[string]int64{"bindings": 1, "profiles": 1})
			if !strings.Contains(w.paneMarker(self.server, self.pane), "NewIdentity") {
				t.Fatal("replacement marker missing")
			}
			barrier.release()
			requireSubset(t, succeeded(t, unbinder), map[string]any{"unbound": true, "name": "OldIdentity"})
			if !strings.Contains(w.paneMarker(self.server, self.pane), "NewIdentity") {
				t.Fatal("the resumed clear removed the replacement marker")
			}
			requireCounts(t, w, map[string]int64{"bindings": 1, "profiles": 1})
			rows := listedIdentities(t, caller)
			if len(rows) != 1 || rows[0]["name"] != "NewIdentity" || rows[0]["pane"] != self.pane {
				t.Fatalf("list %v", rows)
			}
			requireJSONEqual(t, "old identity", w.identityRowNamed("oldidentity"), identity)
			requireJSONEqual(t, "old profile", w.profileRow(identity["id"].(string)), profile)
			assertPublished(t, caller, self, "NewIdentity")
		})
	})
}

// budgetFixture is the go arm's tmt built with the tmuxbudgetfixture tag;
// the native arm keeps its own executable.
func budgetFixture(t *testing.T, w *cliProcessWorld) string {
	t.Helper()
	if strings.HasSuffix(t.Name(), "/native") {
		return w.executable
	}
	tags := "-tags=tmuxbudgetfixture"
	if flavor.NativeCompatible {
		tags = "-tags=nativecompat,tmuxbudgetfixture"
	}
	binary := filepath.Join(t.TempDir(), flavor.Binary)
	if err := clitest.LinkBuild(t.Context(), binary, "../../cmd/tmt", tags); err != nil {
		t.Fatalf("link tmux-budget fixture: %v", err)
	}
	return binary
}
