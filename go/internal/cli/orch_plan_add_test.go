package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// orchPlanWorld is a private store with one plan-file slot.
type orchPlanWorld struct {
	t    *testing.T
	cli  application
	db   *sql.DB
	file string
}

func newOrchPlanWorld(t *testing.T) orchPlanWorld {
	t.Helper()
	t.Setenv("TZ", "UTC")
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	cli := systemApplication()
	cli.caller = callerSelector{}
	cli.stdin = nil
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return orchPlanWorld{t: t, cli: cli, db: db, file: filepath.Join(t.TempDir(), "plan.json")}
}

func (w orchPlanWorld) write(document string) {
	w.t.Helper()
	if err := os.WriteFile(w.file, []byte(document), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w orchPlanWorld) json(status int, args ...string) map[string]any {
	w.t.Helper()
	var stdout, stderr bytes.Buffer
	var view map[string]any
	actual := w.cli.run(w.t.Context(), append(args, "--json"), &stdout, &stderr)
	if actual != status || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &view) != nil {
		w.t.Fatalf("%v: exit=%d want=%d stdout=%s stderr=%s", args, actual, status, &stdout, &stderr)
	}
	return view
}

// stored is every row a plan write could touch.
func (w orchPlanWorld) stored() string {
	w.t.Helper()
	var state string
	if err := w.db.QueryRowContext(w.t.Context(), `SELECT (SELECT value FROM change_cursor WHERE id=1)
		|| '|' || (SELECT count(*) FROM orchestration_decisions)
		|| '|' || (SELECT count(*) FROM orchestration_plan_targets)
		|| '|' || (SELECT coalesce(group_concat(id || ':' || name || ':' || revision), '') FROM orchestration_plans)`).Scan(&state); err != nil {
		w.t.Fatal(err)
	}
	return state
}

func orchCandidate(view map[string]any) map[string]any {
	if preview, ok := view["preview"].(map[string]any); ok {
		view = preview
	}
	return view["mutation"].(map[string]any)["candidate"].(map[string]any)
}

// newOrchPlan is a plan file without id or revision. It changes sending only,
// which needs no Digest publication.
func newOrchPlan(name, priority string) string {
	return `{"name":"` + name + `","priority":` + priority +
		`,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"sending":"paused"}}`
}

func TestOrchPlanAddGeneratesIDAndRevision(t *testing.T) {
	w := newOrchPlanWorld(t)
	w.write(newOrchPlan("Quiet", "10"))
	before := w.stored()
	preview := w.json(0, "orch", "plan", "add", "--file", w.file)
	candidate := orchCandidate(preview)
	if id, _ := candidate["id"].(string); len(id) != 36 || candidate["revision"] != 1.0 || preview["requiresConsent"] != true {
		t.Fatalf("preview = %+v", preview)
	}
	if after := w.stored(); after != before {
		t.Fatalf("preview changed the store: %s, want %s", after, before)
	}
	saved := w.json(0, "orch", "plan", "add", "--file", w.file, "--yes")
	plans := w.json(0, "orch", "plan", "ls")["plans"].([]any)
	if len(plans) != 1 || saved["changed"] != true {
		t.Fatalf("saved = %+v, plans = %+v", saved, plans)
	}
	plan := plans[0].(map[string]any)
	if plan["id"] != orchCandidate(saved)["id"] || plan["revision"] != 1.0 || plan["name"] != "Quiet" {
		t.Fatalf("stored plan %+v is not the previewed candidate %+v", plan, orchCandidate(saved))
	}

	// A complete document keeps its own ID, and plan set still needs both.
	w.write(orchPlanFixture(1, false, "Complete", 11))
	if got := orchCandidate(w.json(0, "orch", "plan", "add", "--file", w.file))["id"]; got != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("complete document ID = %v", got)
	}
	w.write(newOrchPlan("Quiet", "10"))
	for _, args := range [][]string{{"orch", "plan", "set", "Quiet", "--file", w.file}, {"orch", "preview", "--file", w.file}} {
		if refused := w.json(1, args...)["error"].(map[string]any); refused["field"] != "id" || refused["reason"] != "missing" {
			t.Fatalf("%v without an id = %+v", args, refused)
		}
	}
	id := plan["id"].(string)
	w.write(strings.Replace(newOrchPlan("Quiet", "10"), "{", `{"id":"`+id+`",`, 1))
	if refused := w.json(1, "orch", "plan", "set", "Quiet", "--file", w.file)["error"].(map[string]any); refused["field"] != "revision" || refused["reason"] != "missing" {
		t.Fatalf("set without a revision = %+v", refused)
	}
	w.write(strings.Replace(newOrchPlan("Quiet", "10"), "{", `{"id":"`+id+`","revision":2,`, 1))
	if refused := w.json(5, "orch", "plan", "set", "Quiet", "--file", w.file)["error"].(map[string]any); refused["code"] != "ORCH_CONFLICT" {
		t.Fatalf("set with a stale revision = %+v", refused)
	}
}

