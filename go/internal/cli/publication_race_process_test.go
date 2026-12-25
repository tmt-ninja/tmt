package cli

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// The metadata barrier stops a command inside the three-second publication
// context. Reopening SQLite for every count repeatedly loads the schema under
// -race while that clock runs. Reuse connections, never a read transaction.
type publicationObserver struct {
	*cliProcessWorld
	reader, writer *sql.DB
}

func (w *cliProcessWorld) publicationObserver() publicationObserver {
	w.t.Helper()
	open := func(dsn string) *sql.DB {
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			w.t.Fatal(err)
		}
		w.t.Cleanup(func() {
			if err := db.Close(); err != nil {
				w.t.Error(err)
			}
		})
		return db
	}
	return publicationObserver{
		cliProcessWorld: w,
		reader:          open(storagetest.ReadOnlyOracleDSN(w.database)),
		writer:          open(w.database + "?_pragma=busy_timeout(0)"),
	}
}

func (w publicationObserver) pendingReservations(canonical string) int64 {
	w.t.Helper()
	var n int64
	if err := w.reader.QueryRowContext(w.ctx, `SELECT COUNT(*) FROM binding_reservations r
		JOIN identities i ON i.id = r.identity_id WHERE i.canonical_name = ?`, canonical).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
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
func (w publicationObserver) writerIsLocked() bool {
	w.t.Helper()
	conn, err := w.writer.Conn(w.ctx)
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

func (w publicationObserver) requireCounts(want map[string]int64) {
	w.t.Helper()
	got := storagetest.QueryRows(w.t, w.ctx, w.reader, `SELECT
		(SELECT COUNT(*) FROM identities) AS identities,
		(SELECT COUNT(*) FROM bindings) AS bindings,
		(SELECT COUNT(*) FROM role_profiles) AS profiles`)[0]
	for key, value := range want {
		if got[key] != value {
			w.t.Fatalf("counts %v, want %v", got, want)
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
			observer := w.publicationObserver()
			caller, self, _ := w.agentWorld(nil)
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrier(t, traced)
			binder := traced.startHeldCLI("--json", "name", "Published")
			barrier.entered()
			observer.requireCounts(map[string]int64{"identities": 1, "bindings": 0, "profiles": 0})
			if observer.pendingReservations("published") != 1 || observer.writerIsLocked() {
				t.Fatal("reservation missing or writer locked during publication")
			}
			listed := false
			for _, row := range caller.jsonCommand("list")["identities"].([]any) {
				item := row.(map[string]any)
				listed = listed || (item["name"] == "Published" && item["presence"] == "offline" && item["pane"] == nil)
			}
			if !listed || observer.writerIsLocked() {
				t.Fatal("unpublished identity not listed offline, or writer locked")
			}
			observer.requireCounts(map[string]int64{"bindings": 0})
			barrier.release()
			succeeded(t, binder)
			if observer.pendingReservations("published") != 0 {
				t.Fatal("reservation kept after publication")
			}
			observer.requireCounts(map[string]int64{"identities": 1, "bindings": 1})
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
				observer := w.publicationObserver()
				caller, self, base := w.agentWorld(nil)
				peer := w.mockAgent(base, self.server, nil)
				traced, _ := traceTmux(t, caller)
				barrier := newMetadataBarrier(t, traced)
				binder := traced.startHeldCLI("--json", "name", "Anchor")
				barrier.entered()
				if observer.writerIsLocked() {
					t.Fatal("writer locked during publication")
				}
				var contender *runningCLI
				if step.code != "" {
					contender = traced.startCLI(step.args(peer.pane)...)
					code, doc := contender.wait()
					if code != step.exit || field(doc, "error.code") != step.code {
						t.Fatalf("contender exit %d %v", code, doc)
					}
					if observer.writerIsLocked() {
						t.Fatal("writer locked after contender refusal")
					}
				} else {
					contender = traced.startHeldCLI(step.args(peer.pane)...)
					// A reader can see the reservation before BEGIN IMMEDIATE
					// succeeds. Never retry a lost anchor while waiting for both.
					waitForPrivateFake(t, t.Context(), func() (bool, error) {
						if n := observer.pendingReservations("anchor"); n != 1 {
							t.Fatalf("anchor reservations while waiting for challenger = %d, want 1", n)
						}
						return observer.pendingReservations("challenger") == 1 && !observer.writerIsLocked(), nil
					})
				}
				if n := observer.pendingReservations("anchor"); n != 1 {
					t.Fatalf("anchor reservations before publication = %d, want 1", n)
				}
				barrier.release()
				winner := succeeded(t, binder)
				if step.code == "" {
					succeeded(t, contender)
				}
				observer.requireCounts(map[string]int64{"identities": step.ids, "bindings": step.bindings})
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
			observer := w.publicationObserver()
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
			observer.requireCounts(map[string]int64{"identities": 1, "bindings": 0, "profiles": 1})
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrierFor(t, traced, "after", "publish")
			killed := traced.startHeldCLI("--json", "name", "Preserved")
			barrier.applied()
			if !strings.Contains(w.paneMarker(self.server, self.pane), "Preserved") {
				t.Fatal("marker not applied")
			}
			observer.requireCounts(map[string]int64{"identities": 1, "bindings": 0, "profiles": 1})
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
			// The mark was written, so the listing names the pane that has it (#9319).
			marked := offlineRow(id, "Preserved", "saved")
			marked["marked"] = map[string]any{"pane": self.pane, "nextStep": flavor.Binary + " add --save " + self.pane + " Preserved"}
			requireJSONEqual(t, "list", listedIdentities(t, caller), []map[string]any{marked})
			observer.requireCounts(map[string]int64{"identities": 1, "bindings": 0, "profiles": 1})
			requireJSONEqual(t, "identity", w.identityRowNamed("preserved"), identity)
			requireJSONEqual(t, "profile", w.profileRow(id), profile)
			caller.jsonCommand("name", "Preserved")
			if got := field(caller.jsonCommand("role", "show", "--identity", "Preserved"), "role.content"); got != "Keep this profile" {
				t.Fatalf("restored profile %v", got)
			}
			requireJSONEqual(t, "identity after rebind", w.identityRowNamed("preserved"), identity)
			requireJSONEqual(t, "profile after rebind", w.profileRow(id), profile)
			observer.requireCounts(map[string]int64{"identities": 1, "bindings": 1, "profiles": 1})
		})
	})

	// Ported: keeps a replacement marker when an earlier unbind clear resumes.
	t.Run("replacement survives a resumed clear", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			observer := w.publicationObserver()
			caller, self, _ := w.agentWorld(nil)
			caller.jsonCommand("name", "OldIdentity")
			caller.jsonCommand("role", "set", "Retain during replacement")
			identity := w.identityRowNamed("oldidentity")
			profile := w.profileRow(identity["id"].(string))
			traced, _ := traceTmux(t, caller)
			barrier := newMetadataBarrierFor(t, traced, "before", "clear")
			unbinder := traced.startHeldCLI("--json", "unbind")
			barrier.entered()
			if !strings.Contains(w.paneMarker(self.server, self.pane), "OldIdentity") || observer.writerIsLocked() {
				t.Fatal("marker cleared early or writer locked")
			}
			observer.requireCounts(map[string]int64{"bindings": 0, "profiles": 1})
			succeeded(t, caller.startCLI("--json", "name", "NewIdentity"))
			observer.requireCounts(map[string]int64{"bindings": 1, "profiles": 1})
			if !strings.Contains(w.paneMarker(self.server, self.pane), "NewIdentity") {
				t.Fatal("replacement marker missing")
			}
			barrier.release()
			requireSubset(t, succeeded(t, unbinder), map[string]any{"unbound": true, "name": "OldIdentity"})
			if !strings.Contains(w.paneMarker(self.server, self.pane), "NewIdentity") {
				t.Fatal("the resumed clear removed the replacement marker")
			}
			observer.requireCounts(map[string]int64{"bindings": 1, "profiles": 1})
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

// Only commands deliberately blocked inside tmux use the barrier fixture.
// Otherwise the normal one-second operation deadline can undo the very
// publication the test is inspecting before it releases or kills the binder.
func (w cliProcessWorld) startHeldCLI(args ...string) *runningCLI {
	w.t.Helper()
	tags := "-tags=tmuxbudgetfixture"
	if flavor.NativeCompatible {
		tags = "-tags=nativecompat,tmuxbudgetfixture"
	}
	w.executable = filepath.Join(w.t.TempDir(), flavor.Binary)
	if err := clitest.LinkBuild(w.t.Context(), w.executable, "../../cmd/tmt", tags); err != nil {
		w.t.Fatalf("link tmux-budget fixture: %v", err)
	}
	return w.startCLI(args...)
}
