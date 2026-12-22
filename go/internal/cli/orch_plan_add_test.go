package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

const (
	newPlanFile = `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"sending":"leads"}}`
	fullPlanID  = "22222222-2222-4222-8222-222222222222"
	otherPlanID = "44444444-4444-4444-8444-444444444444"
)

// planAddWorld is one private store and plan file.
type planAddWorld struct {
	t    *testing.T
	root home.Root
	db   *sql.DB
	file string
}

func newPlanAddWorld(t *testing.T) planAddWorld {
	t.Helper()
	t.Setenv("TZ", "UTC")
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return planAddWorld{t, root, db, filepath.Join(t.TempDir(), "plan.json")}
}

func (w planAddWorld) write(body string) {
	w.t.Helper()
	if err := os.WriteFile(w.file, []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w planAddWorld) run(args ...string) (int, string, string) {
	w.t.Helper()
	var stdout, stderr bytes.Buffer
	status := Main(slices.Concat([]string{"orch", "plan"}, args), &stdout, &stderr)
	return status, stdout.String(), stderr.String()
}

func (w planAddWorld) add(options ...string) (int, string, string) {
	w.t.Helper()
	return w.run(slices.Concat([]string{"add", "--file", w.file}, options)...)
}

// stored is the change cursor, which every stored change advances, and the plans.
func (w planAddWorld) stored() (uint64, []orchestration.PlanDocument) {
	w.t.Helper()
	var cursor uint64
	if err := w.db.QueryRowContext(w.t.Context(), "SELECT value FROM change_cursor WHERE id=1").Scan(&cursor); err != nil {
		w.t.Fatal(err)
	}
	status, out, _ := w.run("ls", "--json")
	var view orchestration.PlansView
	if err := json.Unmarshal([]byte(out), &view); status != 0 || err != nil {
		w.t.Fatalf("plan ls = %d %s", status, out)
	}
	return cursor, view.Plans
}

func (w planAddWorld) insertPlan(id, name string, priority int) {
	w.t.Helper()
	for _, statement := range []string{
		`INSERT INTO orchestration_plans VALUES('` + id + `','` + name + `',1,` + strconv.Itoa(priority) + `,1,'{"kind":"always"}','{}')`,
		`INSERT INTO orchestration_plan_targets VALUES('` + id + `',0,'{"kind":"all"}')`,
	} {
		if _, err := w.db.ExecContext(w.t.Context(), statement); err != nil {
			w.t.Fatal(err)
		}
	}
}

type planAddCandidate struct {
	Mutation struct {
		Candidate orchestration.PlanDocument `json:"candidate"`
	} `json:"mutation"`
}

func TestOrchPlanAddGeneratesOneIDForPreviewAndWrite(t *testing.T) {
	w := newPlanAddWorld(t)
	w.write(newPlanFile)
	before, _ := w.stored()
	status, out, stderr := w.add("--json")
	var preview planAddCandidate
	if err := json.Unmarshal([]byte(out), &preview); status != 0 || err != nil || stderr != "" ||
		!core.ValidUUID(preview.Mutation.Candidate.ID) || preview.Mutation.Candidate.Revision != 1 {
		t.Fatalf("preview = %d %s %s", status, out, stderr)
	}
	if after, plans := w.stored(); after != before || len(plans) != 0 {
		t.Fatalf("the preview changed stored data: cursor %d to %d, plans %+v", before, after, plans)
	}
	status, out, stderr = w.add("--yes", "--json")
	var saved struct {
		Changed bool             `json:"changed"`
		Preview planAddCandidate `json:"preview"`
	}
	if err := json.Unmarshal([]byte(out), &saved); status != 0 || err != nil || !saved.Changed {
		t.Fatalf("add = %d %s %s", status, out, stderr)
	}
	if _, plans := w.stored(); len(plans) != 1 || plans[0].ID != saved.Preview.Mutation.Candidate.ID || plans[0].Revision != 1 || plans[0].Name != "Quiet" {
		t.Fatalf("stored %+v, previewed %+v", plans, saved.Preview.Mutation.Candidate)
	}
	// A complete document keeps its own ID.
	w.write(strings.NewReplacer("Quiet", "Loud", "10", "11", `{"name"`, `{"id":"`+fullPlanID+`","revision":1,"name"`).Replace(newPlanFile))
	if status, out, stderr := w.add("--yes", "--json"); status != 0 {
		t.Fatalf("complete add = %d %s %s", status, out, stderr)
	}
	if _, plans := w.stored(); len(plans) != 2 || plans[1].ID != fullPlanID {
		t.Fatalf("stored plans = %+v", plans)
	}
	// plan set still needs the document's own identity and revision.
	w.write(newPlanFile)
	if status, out, _ := w.run("set", "Quiet", "--file", w.file, "--yes", "--json"); status != 1 ||
		!strings.Contains(out, `"field":"id"`) || !strings.Contains(out, `"reason":"missing"`) {
		t.Fatalf("set without an id = %d %s", status, out)
	}
	w.write(strings.Replace(newPlanFile, `{"name"`, `{"id":"`+fullPlanID+`","revision":2,"name"`, 1))
	if status, out, _ := w.run("set", "Loud", "--file", w.file, "--yes", "--json"); status != 5 || !strings.Contains(out, "ORCH_CONFLICT") {
		t.Fatalf("set at a stale revision = %d %s", status, out)
	}
	if status, out, _ := w.run("set", "Quiet", "--file", w.file, "--yes", "--json"); status != 1 ||
		!strings.Contains(out, "ORCH_INPUT_INVALID") || !strings.Contains(out, `"field":"id"`) {
		t.Fatalf("set with another plan's id = %d %s", status, out)
	}
}

func TestOrchPlanAddNamesTheInvalidInputAndSavesNothing(t *testing.T) {
	w := newPlanAddWorld(t)
	w.insertPlan(otherPlanID, "Shift", 2)
	before, _ := w.stored()
	edit := func(old, replacement string) string { return strings.Replace(newPlanFile, old, replacement, 1) }
	for _, tc := range []struct{ name, body, code, where, reason, text string }{
		{"empty file", "", "ORCH_INPUT_INVALID", `"position":{"line":1,"column":1}`, "empty", "line 1, column 1"},
		{"invalid JSON", "{\n \"name\" 1}", "ORCH_INPUT_INVALID", `"position":{"line":2,"column":9}`, "invalid-json", "line 2, column 9"},
		{"unknown field", edit(`"name"`, `"colour":1,"name"`), "ORCH_INPUT_INVALID", `"field":"colour"`, "unknown", "at colour: "},
		{"missing field", edit(`"schedule":{"kind":"always"},`, ""), "ORCH_INPUT_INVALID", `"field":"schedule"`, "missing", "at schedule: "},
		{"wrong type", edit(`10`, `"10"`), "ORCH_INPUT_INVALID", `"field":"priority"`, "wrong-type", "at priority: "},
		{"repeated name", edit(`"name"`, `"name":"A","name"`), "ORCH_INPUT_INVALID", `"field":"name"`, "duplicate", "at name: "},
		{"invalid schedule", edit(`{"kind":"always"}`, `{"kind":"daily","start":"9am","end":"17:00"}`), "ORCH_INPUT_INVALID", `"field":"schedule.start"`, "invalid-value", "at schedule.start: "},
		{"plan name in use", edit("Quiet", "Shift"), "ORCH_CONFLICT", `"field":"name"`, "duplicate", "Change name: plan " + otherPlanID},
		{"priority in use", edit("10", "2"), "ORCH_CONFLICT", `"field":"priority"`, "duplicate", "Change priority: plan " + otherPlanID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantStatus := map[string]int{"ORCH_INPUT_INVALID": 1, "ORCH_CONFLICT": 5}[tc.code]
			w.write(tc.body)
			status, out, stderr := w.add("--yes", "--json")
			for _, want := range []string{`"code":"` + tc.code + `"`, tc.where, `"reason":"` + tc.reason + `"`, `"changed":false`} {
				if status != wantStatus || stderr != "" || !strings.Contains(out, want) {
					t.Fatalf("json = %d %s %s; want %s", status, out, stderr, want)
				}
			}
			if status, out, stderr := w.add("--yes"); status != wantStatus || out != "" || !strings.Contains(stderr, tc.text) {
				t.Fatalf("text = %d %q %q; want %q", status, out, stderr, tc.text)
			}
		})
	}
	// A valid plan the store refuses at its write saves nothing either.
	w.write(edit(`"sending":"leads"`, `"state":"focus"`))
	if status, out, _ := w.add("--yes", "--json"); status != 1 || !strings.Contains(out, "ORCH_RECEIVING_UNAVAILABLE") {
		t.Fatalf("refused write = %d %s", status, out)
	}
	if after, plans := w.stored(); after != before || len(plans) != 1 {
		t.Fatalf("refusals changed stored data: cursor %d to %d, plans %+v", before, after, plans)
	}
}