func TestOrchPlanAddNamesTheInvalidInput(t *testing.T) {
	w := newOrchPlanWorld(t)
	w.write(newOrchPlan("Quiet", "10"))
	w.json(0, "orch", "plan", "add", "--file", w.file, "--yes")
	before := w.stored()
	base := newOrchPlan("Other", "11")
	edit := func(old, replacement string) string {
		if !strings.Contains(base, old) {
			t.Fatalf("base plan has no %s", old)
		}
		return strings.Replace(base, old, replacement, 1)
	}
	schedule := func(document string) string { return edit(`{"kind":"always"}`, document) }
	member := `"members":[{"identityId":"22222222-2222-4222-8222-222222222222","fields":{}}`
	type position [2]float64
	for _, tc := range []struct {
		name, document, field, reason string
		position                      position
		text                          string
	}{
		{"empty file", "", "", "empty", position{1, 1}, "line 1, column 1: the file is empty"},
		{"blank file", " \n\t\n", "", "empty", position{1, 1}, "line 1, column 1: the file is empty"},
		{"invalid JSON", "{\n  \"name\": \"雪\", oops}", "", "invalid-json", position{2, 16}, "line 2, column 16: the text is not valid JSON"},
		{"cut short", "{\n\"name\":", "", "invalid-json", position{2, 8}, "line 2, column 8: the JSON ends too early"},
		{"second document", base + "\n {}", "", "invalid-json", position{2, 2}, "line 2, column 2: expected the end of the file"},
		{"not an object", "[]", "plan", "wrong-type", position{}, "plan must be a JSON object"},
		{"unknown", edit(`"enabled"`, `"color":1,"enabled"`), "color", "unknown", position{}, "color is not a known field here"},
		{"nested unknown", edit(`{"kind":"all"}`, `{"kind":"all","x":1}`), "targets[0].x", "unknown", position{}, "targets[0].x is not a known field here"},
		{"missing name", edit(`"name":"Other",`, ``), "name", "missing", position{}, "name is missing"},
		{"missing schedule", edit(`"schedule":{"kind":"always"},`, ``), "schedule", "missing", position{}, "schedule is missing"},
		{"missing policy fields", edit(`,"fields":{"sending":"paused"}`, ``), "fields", "missing", position{}, "fields is missing"},
		{"missing nested", edit(`{"kind":"all"}`, `{"kind":"identity"}`), "targets[0].id", "missing", position{}, "targets[0].id is missing"},
		{"wrong type", edit(`11`, `"11"`), "priority", "wrong-type", position{}, "priority must be a 32-bit whole number"},
		{"null", edit(`true`, `null`), "enabled", "wrong-type", position{}, "enabled must be true or false"},
		{"null ID", edit(`"name"`, `"id":null,"name"`), "id", "wrong-type", position{}, "id must be a string"},
		{"bad ID", edit(`"name"`, `"id":"x","name"`), "id", "invalid", position{}, "id must be a canonical UUID"},
		{"later revision", edit(`"name"`, `"revision":2,"name"`), "revision", "invalid", position{}, "revision must be 1 for a new plan"},
		{"no targets", edit(`{"kind":"all"}`, ``), "targets", "invalid", position{}, "targets must list 1 to 256 targets"},
		{"bad policy", edit(`paused`, `never`), "fields.sending", "invalid", position{}, "fields.sending must be anyone, leads or paused"},
		{"bad interval", edit(`"sending":"paused"`, `"receiving":{"mode":"batch","intervalMs":1}`), "fields.receiving.intervalMs", "invalid", position{}, "fields.receiving.intervalMs must be whole minutes, at most 24 hours"},
		{"bad limit", edit(`"sending":"paused"`, `"talkLimit":0`), "fields.talkLimit", "invalid", position{}, "fields.talkLimit must be a positive whole number, or null for unlimited"},
		{"duplicate JSON name", "{\"name\":\"A\",\n\"name\":\"B\"}", "name", "duplicate", position{2, 1}, "name (line 2, column 1) appears more than once"},
		{"duplicate nested name", edit(`{"kind":"all"}`, `{"kind":"all","kind":"all"}`), "targets[0].kind", "duplicate", position{1, 71}, "targets[0].kind (line 1, column 71) appears more than once"},
		{"duplicate member", edit(`"enabled"`, member+`,`+member[len(`"members":[`):]+`],"enabled"`), "members[1].identityId", "duplicate", position{}, "members[1].identityId is already listed in members"},
		{"unknown schedule", schedule(`{"kind":"hourly"}`), "schedule.kind", "invalid", position{}, "schedule.kind must be always, once, daily or weekly"},
		{"schedule start", schedule(`{"kind":"daily","start":"25:00","end":"08:00"}`), "schedule.start", "invalid", position{}, "schedule.start must be a 24-hour HH:MM time"},
		{"schedule end missing", schedule(`{"kind":"daily","start":"09:00"}`), "schedule.end", "missing", position{}, "schedule.end is missing"},
		{"empty slot", schedule(`{"kind":"daily","start":"09:00","end":"09:00"}`), "schedule.end", "invalid", position{}, "schedule.end must differ from schedule.start unless schedule.allDay is true"},
		{"reversed window", schedule(`{"kind":"once","startMs":2,"endMs":1}`), "schedule.endMs", "invalid", position{}, "schedule.endMs must be a safe integer after schedule.startMs"},
		{"anchor", schedule(`{"kind":"weekly","start":"09:00","end":"10:00","anchorDate":"2026-02-30","intervalWeeks":1,"weekdays":[1]}`), "schedule.anchorDate", "invalid", position{}, "schedule.anchorDate must be a YYYY-MM-DD date"},
		{"weekdays", schedule(`{"kind":"weekly","start":"09:00","end":"10:00","anchorDate":"2026-02-02","intervalWeeks":1,"weekdays":[1,1]}`), "schedule.weekdays", "invalid", position{}, "schedule.weekdays must list distinct days from 1 (Monday) to 7 (Sunday)"},
		{"other kind's field", schedule(`{"kind":"always","start":"09:00"}`), "schedule.start", "invalid", position{}, "schedule.start does not apply to the always kind"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := w
			w.t = t
			w.write(tc.document)
			got := w.json(1, "orch", "plan", "add", "--file", w.file, "--yes")["error"].(map[string]any)
			field, _ := got["field"].(string)
			var at position
			if where, ok := got["position"].(map[string]any); ok {
				at = position{where["line"].(float64), where["column"].(float64)}
			}
			if got["code"] != "ORCH_INPUT_INVALID" || field != tc.field || got["reason"] != tc.reason || at != tc.position ||
				got["changed"] != false || got["message"] != "Invalid plan: "+tc.text+"." {
				t.Errorf("JSON error = %+v", got)
			}
			var stdout, stderr bytes.Buffer
			if status := w.cli.run(t.Context(), []string{"orch", "plan", "add", "--file", w.file, "--yes"}, &stdout, &stderr); status != 1 ||
				stdout.Len() != 0 || stderr.String() != "error: Invalid plan: "+tc.text+"\n" {
				t.Errorf("text error = %d %q %q", status, &stdout, &stderr)
			}
		})
	}
	// A plan name or priority already in use is still a conflict.
	for _, tc := range [][3]string{{"Quiet", "11", "name"}, {"Other", "10", "priority"}} {
		w.write(newOrchPlan(tc[0], tc[1]))
		got := w.json(5, "orch", "plan", "add", "--file", w.file, "--yes")["error"].(map[string]any)
		if got["code"] != "ORCH_CONFLICT" || got["field"] != tc[2] || got["reason"] != "duplicate" || got["changed"] != false ||
			got["message"] != "Invalid plan: "+tc[2]+" is already used by another plan." {
			t.Errorf("collision = %+v", got)
		}
	}
	got := w.json(1, "orch", "plan", "add", "--file", w.file+".absent")["error"].(map[string]any)
	if got["code"] != "ORCH_INPUT_INVALID" || got["field"] != "--file" || got["reason"] != "unreadable" {
		t.Errorf("absent file = %+v", got)
	}
	if after := w.stored(); after != before {
		t.Fatalf("refused input changed the store: %s, want %s", after, before)
	}
}

