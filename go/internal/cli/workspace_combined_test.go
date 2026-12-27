package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestCombinedRestorePreview(t *testing.T) {
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv("HOME", world)
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", world)
	run := func(status int, args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		app := systemApplication()
		if got := app.run(t.Context(), append([]string{"workspace", "restore", "--json"}, args...), &out, &diag); got != status || diag.Len() != 0 {
			t.Fatalf("%v: exit %d: %s %s", args, got, &out, &diag)
		}
		return out.Bytes()
	}
	tree := func() map[string]string {
		t.Helper()
		files := map[string]string{}
		if err := filepath.Walk(root.Dir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			files[path] = ""
			if info.Mode().IsRegular() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				files[path] = shaHex(data)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return files
	}
	savedTeam(t, root, filepath.Join(world, "team.sock"), 1, "both", "only")
	saveDriverWorkspace(t, root, filepath.Join(world, "rex.sock"), "both")
	before := tree()
	preview := func(args ...string) combinedPlan {
		t.Helper()
		var plan combinedPlan
		data := run(0, append([]string{"--plan"}, args...)...)
		if err := json.Unmarshal(data, &plan); err != nil || !strings.HasPrefix(plan.Digest, "plan:") || plan.Total != 2 || len(plan.Members) != 2 || plan.Truncated {
			t.Fatalf("preview: %v %s", err, data)
		}
		return plan
	}
	plain := preview()
	pty := preview("--host", "pty")
	if plain.Digest == pty.Digest || pty.Digest != preview("--host", "pty").Digest {
		t.Fatal("the digest must bind the host and repeat on unchanged inputs")
	}
	if after := tree(); !reflect.DeepEqual(before, after) {
		t.Fatalf("preview changed store: %v -> %v", before, after)
	}
	if len(pty.Hosts) < 2 || pty.Members[0].From != (restorePlace{"rex", "work"}) || pty.Members[1].From != (restorePlace{"tmux", "team"}) {
		t.Fatalf("wrong origins: %+v", pty)
	}
	for _, m := range pty.Members {
		if m.Outcome != "missing" || m.Reason == "" || m.To != (restorePlace{Host: "pty"}) {
			t.Fatalf("wrong member: %+v", m)
		}
	}
	if data := run(1, "--host", "pty", "--expect", plain.Digest); !bytes.Contains(data, []byte("WORKSPACE_PLAN_CHANGED")) {
		t.Fatalf("accepted changed destination: %s", data)
	}
	// Both identities were removed. A confirmed read reaches the normal
	// built-in restore reports, with no program to launch.
	var result combinedPlan
	if data := run(0, "--host", "pty", "--expect", pty.Digest); json.Unmarshal(data, &result) != nil || result.Digest != pty.Digest || len(result.Members) != 2 || result.Members[0].Outcome != "failed" || result.Members[1].Outcome != "failed" || result.Members[0].NextStep == nil {
		t.Fatalf("confirmed result: %s", data)
	}
	savedTeam(t, root, filepath.Join(world, "team.sock"), 2, "both", "only", "another")
	if data := run(1, "--host", "pty", "--expect", pty.Digest); !bytes.Contains(data, []byte("WORKSPACE_PLAN_CHANGED")) {
		t.Fatalf("accepted changed snapshot: %s", data)
	}
}

func TestCombinedRestoreDecisions(t *testing.T) {
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	const id = "11111111-1111-4111-8111-111111111111"
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		seedIdentitySQL(id, "Alpha", "alpha", "saved", "NULL"),
		"INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id) VALUES ('" + id + "','codex','codex','embedded','22222222-2222-4222-8222-222222222222')",
		"INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id) VALUES ('" + id + "','codex','embedded','22222222-2222-4222-8222-222222222222')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reader := storage.WorkspaceReader(root)
	if err := reader.Write(t.Context(), func(ports.StoreTx) error { t.Fatal("writer invoked"); return nil }); err == nil {
		t.Fatal("write accepted")
	}
	s := savedPlaces("rex", filepath.Join(world, "private.sock"), "", id, ".+.", ".")
	s.Document.Snapshot.Panes[0].Cwd = world
	if n := plainWindowCount(s, nil); n != 2 {
		t.Fatalf("plain windows %d", n)
	}
	for _, dest := range []string{"pty", "rex"} {
		rows, err := s.PlanMembers(t.Context(), root, dest, nil)
		if err != nil || rows[id].Status != "started" || rows[id].Name != "Alpha" {
			t.Fatalf("start %s: %+v %v", dest, rows, err)
		}
		s.Held = map[core.IdentityID]bool{id: true}
		rows, err = s.PlanMembers(t.Context(), root, dest, nil)
		if err != nil || rows[id].Retry == nil || !strings.Contains(*rows[id].Retry, "--accept-missing-options") {
			t.Fatalf("held %s: %+v %v", dest, rows, err)
		}
		s.Held = nil
	}
	app := application{store: reader, held: map[core.IdentityID]bool{}}
	found := everybody{parts: []restorePart{{source: s, members: s.Members()}}}
	preview := func() combinedPlan {
		t.Helper()
		plan, failure := app.restorePreview(t.Context(), root, invocation{json: true, options: map[string]string{"host": "pty"}}, found, []templateHost{{name: "pty"}}, nil, nil)
		if failure != nil || len(plan.Members) != 1 || plan.Members[0].Outcome != "starts" || plan.PlainWindows != 0 {
			t.Fatalf("plan %+v failure %v", plan, failure)
		}
		return plan
	}
	before := preview()
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Bindings().RecordStartOptions(id, "codex", core.StartOptions{})
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if before.Digest == preview().Digest {
		t.Fatal("changed options left the same digest")
	}
	plan := combinedPlan{Members: []restoreMember{{ID: id, Outcome: "starts"}, {ID: "running", Outcome: "stays"}, {ID: "needs", Outcome: "missing"}}}
	plan.finish(everybodyReport{saved: []missingMember{{IdentityID: "needs", Message: "missing folder", NextStep: new("retry")}}})
	if plan.Members[0].Outcome != "started" || plan.Members[1].Outcome != "stayed" || plan.Members[2].Outcome != "failed" || plan.Members[2].Reason != "missing folder" || *plan.Members[2].NextStep != "retry" {
		t.Fatal(plan)
	}

}

// A shell of a host that does not run opens in no other host, and the preview
// does not count it.
func TestCombinedRestoreLeavesShellsOfAnotherHostClosed(t *testing.T) {
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv("HOME", world)
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", world)
	saveDriverWorkspace(t, root, filepath.Join(world, "rex.sock"), "both", "")
	var out, diag bytes.Buffer
	app := systemApplication()
	var plan combinedPlan
	if got := app.run(t.Context(), []string{"workspace", "restore", "--json", "--plan", "--host", "tmux"}, &out, &diag); got != 0 ||
		json.Unmarshal(out.Bytes(), &plan) != nil || len(plan.Members) != 1 || plan.Members[0].To.Host != "tmux" || plan.PlainWindows != 0 {
		t.Fatalf("exit %d: %s %s", got, &out, &diag)
	}
}
