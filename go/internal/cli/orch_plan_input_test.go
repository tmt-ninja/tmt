package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	newPlanFile   = `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"routine":"hold"}}`
	otherPlanFile = `{"name":"Other","priority":20,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"sending":"paused"}}`
)

type orchPlanWorld struct {
	t     *testing.T
	app   application
	files string
	db    *sql.DB
}

func newOrchPlanWorld(t *testing.T) orchPlanWorld {
	t.Helper()
	root := t.TempDir()
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("TZ", "UTC")
	world := orchPlanWorld{t: t, app: systemApplication(), files: t.TempDir()}
	world.run(0, "orch", "plan", "ls")
	db, err := sql.Open("sqlite", filepath.Join(root, home.DatabaseName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	world.db = db
	return world
}

func (w orchPlanWorld) run(status int, args ...string) string {
	w.t.Helper()
	var stdout, stderr bytes.Buffer
	actual := w.app.run(w.t.Context(), args, &stdout, &stderr)
	if actual != status {
		w.t.Fatalf("%v: exit=%d stdout=%q stderr=%q", args, actual, &stdout, &stderr)
	}
	return stdout.String() + stderr.String()
}

func (w orchPlanWorld) file(body string) string {
	w.t.Helper()
	path := filepath.Join(w.files, "plan.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return path
}

// stored is everything a plan write could change.
func (w orchPlanWorld) stored() string {
	w.t.Helper()
	var view struct {
		ConfigurationRevision uint64            `json:"configurationRevision"`
		Plans                 []json.RawMessage `json:"plans"`
	}
	if err := json.Unmarshal([]byte(w.run(0, "orch", "plan", "ls", "--json")), &view); err != nil {
		w.t.Fatal(err)
	}
	var cursor uint64
	if err := w.db.QueryRowContext(w.t.Context(), "SELECT value FROM change_cursor WHERE id=1").Scan(&cursor); err != nil {
		w.t.Fatal(err)
	}
	data, err := json.Marshal([]any{view, cursor})
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

type orchPlanError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Reason  string `json:"reason"`
	Field   string `json:"field"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Changed *bool  `json:"changed"`
}

func TestOrchPlanInputErrorsNameTheFieldOrPosition(t *testing.T) {
	world := newOrchPlanWorld(t)
	world.run(0, "orch", "plan", "add", "--file", world.file(newPlanFile), "--yes")
	before := world.stored()
	edit := func(old, new string) string {
		if !strings.Contains(otherPlanFile, old) {
			t.Fatalf("fixture has no %q", old)
		}
		return strings.Replace(otherPlanFile, old, new, 1)
	}
	member := `,"members":[{"identityId":"11111111-1111-4111-8111-111111111111","fields":{}}`
	for _, tc := range []struct {
		name, body, code, field, reason, where string
		status, line, column                   int
	}{
		{name: "empty file", body: "", reason: "empty", line: 1, column: 1, where: "line 1, column 1"},
		{name: "invalid JSON", body: "{\n  \"name\": }", reason: "invalid_json", line: 2, column: 11, where: "line 2, column 11"},
		{name: "truncated JSON", body: `{"name":"a"`, reason: "invalid_json", line: 1, column: 12, where: "line 1, column 12"},
		{name: "not an object", body: `[]`, reason: "wrong_type", where: "expected an object"},
		{name: "unknown field", body: edit(`"enabled"`, `"enable":1,"enabled"`), field: "enable", reason: "unknown_field"},
		{name: "unknown nested field", body: edit(`"sending"`, `"sendin":1,"sending"`), field: "fields.sendin", reason: "unknown_field"},
		{name: "missing field", body: edit(`"priority":20,`, ``), field: "priority", reason: "missing"},
		{name: "missing schedule", body: edit(`"schedule":{"kind":"always"},`, ``), field: "schedule", reason: "missing"},
		{name: "wrong type", body: edit(`20`, `"high"`), field: "priority", reason: "wrong_type"},
		{name: "wrong target", body: edit(`{"kind":"all"}`, `{"kind":"identity","id":7}`), field: "targets[0].id", reason: "wrong_type"},
		{name: "repeated member name", body: edit(`"priority"`, `"name":"Again","priority"`), field: "name", reason: "duplicate"},
		{name: "repeated member", body: edit(`}}`, `}`+member+`,{"identityId":"11111111-1111-4111-8111-111111111111","fields":{}}]}`),
			field: "members[1].identityId", reason: "duplicate"},
		{name: "used plan name", body: edit(`Other`, `Quiet`), code: "ORCH_CONFLICT", status: 5, field: "name", reason: "duplicate"},
		{name: "used priority", body: edit(`20`, `10`), code: "ORCH_CONFLICT", status: 5, field: "priority", reason: "duplicate"},
		{name: "schedule kind", body: edit(`"always"`, `"hourly"`), field: "schedule.kind", reason: "invalid"},
		{name: "schedule time", body: edit(`{"kind":"always"}`, `{"kind":"daily","start":"9:00","end":"10:00"}`), field: "schedule.start", reason: "invalid"},
		{name: "schedule window", body: edit(`{"kind":"always"}`, `{"kind":"once","startMs":5,"endMs":5}`), field: "schedule.endMs", reason: "invalid"},
		{name: "schedule weekdays", body: edit(`{"kind":"always"}`, `{"kind":"weekly","start":"09:00","end":"10:00","anchorDate":"2026-12-21","intervalWeeks":1,"weekdays":[8]}`),
			field: "schedule.weekdays", reason: "invalid"},
		{name: "new plan revision", body: edit(`"priority"`, `"revision":2,"priority"`), field: "revision", reason: "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world.t = t
			if tc.code == "" {
				tc.code, tc.status = "ORCH_INPUT_INVALID", 1
			}
			where := tc.where
			if where == "" {
				where = tc.field
			}
			args := []string{"orch", "plan", "add", "--file", world.file(tc.body), "--yes"}
			var failure struct {
				Error orchPlanError `json:"error"`
			}
			out := world.run(tc.status, append(args, "--json")...)
			if err := json.Unmarshal([]byte(out), &failure); err != nil {
				t.Fatal(err)
			}
			got := failure.Error
			if got.Code != tc.code || got.Field != tc.field || got.Reason != tc.reason || got.Line != tc.line ||
				got.Column != tc.column || got.Changed == nil || *got.Changed {
				t.Fatalf("error = %s", out)
			}
			if text := world.run(tc.status, args...); !strings.HasPrefix(text, "error: Invalid plan input") || !strings.Contains(text, where) {
				t.Fatalf("text = %q, want %q", text, where)
			}
		})
	}
	world.t = t
	if after := world.stored(); after != before {
		t.Fatalf("refused input stored data: %s -> %s", before, after)
	}
}

// answer runs one plan add in text, answering its consent prompt.
func (w orchPlanWorld) answer(status int, path string, consent func() (bool, error)) string {
	w.t.Helper()
	asked := false
	w.app.orchConsent = func() (bool, error) {
		asked = true
		return consent()
	}
	out := w.run(status, "orch", "plan", "add", "--file", path)
	if !asked {
		w.t.Fatalf("no consent was asked: %q", out)
	}
	return out
}

func TestOrchPlanAddGeneratesTheIDAndSavesOnlyWithConsent(t *testing.T) {
	world := newOrchPlanWorld(t)
	path := world.file(newPlanFile)
	type document struct {
		ID       string `json:"id"`
		Revision uint64 `json:"revision"`
	}
	before := world.stored()

	var preview struct {
		Mutation struct {
			Candidate document `json:"candidate"`
		} `json:"mutation"`
	}
	if err := json.Unmarshal([]byte(world.run(0, "orch", "plan", "add", "--file", path, "--json")), &preview); err != nil {
		t.Fatal(err)
	}
	if !core.ValidUUID(preview.Mutation.Candidate.ID) || preview.Mutation.Candidate.Revision != 1 {
		t.Fatalf("preview candidate = %+v", preview.Mutation.Candidate)
	}
	world.run(0, "orch", "plan", "add", "--file", path) // no terminal: preview only
	world.answer(0, path, func() (bool, error) { return false, nil })
	world.answer(1, path, func() (bool, error) { return false, io.ErrUnexpectedEOF })
	if after := world.stored(); after != before {
		t.Fatalf("unapproved add stored data: %s -> %s", before, after)
	}

	// The plans change while the preview waits for approval.
	var changed string
	text := world.answer(5, path, func() (bool, error) {
		world.run(0, "orch", "plan", "add", "--file", world.file(otherPlanFile), "--yes")
		changed = world.stored()
		return true, nil
	})
	if !strings.Contains(text, "Orchestration changed") || world.stored() != changed {
		t.Fatalf("stale approval: output=%q stored=%s", text, world.stored())
	}

	var applied struct {
		Changed bool `json:"changed"`
		Preview struct {
			Mutation struct {
				Candidate document `json:"candidate"`
			} `json:"mutation"`
		} `json:"preview"`
	}
	if err := json.Unmarshal([]byte(world.run(0, "orch", "plan", "add", "--file", world.file(newPlanFile), "--yes", "--json")), &applied); err != nil {
		t.Fatal(err)
	}
	var shown struct {
		Plans []document `json:"plans"`
	}
	if err := json.Unmarshal([]byte(world.run(0, "orch", "plan", "show", "Quiet", "--json")), &shown); err != nil {
		t.Fatal(err)
	}
	if !applied.Changed || len(shown.Plans) != 1 || shown.Plans[0] != applied.Preview.Mutation.Candidate || shown.Plans[0].Revision != 1 {
		t.Fatalf("applied %+v, stored %+v", applied, shown)
	}
	// plan set still requires the stored ID and revision.
	if text := world.run(1, "orch", "plan", "set", "Quiet", "--file", world.file(newPlanFile)); !strings.Contains(text, "at id: the field is missing") {
		t.Fatalf("set without id = %q", text)
	}
}