// The answer comes between the preview and the write, as it does on a terminal.
func TestOrchPlanAddSavesOnlyAnApprovedCurrentPreview(t *testing.T) {
	for _, tc := range []struct {
		name, answer, code, stored string
		readErr                    error
		during                     func(planAddWorld)
	}{
		{name: "approved", answer: "y\n", stored: "Quiet"},
		{name: "denied", answer: "n\n"},
		{name: "cancelled", answer: ""},
		{name: "unreadable answer", readErr: errors.New("lost terminal"), code: "OUTPUT_ERROR"},
		{name: "plans changed", answer: "y\n", code: "ORCH_CONFLICT", stored: "Other", during: func(w planAddWorld) {
			other := filepath.Join(w.t.TempDir(), "other.json")
			if err := os.WriteFile(other, []byte(strings.NewReplacer("Quiet", "Other", "10", "11").Replace(newPlanFile)), 0o600); err != nil {
				w.t.Fatal(err)
			}
			if status, out, stderr := w.run("add", "--file", other, "--yes", "--json"); status != 0 {
				w.t.Fatalf("concurrent add = %d %s %s", status, out, stderr)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newPlanAddWorld(t)
			w.write(newPlanFile)
			inv, failure := parse([]string{"orch", "plan", "add", "--file", w.file})
			if failure != nil {
				t.Fatal(failure)
			}
			mutation, failure := orchPlanMutation(inv)
			if failure != nil {
				t.Fatal(failure)
			}
			var before uint64
			var preview bytes.Buffer
			report := withOrchStore(t.Context(), w.root, func(store orchStore, now uint64) output.Report {
				return saveOrchConfig(t.Context(), store, mutation, now, false, false, &preview, func() (bool, error) {
					if preview.Len() == 0 {
						t.Error("the question came before the preview")
					}
					if tc.during != nil {
						tc.during(w)
					}
					before, _ = w.stored()
					if tc.readErr != nil {
						return false, tc.readErr
					}
					return readOrchWriteAnswer(strings.NewReader(tc.answer))
				})
			})
			if refused, ok := report.(*output.Failure); ok != (tc.code != "") || ok && refused.Code != tc.code {
				t.Fatalf("report = %+v, want code %q", report, tc.code)
			}
			after, plans := w.stored()
			if (after == before) != (tc.name != "approved") || len(plans) != min(len(tc.stored), 1) ||
				len(plans) == 1 && plans[0].Name != tc.stored {
				t.Fatalf("cursor %d to %d, plans %+v, want %q", before, after, plans, tc.stored)
			}
			if tc.name == "approved" && plans[0].ID != mutation.(orchestration.PlanAdd).Candidate.ID {
				t.Fatalf("stored %s, previewed %+v", plans[0].ID, mutation)
			}
		})
	}
}