// TestOrchPlanAddConsent answers the real prompt on a private terminal.
func TestOrchPlanAddConsent(t *testing.T) {
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script is required for a private terminal")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	for _, tc := range []struct {
		name, answer string
		rival        bool
		output       string
		plans        []string
	}{
		{"approved", "y\n", false, "Saved.", []string{"Quiet"}},
		{"cancelled", "n\n", false, "Not saved.", nil},
		{"plans changed meanwhile", "y\n", true, "Not saved: the settings changed at the same moment", []string{"Rival"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newOrchPlanWorld(t)
			w.write(newOrchPlan("Quiet", "10"))
			before := w.stored()
			line := core.CommandWord(launcher) + " orch plan add --file " + core.CommandWord(w.file) + `; echo "exit=$?."`
			args := []string{"-q", "/dev/null", "/bin/sh", "-c", line}
			if runtime.GOOS != "darwin" {
				args = []string{"-q", "-c", line, "/dev/null"}
			}
			cmd := exec.CommandContext(ctx, script, args...)
			cmd.Env = clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+t.TempDir(), "TZ=UTC", "SHELL=/bin/sh",
				"TERM=dumb", flavor.EnvHome+"="+os.Getenv(flavor.EnvHome), "PATH="+clitest.ToolPath))
			answers, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			terminal, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := clitest.Start(cmd); err != nil {
				t.Fatal(err)
			}
			finished := false
			defer func() {
				if !finished {
					cancel()
					_ = cmd.Wait()
				}
			}()
			var screen strings.Builder
			chunk := make([]byte, 4096)
			readUntil := func(text string) {
				t.Helper()
				for !strings.Contains(screen.String(), text) {
					n, err := terminal.Read(chunk)
					screen.Write(chunk[:n])
					if err != nil && !strings.Contains(screen.String(), text) {
						t.Fatalf("terminal ended without %q: %q, %v", text, screen.String(), err)
					}
				}
			}
			readUntil("[y/N] ")
			if after := w.stored(); after != before {
				t.Fatalf("preview changed the store: %s, want %s", after, before)
			}
			if tc.rival {
				w.write(newOrchPlan("Rival", "20"))
				w.json(0, "orch", "plan", "add", "--file", w.file, "--yes")
				before = w.stored()
			}
			if _, err := io.WriteString(answers, tc.answer); err != nil {
				t.Fatal(err)
			}
			status := "exit=0."
			if tc.rival {
				status = "exit=5."
			}
			readUntil(status)
			_ = answers.Close()
			_, _ = io.Copy(io.Discard, terminal)
			finished = true
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(screen.String(), tc.output) {
				t.Fatalf("terminal %q, want %q", screen.String(), tc.output)
			}
			if after := w.stored(); (after != before) != (tc.name == "approved") {
				t.Fatalf("store after %s = %s, before %s", tc.name, after, before)
			}
			var names []string
			for _, plan := range w.json(0, "orch", "plan", "ls")["plans"].([]any) {
				names = append(names, plan.(map[string]any)["name"].(string))
			}
			if !slices.Equal(names, tc.plans) {
				t.Fatalf("plans = %v, want %v", names, tc.plans)
			}
		})
	}

	// Without a terminal nobody can consent, so the preview is all that happens.
	w := newOrchPlanWorld(t)
	w.write(newOrchPlan("Quiet", "10"))
	before := w.stored()
	var stdout, stderr bytes.Buffer
	if status := w.cli.run(t.Context(), []string{"orch", "plan", "add", "--file", w.file}, &stdout, &stderr); status != 0 ||
		!strings.Contains(stdout.String(), "New plan from "+w.file+". Nothing changes for anybody right now.") || stderr.String() != "Not saved. To do it, run the same command again with --yes.\n" || w.stored() != before {
		t.Fatalf("denied write = %d %q %q, store %s, before %s", status, &stdout, &stderr, w.stored(), before)
	}
}
